package app

import (
	"encoding/json"
	"math"
	"strings"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
)

func apiTask(t Row) Row {
	return Row{"id": t.I("id"), "title": t.S("title"), "text": t.S("text"), "project": t.S("project"), "agent": t.S("agent"), "status": t.S("status"), "note": t.S("note"), "priority": t.I("priority"), "cost_limit": float64(t.I("cap")) / 1e6, "created_at": t.I("created_at"), "ended_at": t.I("ended_at")}
}

func apiLane(l Row) Row {
	return Row{"id": l.I("id"), "task": l.I("task_id"), "title": l.S("title"), "agent": l.S("agent"), "project": l.S("project"), "machine": l.S("machine"), "state": l.S("state"), "why": l.S("why"), "since": l.I("state_at"), "exit_code": l.I("code"), "result": l.S("verdict"), "branch": l.S("branch"), "files": unjs[[]string](l.S("touched")), "cost": float64(l.I("cost")) / 1e6, "tokens_in": l.I("tokens_in"), "tokens_out": l.I("tokens_out"), "started_at": l.I("started_at"), "ended_at": l.I("ended_at")}
}

func (s *service) apiRoutes() {
	a := s.a
	page := func(c *ctx) int64 { return min(max(1, Row{"n": c.F("page")}.I("n")), 1e6) }
	a.API("GET /api/v1/tasks", "viewer", func(c *ctx) error {
		q, args := "SELECT * FROM tasks WHERE workspace_id=?", []any{c.WSID()}
		if v := c.F("status"); v != "" {
			q, args = q+" AND status=?", append(args, v)
		}
		pg := page(c)
		rs, err := a.DB.All(q+" ORDER BY id DESC LIMIT 50 OFFSET ?", append(args, (pg-1)*50)...)
		if err != nil {
			return err
		}
		out := []Row{}
		for _, r := range rs {
			out = append(out, apiTask(r))
		}
		return c.JSON(200, Row{"data": out, "page": pg})
	})
	a.API("POST /api/v1/tasks", "editor", func(c *ctx) error {
		var in struct {
			Title, Text, Project, Agent string
			Priority                    *int64
			CostLimit                   float64 `json:"cost_limit"`
			Needs                       []int64
			Held                        bool
		}
		if json.NewDecoder(c.R.Body).Decode(&in) != nil {
			return userErr("Send a JSON object with title, project and agent.")
		}
		p := int64(1)
		if in.Priority != nil {
			p = *in.Priority
		}
		if in.CostLimit < 0 || in.CostLimit > 10000 {
			return userErr("cost_limit has to be between 0 and 10000.")
		}
		var t Row
		if err := s.tx(func(db store, later func(func())) error {
			id, err := s.add(db, later, c.WSID(), newTask{title: in.Title, text: in.Text, project: in.Project, agent: in.Agent, priority: p, cap: int64(math.Round(in.CostLimit * 1e6)), needs: in.Needs, held: in.Held, user: c.UID()})
			if err != nil {
				return err
			}
			t, err = taskOf(db, c.WSID(), id)
			return err
		}); err != nil {
			return err
		}
		return c.JSON(201, apiTask(t))
	})
	a.API("GET /api/v1/tasks/{id}", "viewer", func(c *ctx) error {
		t, err := taskOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		ls, err := a.DB.All("SELECT id FROM lanes WHERE task_id=? ORDER BY id", t.I("id"))
		if err != nil {
			return err
		}
		out, ids := apiTask(t), []int64{}
		for _, l := range ls {
			ids = append(ids, l.I("id"))
		}
		out["agents"] = ids
		return c.JSON(200, out)
	})
	a.API("GET /api/v1/agents", "viewer", func(c *ctx) error {
		q, args := "SELECT l.*,m.name AS machine FROM lanes l JOIN machines m ON m.id=l.machine_id WHERE l.workspace_id=?", []any{c.WSID()}
		if v := c.F("state"); v != "" {
			q, args = q+" AND l.state=?", append(args, v)
		}
		pg := page(c)
		rs, err := a.DB.All(q+" ORDER BY l.id DESC LIMIT 50 OFFSET ?", append(args, (pg-1)*50)...)
		if err != nil {
			return err
		}
		out := []Row{}
		for _, r := range rs {
			out = append(out, apiLane(r))
		}
		return c.JSON(200, Row{"data": out, "page": pg})
	})
	a.API("GET /api/v1/agents/{id}", "viewer", func(c *ctx) error {
		l, err := s.laneOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		return c.JSON(200, apiLane(l))
	})
	a.API("GET /api/v1/agents/{id}/text", "viewer", func(c *ctx) error {
		l, err := s.laneOf(a.DB, c.WSID(), c.ID("id"))
		if err != nil {
			return err
		}
		v, err := s.view(l)
		if err != nil {
			return err
		}
		return s.file(c, "agent-"+l.S("id")+".txt", v.text())
	})
	a.API("POST /api/v1/agents/{id}/stop", "editor", func(c *ctx) error {
		if err := s.tx(func(db store, later func(func())) error {
			l, err := s.laneOf(db, c.WSID(), c.ID("id"))
			if err != nil {
				return err
			}
			if l.S("status") == "ended" {
				return userErr("This agent has ended already.")
			}
			return s.halt(db, later, l, c.UID())
		}); err != nil {
			return err
		}
		return c.JSON(202, Row{"ok": true})
	})
	a.API("GET /api/v1/machines", "viewer", func(c *ctx) error {
		rs, err := a.DB.All("SELECT * FROM machines WHERE workspace_id=? AND status='active' ORDER BY id", c.WSID())
		if err != nil {
			return err
		}
		out := []Row{}
		for _, m := range rs {
			h := unjs[wire.Hello](m.S("offer"))
			ps, as := []string{}, []string{}
			for _, p := range h.Projects {
				ps = append(ps, p.Name)
			}
			for _, x := range h.Agents {
				as = append(as, x.Name)
			}
			out = append(out, Row{"id": m.I("id"), "name": m.S("name"), "contact": m.I("seen_at") >= s.now()-away, "places": places(m), "busy": a.DB.Int("SELECT COUNT(*) FROM lanes WHERE machine_id=? AND status<>'ended'", m.I("id")), "projects": ps, "agents": as, "system": strings.TrimSpace(m.S("system"))})
		}
		return c.JSON(200, Row{"data": out})
	})
}
