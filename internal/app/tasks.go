package app

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
)

// offer is what all machines of a workspace offer together.
func (s *service) offer(ws int64) (projects, agents []string, say map[string]string, err error) {
	ms, err := s.a.DB.All("SELECT offer FROM machines WHERE workspace_id=? AND status='active' ORDER BY id", ws)
	say = map[string]string{}
	for _, m := range ms {
		h := unjs[wire.Hello](m.S("offer"))
		for _, p := range h.Projects {
			if !slices.Contains(projects, p.Name) {
				projects = append(projects, p.Name)
			}
		}
		for _, a := range h.Agents {
			if !slices.Contains(agents, a.Name) {
				agents = append(agents, a.Name)
				say[a.Name] = a.Say
			}
		}
	}
	sort.Strings(projects)
	sort.Strings(agents)
	return projects, agents, say, err
}

func (s *service) taskForm(c *ctx, t Row) (Row, error) {
	ps, as, say, err := s.offer(c.WSID())
	if err != nil {
		return nil, err
	}
	gs, err := s.a.DB.All("SELECT id,name FROM guides WHERE workspace_id=? ORDER BY name", c.WSID())
	if err != nil {
		return nil, err
	}
	ms, err := s.a.DB.All("SELECT id,name FROM machines WHERE workspace_id=? AND status='active' ORDER BY name", c.WSID())
	if err != nil {
		return nil, err
	}
	os, err := s.a.DB.All("SELECT id,title,(SELECT COUNT(*) FROM needs n WHERE n.task_id=? AND n.needs_id=t.id) AS chosen FROM tasks t WHERE workspace_id=? AND status<>'done' AND id<>? ORDER BY id DESC LIMIT 60", t.I("id"), c.WSID(), t.I("id"))
	if err != nil {
		return nil, err
	}
	limit := ""
	if t.I("cap") > 0 {
		limit = fmt.Sprintf("%.2f", float64(t.I("cap"))/1e6)
	}
	return Row{"T": t, "Projects": ps, "Agents": as, "Say": say, "Guides": gs, "Machines": ms, "Others": os, "Limit": limit}, nil
}

// micro reads an amount in dollars.
func micro(v string) (int64, error) {
	if v == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(f) || f < 0 || f > 10000 {
		return 0, userErr("The limit of cost has to be between $0 and $10,000.")
	}
	return int64(math.Round(f * 1e6)), nil
}

func (s *service) readTask(c *ctx) (newTask, error) {
	n := func(k string) int64 { return Row{"v": c.F(k)}.I("v") }
	t := newTask{title: c.F("title"), text: c.F("text"), project: c.F("project"), agent: c.F("agent"), machine: n("machine"), guide: n("guide"), priority: n("priority"), easy: c.F("easy") == "1", held: c.F("held") == "1", user: c.UID()}
	for _, v := range c.R.Form["needs"] {
		if id := (Row{"v": v}).I("v"); id > 0 && !slices.Contains(t.needs, id) {
			t.needs = append(t.needs, id)
		}
	}
	var err error
	t.cap, err = micro(c.F("cap"))
	return t, err
}

