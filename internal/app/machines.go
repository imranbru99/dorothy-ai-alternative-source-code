package app

import (
	"fmt"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/platform"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
)

func (s *service) newMachine(db store, ws, user int64, name, key string) (int64, error) {
	return db.Insert("machines", Row{"workspace_id": ws, "name": name, "hash": platform.Hash(key), "user_id": user, "created_at": s.now()})
}

func (s *service) machineRoutes() {
	a := s.a
	a.Member("GET /app/machines", "viewer", func(c *ctx) error {
		ms, err := a.DB.All("SELECT * FROM machines WHERE workspace_id=? AND status='active' ORDER BY name", c.WSID())
		if err != nil {
			return err
		}
		ls, err := a.DB.All("SELECT id,machine_id,title,state,agent FROM lanes WHERE workspace_id=? AND status<>'ended' ORDER BY id", c.WSID())
		if err != nil {
			return err
		}
		for _, m := range ms {
			on := []Row{}
			for _, l := range ls {
				if l.I("machine_id") == m.I("id") {
					on = append(on, l)
				}
			}
			h := unjs[wire.Hello](m.S("offer"))
			m["On"], m["Offer"], m["Room"] = on, h, places(m)
			free := []int{}
			for range max(0, places(m)-int64(len(on))) {
				free = append(free, 0)
			}
			m["Free"], m["Here"] = free, m.I("seen_at") >= s.now()-away
		}
		old, err := a.DB.All("SELECT name,created_at FROM machines WHERE workspace_id=? AND status='revoked' ORDER BY id DESC LIMIT 20", c.WSID())
		if err != nil {
			return err
		}
		return c.Render("machines", Row{"Title": "Machines", "Rows": ms, "Old": old})
	})
	a.Member("GET /app/machines/add", "manager", func(c *ctx) error { return c.Render("machine_add", Row{"Title": "Add a machine"}) })
	a.Member("POST /app/machines", "manager", func(c *ctx) error {
		name := wire.Clean(c.F("name"), 60, false)
		if name == "" {
			return userErr("Give the machine a name.")
		}
		key := wire.KeyPrefix + platform.Token(24)
		if err := s.tx(func(db store, _ func(func())) error {
			if lim, ok := a.PlanOf(c.WS).Limits["machines"]; ok && lim >= 0 && db.Int("SELECT COUNT(*) FROM machines WHERE workspace_id=? AND status='active'", c.WSID()) >= lim {
				return userErr("Your plan includes %d machines. Upgrade to add more.", lim)
			}
			_, err := s.newMachine(db, c.WSID(), c.UID(), name, key)
			return err
		}); err != nil {
			return err
		}
		c.Audit("machine.add", name)
		return c.Render("machine_add", Row{"Title": "Add a machine", "Name": name, "Key": key, "Server": a.Cfg.BaseURL})
	})
	one := func(name string, fn func(c *ctx, m Row) (string, error)) {
		a.Member("POST /app/machines/{id}/"+name, "manager", func(c *ctx) error {
			m, err := machineOf(a.DB, c.WSID(), c.ID("id"))
			if err != nil {
				return err
			}
			if m.S("status") != "active" {
				return userErr("This machine was removed.")
			}
			msg, err := fn(c, m)
			if err != nil {
				return err
			}
			c.Audit("machine."+name, m.S("name"))
			s.moved(c.WSID(), 0)
			go s.dispatch(c.WSID())
			return c.Go("/app/machines", msg)
		})
	}
	one("set", func(c *ctx, m Row) (string, error) {
		n := Row{"v": c.F("places")}.I("v")
		if n < 0 || n > 64 {
			return "", userErr("Places: a number from 0 to 64. 0 means as many as the machine's file says.")
		}
		name := wire.Clean(c.F("name"), 60, false)
		if name == "" {
			return "", userErr("Give the machine a name.")
		}
		_, err := a.DB.Run("UPDATE machines SET places=?,name=?,pause=? WHERE id=?", n, name, c.F("pause") == "1", m.I("id"))
		return "Saved.", err
	})
	one("stop", func(c *ctx, m Row) (string, error) {
		n, err := s.stopMany(c, m.I("id"))
		return fmt.Sprintf("%s asked to stop, and %s takes nothing new.", count(n, "agent was", "agents were"), m.S("name")), err
	})
	one("remove", func(c *ctx, m Row) (string, error) {
		return m.S("name") + " was removed. Its key does not work any more. What is still running there can only be stopped there: gantry stop all", s.tx(func(db store, later func(func())) error {
			if _, err := db.Changed("UPDATE machines SET status='revoked',offer='{}' WHERE id=?", m.I("id")); err != nil {
				return err
			}
			if _, err := db.Changed("UPDATE orders SET status='failed',body='',note='The machine was removed.',ended_at=? WHERE machine_id=? AND status='open'", s.now(), m.I("id")); err != nil {
				return err
			}
			ls, err := db.All("SELECT * FROM lanes WHERE machine_id=? AND status<>'ended'", m.I("id"))
			if err != nil {
				return err
			}
			for _, l := range ls {
				if err := s.end(db, later, l, wire.End{How: "lost", Code: -1, Note: "The machine was removed from the control room. The program may still be running there."}); err != nil {
					return err
				}
			}
			later(func() { s.ring(m.I("id")) })
			return nil
		})
	})
}
