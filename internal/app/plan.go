package app

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/veil"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
)

// newTask is what is needed for a task.
type newTask struct {
	title, text, project, agent   string
	machine, guide, priority, cap int64
	easy                          bool
	from                          string
	lane, timer, user             int64
	needs                         []int64
	held                          bool
}

// add puts a task on the board.
func (s *service) add(db store, later func(func()), ws int64, t newTask) (int64, error) {
	t.title = wire.Clean(t.title, 200, false)
	t.text = wire.Clean(t.text, wire.MostText-6000, true)
	if t.title == "" {
		return 0, userErr("Give the task a title.")
	}
	if !wire.GoodName(t.project) || !wire.GoodName(t.agent) {
		return 0, userErr("Choose a project and an agent.")
	}
	if !s.offered(db, ws, t) {
		return 0, userErr("No machine offers the agent %q for the project %q.", short(t.agent, 40), short(t.project, 40))
	}
	if t.guide > 0 && db.Int("SELECT COUNT(*) FROM guides WHERE id=? AND workspace_id=?", t.guide, ws) == 0 {
		return 0, userErr("These instructions do not exist any more.")
	}
	if t.priority < 0 || t.priority > 2 {
		t.priority = 1
	}
	if t.cap < 0 || t.cap > 1e10 {
		return 0, userErr("The limit of cost has to be between $0 and $10,000.")
	}
	status := "waiting"
	if t.held {
		status = "held"
	}
	id, err := db.Insert("tasks", Row{"workspace_id": ws, "title": t.title, "text": t.text, "project": t.project, "agent": t.agent, "machine_id": t.machine, "guide_id": t.guide, "priority": t.priority, "cap": t.cap, "easy": t.easy, "start_from": t.from, "from_lane": t.lane, "timer_id": t.timer, "status": status, "user_id": t.user, "created_at": s.now()})
	if err != nil {
		return 0, err
	}
	if err := s.need(db, ws, id, t.needs); err != nil {
		return 0, err
	}
	later(func() { s.moved(ws, 0); go s.dispatch(ws) })
	return id, nil
}

