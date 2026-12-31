package app

import (
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/term"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
)

// rule is a pattern of a workspace, ready to use.
type rule struct {
	id         int64
	name, kind string
	agent      string
	each       bool
	re         *regexp.Regexp
}

type rules struct {
	at   time.Time
	list []rule
}

// patterns are the active rules of a workspace. They are read again every few seconds.
func (s *service) patterns(ws int64) []rule {
	if r, ok := s.rules.Load(ws); ok && time.Since(r.(rules).at) < 3*time.Second {
		return r.(rules).list
	}
	rs, err := s.a.DB.All("SELECT * FROM patterns WHERE workspace_id=? AND active=1 ORDER BY id LIMIT 200", ws)
	if err != nil {
		return nil
	}
	out := []rule{}
	for _, r := range rs {
		if re, err := regexp.Compile(r.S("pattern")); err == nil {
			out = append(out, rule{r.I("id"), r.S("name"), r.S("kind"), r.S("agent"), r.S("how") == "each", re})
		}
	}
	s.rules.Store(ws, rules{time.Now(), out})
	return out
}

// What a state means, in the order in which a person should look at it.
var states = []struct{ Key, Label, Say string }{
	{"waits", "Waits for you", "A pattern of the kind “waits” fits one of the last four lines, and nothing has been written for 2 seconds."},
	{"stuck", "Stuck", "A pattern of the kind “stuck” fits one of the last eight lines, and nothing has been written for 10 seconds."},
	{"failed", "Failed", "The program ended with a code other than 0."},
	{"lost", "Lost", "The machine or the keeper of the terminal stopped, or the machine was removed."},
	{"away", "No contact", "The machine has not been heard for 45 seconds. The agent may well be at work."},
	{"quiet", "Quiet", "Nothing has been written for the number of minutes in your settings."},
	{"works", "At work", "Something was written recently, and no other rule fits."},
	{"starting", "Starting", "The machine has been asked to start it."},
	{"ended", "Ready", "The program ended with the code 0. Its work can be looked at."},
	{"stopped", "Stopped", "A person, a limit of time or a limit of cost ended it."},
}

func stateLabel(k string) string {
	for _, s := range states {
		if s.Key == k {
			return s.Label
		}
	}
	return k
}

const (
	waitLines  = 4
	stuckLines = 8
)

// judge decides how a running agent is, and says why. It uses only what it is given.
func judge(now, last int64, lines []string, rs []rule, name string, quiet int64) (state, why string) {
	silent := max(0, now-last)
	find := func(kind string, n int) (rule, string, bool) {
		for i := len(lines) - 1; i >= max(0, len(lines)-n); i-- {
			l := strings.TrimSpace(strings.Trim(lines[i], "│┃║| \t"))
			for _, r := range rs {
				if r.kind == kind && (r.agent == "" || r.agent == name) && r.re.MatchString(l) {
					return r, l, true
				}
			}
		}
		return rule{}, "", false
	}
	if silent >= 2000 {
		if r, l, ok := find("waits", waitLines); ok {
			return "waits", fmt.Sprintf("“%s” fits: %s", r.name, short(l, 160))
		}
	}
	if silent >= 10000 {
		if r, l, ok := find("stuck", stuckLines); ok {
			return "stuck", fmt.Sprintf("“%s” fits: %s", r.name, short(l, 160))
		}
	}
	if quiet > 0 && silent >= quiet*60000 {
		return "quiet", "Nothing was written for " + count(int(quiet), "minute", "minutes") + "."
	}
	return "works", ""
}

func short(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// number reads 1,204 or 12.5k or 0.0231.
func number(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	by := 1.0
	if n := len(s); n > 0 {
		switch s[n-1] {
		case 'k', 'K':
			by, s = 1e3, s[:n-1]
		case 'm', 'M':
			by, s = 1e6, s[:n-1]
		}
	}
	f, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", ""), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f*by > 1e12 {
		return 0, false
	}
	return f * by, true
}