func (s *service) taskRoutes() {
	a := s.a
	a.Member("GET /app/tasks", "viewer", func(c *ctx) error {
		rs, err := a.DB.All("SELECT t.*,(SELECT id FROM lanes l WHERE l.task_id=t.id ORDER BY id DESC LIMIT 1) AS lane,(SELECT state FROM lanes l WHERE l.task_id=t.id ORDER BY id DESC LIMIT 1) AS state,(SELECT COUNT(*) FROM lanes l WHERE l.task_id=t.id) AS tries FROM tasks t WHERE workspace_id=? AND status<>'done' ORDER BY priority DESC,id LIMIT 400", c.WSID())
		if err != nil {
			return err
		}
		done, err := a.DB.All("SELECT t.*,(SELECT id FROM lanes l WHERE l.task_id=t.id ORDER BY id DESC LIMIT 1) AS lane FROM tasks t WHERE workspace_id=? AND status='done' ORDER BY ended_at DESC LIMIT 15", c.WSID())
		if err != nil {
			return err
		}
		hold := s.prefs(a.DB, c.WSID()).B("hold")
		by := map[string][]Row{"done": done}
		for _, t := range rs {
			k := t.S("status")
			if k == "waiting" {
				t["Why"] = s.reason(t, hold)
			}
			by[k] = append(by[k], t)
		}
		ps, _, _, err := s.offer(c.WSID())
		if err != nil {
			return err
		}
		return c.Render("tasks", Row{"Title": "Board", "By": by, "Hold": hold, "Names": s.names(c.WSID()), "Ready": len(ps) > 0, "Cols": []Row{{"Key": "held", "Name": "Held"}, {"Key": "waiting", "Name": "Waiting"}, {"Key": "running", "Name": "At work"}, {"Key": "review", "Name": "To look at"}, {"Key": "failed", "Name": "Not finished"}, {"Key": "done", "Name": "Done"}}})
	})
	a.Member("GET /app/tasks/add", "editor", func(c *ctx) error {
		d, err := s.taskForm(c, Row{"priority": int64(1), "title": c.F("title"), "project": c.F("project"), "agent": c.F("agent")})
		if err != nil {
			return err
		}
		d["Title"] = "New task"
		return c.Render("task_form", d)
	})
	a.Member("POST /app/tasks", "editor", func(c *ctx) error {
		t, err := s.readTask(c)
		if err != nil {
			return err
		}
		var id int64
		if err := s.tx(func(db store, later func(func())) error {
			if from := (Row{"v": c.F("from")}).I("v"); from > 0 {
				l, err := s.laneOf(db, c.WSID(), from)
				if err != nil {
					return err
				}
				if l.S("status") != "ended" || l.S("head") == "" {
					return userErr("This work cannot be handed on at the moment.")
				}
				// the commit lies in the repository of that machine only
				t.lane, t.from, t.machine, t.project = from, l.S("head"), l.I("machine_id"), l.S("project")
			}
			id, err = s.add(db, later, c.WSID(), t)
			return err
		}); err != nil {
			return err
		}
		c.Audit("task.create", t.title)
		return c.Go(taskHref(id), "On the board.")
	})
	a.Member("GET /app/tasks/{id}", "viewer", func(c *ctx) error {
		t, err := taskOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		id := t.I("id")
		ls, err := a.DB.All("SELECT l.*,m.name AS machine FROM lanes l JOIN machines m ON m.id=l.machine_id WHERE l.task_id=? ORDER BY l.id DESC LIMIT 50", id)
		if err != nil {
			return err
		}
		ns, err := a.DB.All("SELECT o.id,o.title,o.status FROM needs n JOIN tasks o ON o.id=n.needs_id WHERE n.task_id=? ORDER BY o.id", id)
		if err != nil {
			return err
		}
		fs, err := a.DB.All("SELECT o.id,o.title,o.status FROM needs n JOIN tasks o ON o.id=n.task_id WHERE n.needs_id=? ORDER BY o.id", id)
		if err != nil {
			return err
		}
		if t.S("status") == "waiting" {
			t["Why"] = s.reason(t, s.prefs(a.DB, c.WSID()).B("hold"))
		}
		g, _ := a.Record("guides", c.WSID(), t.I("guide_id"))
		m, _ := machineOf(a.DB, c.WSID(), t.I("machine_id"))
		return c.Render("task", Row{"Title": t.S("title"), "T": t, "Lanes": ls, "Needs": ns, "Next": fs, "Guide": g, "Machine": m, "Names": s.names(c.WSID()), "Limit": coins(t.I("cap"))})
	})
	a.Member("GET /app/tasks/{id}/edit", "editor", func(c *ctx) error {
		t, err := taskOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		d, err := s.taskForm(c, t)
		if err != nil {
			return err
		}
		d["Title"] = "Change the task"
		return c.Render("task_form", d)
	})
	do := func(name string, fn func(c *ctx, db store, later func(func()), t Row) (string, string, error)) {
		a.Member("POST /app/tasks/{id}/"+name, "editor", func(c *ctx) error {
			to, msg := "", ""
			if err := s.tx(func(db store, later func(func())) error {
				t, err := taskOf(db, c.WSID(), c.ID("id"))
				if err != nil {
					return err
				}
				to, msg, err = fn(c, db, later, t)
				later(func() { s.moved(c.WSID(), 0); go s.dispatch(c.WSID()) })
				return err
			}); err != nil {
				return err
			}
			c.Audit("task."+name, c.R.PathValue("id"))
			if to == "" {
				to = taskHref(c.ID("id"))
			}
			return c.Go(to, msg)
		})
	}
	do("edit", func(c *ctx, db store, later func(func()), t Row) (string, string, error) {
		if st := t.S("status"); st == "running" || st == "done" {
			return "", "", userErr("A task that is at work or done cannot be changed.")
		}
		n, err := s.readTask(c)
		if err != nil {
			return "", "", err
		}
		if t.S("start_from") != "" {
			n.machine, n.project = t.I("machine_id"), t.S("project")
		}
		n.title, n.text = wire.Clean(n.title, 200, false), wire.Clean(n.text, wire.MostText-6000, true)
		if n.title == "" {
			return "", "", userErr("Give the task a title.")
		}
		if !s.offered(db, c.WSID(), n) {
			return "", "", userErr("No machine offers this agent for this project.")
		}
		if n.guide > 0 && db.Int("SELECT COUNT(*) FROM guides WHERE id=? AND workspace_id=?", n.guide, c.WSID()) == 0 {
			return "", "", userErr("These instructions do not exist any more.")
		}
		if err := s.need(db, c.WSID(), t.I("id"), n.needs); err != nil {
			return "", "", err
		}
		ok, err := db.Changed("UPDATE tasks SET title=?,text=?,project=?,agent=?,machine_id=?,guide_id=?,priority=?,cap=?,easy=? WHERE id=? AND status=?", n.title, n.text, n.project, n.agent, n.machine, n.guide, min(max(n.priority, 0), 2), n.cap, n.easy, t.I("id"), t.S("status"))
		if err == nil && ok == 0 {
			err = userErr("The task has just started.")
		}
		return "", "Saved.", err
	})
	move := func(name, to, msg string, from ...string) {
		do(name, func(_ *ctx, db store, _ func(func()), t Row) (string, string, error) {
			if !slices.Contains(from, t.S("status")) {
				return "", "", userErr("That is not possible in the present state of the task.")
			}
			end := int64(0)
			if to == "done" {
				end = s.now()
			}
			n, err := db.Changed("UPDATE tasks SET status=?,ended_at=?,retry_at=0,note='' WHERE id=? AND status=?", to, end, t.I("id"), t.S("status"))
			if err == nil && n == 0 {
				err = userErr("Somebody was faster.")
			}
			return "", msg, err
		})
	}
	move("hold", "held", "It stays where it is until somebody lets it go.", "waiting")
	move("release", "waiting", "It takes the next free place.", "held")
	move("again", "waiting", "It starts once more, in a new folder.", "review", "failed", "done")
	move("finish", "done", "Done. Tasks that waited for it can start.", "held", "waiting", "review", "failed")
	do("delete", func(_ *ctx, db store, _ func(func()), t Row) (string, string, error) {
		n, err := db.Changed("DELETE FROM tasks WHERE id=? AND status<>'running'", t.I("id"))
		if err == nil && n == 0 {
			err = userErr("Stop the agent first.")
		}
		return "/app/tasks", "Deleted. Agents that have worked on it stay in the history.", err
	})
}