// need sets what has to be done first. A circle would never start, so it is refused.
func (s *service) need(db store, ws, id int64, needs []int64) error {
	if _, err := db.Changed("DELETE FROM needs WHERE task_id=?", id); err != nil {
		return err
	}
	if len(needs) > 20 {
		return userErr("A task can wait for at most 20 others.")
	}
	for _, n := range needs {
		if n == id || db.Int("SELECT COUNT(*) FROM tasks WHERE id=? AND workspace_id=?", n, ws) == 0 {
			return userErr("One of the tasks to wait for does not exist.")
		}
		if db.Int("WITH RECURSIVE up(id) AS (SELECT ? UNION SELECT n.needs_id FROM needs n JOIN up ON n.task_id=up.id) SELECT COUNT(*) FROM up WHERE id=?", n, id) > 0 {
			return userErr("These tasks would wait for each other forever.")
		}
		if _, err := db.Changed("INSERT OR IGNORE INTO needs(task_id,needs_id) VALUES(?,?)", id, n); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) offered(db reader, ws int64, t newTask) bool {
	ms, _ := db.All("SELECT id,offer FROM machines WHERE workspace_id=? AND status='active'", ws)
	for _, m := range ms {
		if (t.machine == 0 || t.machine == m.I("id")) && offers(m, t.agent, t.project) {
			return true
		}
	}
	return false
}

func offers(m Row, agent, project string) bool {
	h := unjs[wire.Hello](m.S("offer"))
	if !slices.ContainsFunc(h.Projects, func(p wire.Project) bool { return p.Name == project }) {
		return false
	}
	return slices.ContainsFunc(h.Agents, func(a wire.Agent) bool {
		return a.Name == agent && (len(a.Projects) == 0 || slices.Contains(a.Projects, project))
	})
}

// places is how many agents a machine may have, by its own file and by the control room.
func places(m Row) int64 {
	n := int64(unjs[wire.Hello](m.S("offer")).Places)
	if m.I("places") > 0 {
		n = min(n, m.I("places"))
	}
	return n
}

func (s *service) dispatchAll() {
	rs, err := s.a.DB.All("SELECT DISTINCT workspace_id AS id FROM tasks WHERE status='waiting'")
	if err != nil {
		slog.Error("board", "err", err)
		return
	}
	for _, r := range rs {
		s.dispatch(r.I("id"))
	}
}

const openNeeds = "SELECT COUNT(*) FROM needs n JOIN tasks o ON o.id=n.needs_id WHERE n.task_id=? AND o.status<>'done'"

// dispatch gives waiting tasks to free places, the most urgent and oldest first.
func (s *service) dispatch(ws int64) {
	if s.bg.Err() != nil {
		return
	}
	s.plan.Lock()
	defer s.plan.Unlock()
	if s.prefs(s.a.DB, ws).B("hold") {
		return
	}
	ts, err := s.a.DB.All("SELECT * FROM tasks WHERE workspace_id=? AND status='waiting' AND retry_at<=? ORDER BY priority DESC,id LIMIT 200", ws, s.now())
	if err != nil {
		slog.Error("board", "err", err)
		return
	}
	for _, t := range ts {
		if s.a.DB.Int(openNeeds, t.I("id")) > 0 {
			continue
		}
		m, _ := s.free(s.a.DB, t)
		if m == nil {
			continue
		}
		if s.a.CheckQuota(ws, "starts") != nil {
			return
		}
		ok := false
		err := s.tx(func(db store, later func(func())) error {
			ok = false
			n, err := db.Changed("UPDATE tasks SET status='running',note='' WHERE id=? AND status='waiting'", t.I("id"))
			if err != nil || n == 0 {
				return err
			}
			l := Row{"workspace_id": ws, "task_id": t.I("id"), "machine_id": m.I("id"), "agent": t.S("agent"), "project": t.S("project"), "title": t.S("title"), "cap": t.I("cap"), "user_id": t.I("user_id"), "state_at": s.now(), "created_at": s.now()}
			id, err := db.Insert("lanes", l)
			if err != nil {
				return err
			}
			l["id"] = id
			text := t.S("text")
			if g, _ := db.One("SELECT name,text FROM guides WHERE id=? AND workspace_id=?", t.I("guide_id"), ws); g != nil {
				text += "\n\n## " + g.S("name") + "\n\n" + g.S("text")
			}
			ok = true
			later(func() { s.moved(ws, id) })
			return s.order(db, later, l, t.I("user_id"), wire.Order{Kind: wire.Start, Task: t.I("id"), Agent: t.S("agent"), In: t.S("project"), Title: t.S("title"), Text: text, From: t.S("start_from"), Cols: 100, Rows: 28})
		})
		if err != nil {
			slog.Error("board", "task", t.I("id"), "err", err)
			return
		}
		if ok {
			s.a.Meter(ws, "starts", 1)
		}
	}
}

// free finds the machine with the most free places, or says why there is none.
func (s *service) free(db reader, t Row) (Row, string) {
	ms, err := db.All("SELECT m.*,(SELECT COUNT(*) FROM lanes l WHERE l.machine_id=m.id AND l.status<>'ended') AS busy FROM machines m WHERE m.workspace_id=? AND m.status='active' ORDER BY m.id", t.I("workspace_id"))
	if err != nil {
		return nil, ""
	}
	var best Row
	why, rank := "No machine offers this agent for this project.", 0
	say := func(n int, s string) {
		if n > rank {
			why, rank = s, n
		}
	}
	for _, m := range ms {
		switch {
		case t.I("machine_id") > 0 && t.I("machine_id") != m.I("id"), !offers(m, t.S("agent"), t.S("project")):
		case m.I("seen_at") < s.now()-away:
			say(1, "Waits for contact with "+m.S("name")+".")
		case m.B("pause"):
			say(2, m.S("name")+" takes nothing new at the moment.")
		case m.I("busy") >= places(m):
			say(3, fmt.Sprintf("Waits for a free place on %s.", m.S("name")))
		case best == nil || places(m)-m.I("busy") > places(best)-best.I("busy"):
			best = m
		}
	}
	return best, why
}

// reason tells what a waiting task waits for.
func (s *service) reason(t Row, hold bool) string {
	db := s.a.DB
	if n := db.Int(openNeeds, t.I("id")); n > 0 {
		ns, _ := db.All("SELECT o.title FROM needs n JOIN tasks o ON o.id=n.needs_id WHERE n.task_id=? AND o.status<>'done' LIMIT 1", t.I("id"))
		if n == 1 && len(ns) == 1 {
			return "Waits until “" + short(ns[0].S("title"), 80) + "” is done."
		}
		return fmt.Sprintf("Waits for %d other tasks.", n)
	}
	if hold {
		return "All starts are held."
	}
	if t.I("retry_at") > s.now() {
		return "Tried again in a minute: " + t.S("note")
	}
	if err := s.a.CheckQuota(t.I("workspace_id"), "starts"); err != nil {
		return err.Error()
	}
	m, why := s.free(db, t)
	if m != nil {
		return "Starts in a moment."
	}
	return why
}

// summary is what the next agent has to know, made by rules.
func (s *service) summary(l Row) string {
	var b strings.Builder
	fmt.Fprintf(&b, "This goes on with the work of another agent (%s, number %d). Its files are in this folder already.\n\n", l.S("agent"), l.I("id"))
	if t, _ := s.a.DB.One("SELECT text FROM tasks WHERE id=?", l.I("task_id")); t != nil && t.S("text") != "" {
		b.WriteString("## What was asked\n\n" + short(t.S("text"), 4000) + "\n\n")
	}
	fmt.Fprintf(&b, "## How it ended\n\n%s\n\n", l.S("why"))
	if fs := unjs[[]wire.File](l.S("files")); len(fs) > 0 {
		b.WriteString("## What it changed\n\n")
		for i, f := range fs {
			if i == 40 {
				fmt.Fprintf(&b, "- and %d more\n", len(fs)-i)
				break
			}
			fmt.Fprintf(&b, "- %s (%s, +%d −%d)\n", f.Path, f.Kind, f.Add, f.Del)
		}
		b.WriteString("\n")
	}
	if v, err := s.view(l); err == nil && l.I("stored") > 0 {
		if ls := v.tail(25); len(ls) > 0 {
			b.WriteString("## Its last lines\n\n")
			for _, x := range ls {
				b.WriteString("    " + short(x, 200) + "\n")
			}
		}
	}
	t, _ := veil.Text(b.String())
	return strings.TrimSpace(t)
}