// usage reads tokens and cost from finished lines. It returns what is left over as the beginning of the next line.
func usage(l Row, fresh string, rs []rule) (tail string, set Row) {
	all := l.S("tail") + fresh
	set = Row{}
	cut := strings.LastIndexAny(all, "\n\r")
	if cut < 0 {
		return all[max(0, len(all)-4000):], set
	}
	at := map[string]int64{"cost": l.I("cost"), "tokens_in": l.I("tokens_in"), "tokens_out": l.I("tokens_out")}
	for _, line := range strings.FieldsFunc(all[:cut], func(r rune) bool { return r == '\n' || r == '\r' }) {
		if len(line) > 4000 {
			continue
		}
		plain := ""
		for _, r := range rs {
			by := 1.0
			switch r.kind {
			case "cost":
				by = 1e6
			case "tokens_in", "tokens_out":
			default:
				continue
			}
			if r.agent != "" && r.agent != l.S("agent") {
				continue
			}
			if plain == "" {
				plain = term.Plain([]byte(line))
			}
			m := r.re.FindStringSubmatch(plain)
			if len(m) < 2 {
				continue
			}
			f, ok := number(m[1])
			if !ok {
				continue
			}
			n := int64(math.Round(f * by))
			if r.each {
				n += at[r.kind]
			} else {
				n = max(n, at[r.kind]) // a running total never becomes smaller
			}
			if n != at[r.kind] && n < 1e15 {
				at[r.kind] = n
				set[r.kind] = n
			}
		}
	}
	tail = all[cut+1:]
	return tail[max(0, len(tail)-4000):], set
}

// beat looks at every running agent and at the machines.
func (s *service) beat() {
	now := s.now()
	// machines that are silent, and those that are back
	rs, err := s.a.DB.All("SELECT id,workspace_id,name,seen_at,away FROM machines WHERE status='active' AND seen_at>0 AND away<>(seen_at<?)", now-away)
	if err != nil {
		slog.Error("machines", "err", err)
		return
	}
	for _, m := range rs {
		gone := !m.B("away")
		if err := s.tx(func(db store, later func(func())) error {
			if n, err := db.Changed("UPDATE machines SET away=? WHERE id=? AND away=?", gone, m.I("id"), m.I("away")); err != nil || n == 0 {
				return err
			}
			later(func() { s.moved(m.I("workspace_id"), 0) })
			if gone && db.Int("SELECT COUNT(*) FROM lanes WHERE machine_id=? AND status<>'ended'", m.I("id")) > 0 {
				return s.alarm(db, later, m.I("workspace_id"), "away", Row{}, fmt.Sprintf("No contact with %s, where agents are at work", m.S("name")))
			}
			return nil
		}); err != nil {
			slog.Error("machine", "err", err)
		}
	}
	ls, err := s.a.DB.All("SELECT l.*,m.seen_at,m.name AS machine FROM lanes l JOIN machines m ON m.id=l.machine_id WHERE l.status='running'")
	if err != nil {
		slog.Error("agents", "err", err)
		return
	}
	for _, l := range ls {
		s.judge(l)
	}
	// answers that did not arrive in time are not typed later into another question
	if _, err := s.a.DB.Run("UPDATE orders SET status='failed',body='',note=CASE sent WHEN 0 THEN 'The machine was not reached in time, so nothing was typed.' ELSE 'It is not certain whether this was typed. Look at the terminal.' END,ended_at=? WHERE kind='type' AND status='open' AND created_at<?", now, now-typeLife); err != nil {
		slog.Error("answers", "err", err)
	}
}

func (s *service) judge(l Row) {
	state, why := "", ""
	if l.I("seen_at") < s.now()-away {
		state, why = "away", fmt.Sprintf("%s has not been heard for %d seconds.", l.S("machine"), away)
	} else {
		v, err := s.view(l)
		if err != nil {
			return
		}
		last := max(l.I("out_at"), l.I("started_at")*1000)
		state, why = judge(time.Now().UnixMilli(), last, v.tail(stuckLines), s.patterns(l.I("workspace_id")), l.S("agent"), s.prefs(s.a.DB, l.I("workspace_id")).I("quiet"))
	}
	if state == l.S("state") && why == l.S("why") {
		return
	}
	if err := s.tx(func(db store, later func(func())) error { return s.turn(db, later, l, "running", state, why) }); err != nil {
		slog.Error("state", "lane", l.I("id"), "err", err)
	}
}

// turn changes the state of an agent once, writes it down and calls people when they asked for that.
func (s *service) turn(db store, later func(func()), l Row, status, state, why string) error {
	id, now := l.I("id"), s.now()
	was := db.Int("SELECT COUNT(*) FROM lanes WHERE id=? AND state=?", id, state) > 0
	at := now
	if was {
		at = db.Int("SELECT state_at FROM lanes WHERE id=?", id)
	}
	n, err := db.Changed("UPDATE lanes SET state=?,why=?,state_at=? WHERE id=? AND status=?", state, why, at, id, status)
	if err != nil || n == 0 {
		return err
	}
	later(func() { s.moved(l.I("workspace_id"), id) })
	if was {
		return nil
	}
	if err := mark(db, id, 0, "state", state, now); err != nil {
		return err
	}
	switch state {
	case "waits", "stuck", "quiet", "failed", "lost":
		return s.alarm(db, later, l.I("workspace_id"), state, l, fmt.Sprintf("%s: %s", stateLabel(state), l.S("title")))
	case "ended":
		return s.alarm(db, later, l.I("workspace_id"), "ready", l, "Ready to look at: "+l.S("title"))
	}
	return nil
}

// end closes an agent and moves its task on.
func (s *service) end(db store, later func(func()), l Row, e wire.End) error {
	id, now := l.I("id"), s.now()
	if n, err := db.Changed("UPDATE lanes SET status='ended',code=?,note=?,ended_at=? WHERE id=? AND status<>'ended'", e.Code, e.Note, now, id); err != nil || n == 0 {
		return err
	}
	state, why := "ended", "Ended with the code 0."
	switch {
	case e.How == "lost":
		state, why = "lost", e.Note
	case e.How == "stopped":
		state, why = "stopped", strings.TrimSpace("It was stopped. "+e.Note)
	case e.Code != 0:
		state, why = "failed", strings.TrimSpace(fmt.Sprintf("Ended with the code %d. %s", e.Code, e.Note))
	}
	if e.Left > 0 {
		why += fmt.Sprintf(" It had left %d programs running; they were ended too.", e.Left)
	}
	if err := s.turn(db, later, l, "ended", state, why); err != nil {
		return err
	}
	if _, err := db.Changed("UPDATE orders SET status='failed',body='',note='The agent had ended already.',ended_at=? WHERE lane_id=? AND status='open' AND kind IN ('start','type','stop','size')", now, id); err != nil {
		return err
	}
	to := "review"
	if state != "ended" {
		to = "failed"
	}
	if state == "ended" && db.Int("SELECT easy FROM tasks WHERE id=?", l.I("task_id")) == 1 {
		to = "done"
	}
	if _, err := db.Changed("UPDATE tasks SET status=?,note=?,ended_at=? WHERE id=? AND status='running'", to, why, now, l.I("task_id")); err != nil {
		return err
	}
	later(func() { go s.dispatch(l.I("workspace_id")); go s.index(id) })
	return nil
}

// index puts what was on the screen into the search.
func (s *service) index(id int64) {
	l, err := s.a.DB.One("SELECT * FROM lanes WHERE id=?", id)
	if err != nil || l == nil || l.I("stored") == 0 {
		return
	}
	v, err := s.view(l)
	if err != nil {
		return
	}
	t := v.text()
	if err := s.tx(func(db store, _ func(func())) error {
		if db.Int("SELECT stored FROM lanes WHERE id=?", id) == 0 { // deleted in the meantime
			return nil
		}
		if _, err := db.Changed("DELETE FROM said WHERE rowid=?", id); err != nil {
			return err
		}
		_, err := db.Changed("INSERT INTO said(rowid,title,text) VALUES(?,?,?)", id, l.S("title"), t)
		return err
	}); err != nil {
		slog.Error("search", "err", err)
	}
}
