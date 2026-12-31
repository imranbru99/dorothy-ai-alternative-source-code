package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/platform"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/term"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
)

// busyKey tells a second runner that the key is in use.
var errTwo = errors.New("this key is in use by a runner with another working folder; add a second machine for it, or wait a minute after stopping the first")

// wireRoutes are the addresses of the machines. They have their own keys; keys of the API do not work here.
func (s *service) wireRoutes() {
	on := func(name string, fn func(m Row, r *http.Request, body []byte) (any, error)) {
		s.a.Mux.HandleFunc("POST /api/v1/machine/"+name, func(rw http.ResponseWriter, r *http.Request) {
			reply := func(code int, v any) {
				rw.Header().Set("Content-Type", "application/json")
				rw.Header().Set("Cache-Control", "no-store")
				rw.WriteHeader(code)
				_ = json.NewEncoder(rw).Encode(v)
			}
			tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || !strings.HasPrefix(tok, wire.KeyPrefix) {
				reply(401, Row{"error": "send the key of a machine"})
				return
			}
			const find = "SELECT m.* FROM machines m JOIN workspaces w ON w.id=m.workspace_id AND w.status='active' WHERE m.hash=? AND m.status='active'"
			m, err := s.a.DB.One(find, platform.Hash(tok))
			if err != nil {
				reply(500, Row{"error": "the control room has a problem"})
				return
			}
			if m == nil {
				reply(401, Row{"error": "this key does not work, or not any more"})
				return
			}
			b, err := io.ReadAll(r.Body)
			if err != nil {
				reply(413, Row{"error": "the message is too long"})
				return
			}
			v, err := fn(m, r, b)
			switch {
			case errors.Is(err, errTwo):
				reply(409, Row{"error": err.Error()})
			case asUser(err):
				reply(400, Row{"error": err.Error()})
			case err != nil:
				if r.Context().Err() == nil {
					slog.Error("machine", "call", name, "err", err)
				}
				reply(500, Row{"error": "the control room has a problem"})
			default:
				reply(200, v)
			}
		})
	}
	on("hello", s.hello)
	on("send", s.news)
	on("wait", s.wait)
}

func (s *service) hello(m Row, _ *http.Request, b []byte) (any, error) {
	var h wire.Hello
	if json.Unmarshal(b, &h) != nil || len(h.Boot) != 32 || h.Places < 1 || h.Places > 64 || len(h.Projects) > 100 || len(h.Agents) > 100 || len(h.Lanes) > 10000 {
		return nil, userErr("this message cannot be read; is the runner of the same version?")
	}
	for i, p := range h.Projects {
		if !wire.GoodName(p.Name) || !wire.GoodBranch(p.Base) {
			return nil, userErr("a project has a name that cannot be used")
		}
		h.Projects[i] = p
	}
	for i, a := range h.Agents {
		if !wire.GoodName(a.Name) || len(a.Projects) > 100 {
			return nil, userErr("an agent has a name that cannot be used")
		}
		h.Agents[i].Say = wire.Clean(a.Say, 200, false)
	}
	l := s.lock(m.I("id"))
	l.Lock()
	defer l.Unlock()
	if m.S("boot") != "" && m.S("boot") != h.Boot && m.I("seen_at") > s.now()-60 {
		return nil, errTwo
	}
	known := h.Lanes
	h.Lanes = nil
	err := s.tx(func(db store, later func(func())) error {
		if _, err := db.Changed("UPDATE machines SET boot=?,offer=?,version=?,system=?,seen_at=?,away=0 WHERE id=?", h.Boot, js(h), wire.Clean(h.Version, 40, false), wire.Clean(h.System, 40, false), s.now(), m.I("id")); err != nil {
			return err
		}
		// agents the runner does not have any more, unless their start is still on its way
		ls, err := db.All("SELECT * FROM lanes l WHERE machine_id=? AND status<>'ended' AND NOT EXISTS(SELECT 1 FROM orders o WHERE o.lane_id=l.id AND o.kind='start' AND o.status='open')", m.I("id"))
		if err != nil {
			return err
		}
		for _, l := range ls {
			if !slices.Contains(known, l.I("id")) {
				if err := s.end(db, later, l, wire.End{How: "lost", Code: -1, Note: "The runner on the machine does not know this agent; its working folder is another one or was emptied."}); err != nil {
					return err
				}
			}
		}
		later(func() { s.moved(m.I("workspace_id"), 0); go s.dispatch(m.I("workspace_id")) })
		return nil
	})
	return wire.Welcome{Machine: m.S("name")}, err
}

// heard notes a sign of life, and refuses a runner that is not the one that said hello.
func (s *service) heard(m Row, boot string) error {
	if m.S("boot") != boot {
		return errTwo
	}
	_, err := s.a.DB.Run("UPDATE machines SET seen_at=? WHERE id=? AND boot=?", s.now(), m.I("id"), boot)
	return err
}

func (s *service) wait(m Row, r *http.Request, b []byte) (any, error) {
	var w wire.Wait
	if json.Unmarshal(b, &w) != nil {
		return nil, userErr("this message cannot be read")
	}
	if err := s.heard(m, w.Boot); err != nil {
		return nil, err
	}
	end := time.After(25 * time.Second)
	for {
		bell := s.bell(m.I("id"))
		rs, err := s.a.DB.All("SELECT o.id,o.body,o.kind,o.created_at FROM orders o JOIN machines m ON m.id=o.machine_id AND m.status='active' WHERE o.machine_id=? AND o.status='open' ORDER BY o.id LIMIT 500", m.I("id"))
		if err != nil {
			return nil, err
		}
		out := []wire.Order{}
		for _, r := range rs {
			if slices.Contains(w.Known, r.I("id")) || r.S("kind") == wire.Type && r.I("created_at") < s.now()-typeLife || len(out) == 50 {
				continue
			}
			o := unjs[wire.Order](r.S("body"))
			o.ID = r.I("id")
			out = append(out, o)
			if _, err := s.a.DB.Run("UPDATE orders SET sent=1 WHERE id=?", o.ID); err != nil {
				return nil, err
			}
		}
		if len(out) > 0 {
			return out, nil
		}
		select {
		case <-r.Context().Done():
			return out, nil
		case <-s.bg.Done():
			return out, nil
		case <-end:
			return out, nil
		case <-bell:
		}
	}
}

func (s *service) news(m Row, _ *http.Request, b []byte) (any, error) {
	var n wire.News
	if json.Unmarshal(b, &n) != nil || len(n.Lanes) > 10000 || len(n.Done) > 1000 {
		return nil, userErr("this message cannot be read")
	}
	l := s.lock(m.I("id"))
	l.Lock()
	defer l.Unlock()
	if err := s.heard(m, n.Boot); err != nil {
		return nil, err
	}
	g := wire.Got{Have: map[int64]int64{}}
	for _, x := range n.Lanes {
		if err := s.lane(m, x, &g); err != nil {
			return nil, err
		}
	}
	for _, d := range n.Done {
		if err := s.done(m, d); err != nil {
			return nil, err
		}
		g.Done = append(g.Done, d.ID)
	}
	return g, nil
}

// lane takes what is new about one agent. Everything may arrive twice; only what goes on exactly where the stored
// output ends is added.
func (s *service) lane(m Row, x wire.Lane, g *wire.Got) error {
	var show func()
	err := s.tx(func(db store, later func(func())) error {
		l, err := db.One("SELECT * FROM lanes WHERE id=? AND machine_id=?", x.ID, m.I("id"))
		if err != nil {
			return err
		}
		if l == nil {
			g.Drop = append(g.Drop, x.ID)
			return nil
		}
		id, have := l.I("id"), l.I("have")
		set := Row{}
		if l.S("status") == "starting" {
			set["status"], set["started_at"] = "running", s.now()
			l["status"], l["started_at"] = "running", s.now()
		}
		if x.Branch != "" && wire.GoodBranch(x.Branch) {
			set["branch"] = x.Branch
		}
		if x.Cols > 0 && x.Rows > 0 {
			w, h := term.Fit(x.Cols, x.Rows)
			if int64(w) != l.I("cols") || int64(h) != l.I("rows") || db.Int("SELECT COUNT(*) FROM sizes WHERE lane_id=?", id) == 0 {
				if _, err := db.Changed("INSERT INTO sizes(lane_id,off,cols,rows) VALUES(?,?,?,?) ON CONFLICT(lane_id,off) DO UPDATE SET cols=excluded.cols,rows=excluded.rows", id, have, w, h); err != nil {
					return err
				}
				set["cols"], set["rows"] = w, h
				show = func() { s.show(l, 0, nil, 0, w, h) }
			}
		}
		if len(x.Out) > 0 && x.Skip >= 0 && x.Skip <= x.Off && x.Off-x.Skip == have {
			data := x.Out
			if x.Skip > 0 {
				data = append(fmt.Appendf(nil, "\x18\x1b[0m\r\n[%d bytes are left out here: there was more than could be sent]\r\n", x.Skip), data...)
			}
			at := max(time.Now().UnixMilli()-min(max(x.Ago, 0), 7*86400000), l.I("out_at"))
			if _, err := db.Changed("INSERT INTO chunks(lane_id,off,at,size,data) VALUES(?,?,?,?,?)", id, x.Off, at, len(x.Out), data); err != nil {
				return err
			}
			have = x.Off + int64(len(x.Out))
			set["have"], set["out_at"], set["stored"] = have, at, l.I("stored")+int64(len(data))
			if set.I("stored") > mostStored {
				freed, err := trim(db, id, set.I("stored")-mostStored)
				if err != nil {
					return err
				}
				set["stored"], set["cut"] = set.I("stored")-freed, 1
			}
			tail, more := usage(l, string(data), s.patterns(m.I("workspace_id")))
			set["tail"] = []byte(tail)
			for k, v := range more {
				set[k] = v
			}
			if c, lim := more.I("cost"), l.I("cap"); lim > 0 && c >= lim && l.S("status") == "running" && db.Int("SELECT COUNT(*) FROM orders WHERE lane_id=? AND kind='stop'", id) == 0 {
				if err := s.order(db, later, l, 0, wire.Order{Kind: wire.Stop}); err != nil {
					return err
				}
				if err := mark(db, id, 0, "cost", fmt.Sprintf("The limit of %s was reached, so it was asked to stop.", coins(lim)), s.now()); err != nil {
					return err
				}
				if err := s.alarm(db, later, l.I("workspace_id"), "cost", l, "The limit of cost was reached: "+l.S("title")); err != nil {
					return err
				}
			}
			before := show
			show = func() {
				if before != nil {
					before()
				}
				s.show(l, x.Off, data, int64(len(x.Out)), 0, 0)
			}
		}
		g.Have[id] = have
		if x.Seen {
			set["touched"] = js(paths(x.Touched))
		}
		if w := x.Work; w != nil {
			if len(w.Files) > wire.MostFiles {
				w.Files = w.Files[:wire.MostFiles]
			}
			names := []string{}
			for i := range w.Files {
				w.Files[i].Path = wire.Clean(w.Files[i].Path, 1000, false)
				names = append(names, w.Files[i].Path)
			}
			if len(w.Patch) > wire.MostPatch+100 {
				w.Patch, w.Cut = "", true
			}
			set["files"], set["touched"], set["ignored"], set["patch"], set["patch_cut"], set["work_note"], set["work_at"] = js(w.Files), js(names), js(paths(w.Ignored)), strings.ToValidUTF8(w.Patch, "�"), w.Cut, wire.Clean(w.Note, 600, false), s.now()
			set["base"], set["head"] = "", ""
			if wire.GoodSum(w.Base) && wire.GoodSum(w.Head) {
				set["base"], set["head"] = w.Base, w.Head
			}
		}
		if len(set) > 0 {
			if err := update(db, "lanes", id, set); err != nil {
				return err
			}
			if set["status"] != nil {
				if err := s.turn(db, later, l, "running", "works", ""); err != nil {
					return err
				}
			}
		}
		if x.Seen || x.Work != nil {
			if err := s.clash(db, later, l); err != nil {
				return err
			}
			later(func() { s.moved(l.I("workspace_id"), id) })
		}
		if x.End != nil {
			e := *x.End
			e.Note, e.Left = wire.Clean(e.Note, 600, false), max(0, e.Left)
			if err := s.end(db, later, l, e); err != nil {
				return err
			}
			g.Ended = append(g.Ended, id)
		}
		return nil
	})
	if err == nil && show != nil {
		show()
	}
	return err
}

func update(db store, table string, id int64, set Row) error {
	cols, args := []string{}, []any{}
	for k, v := range set {
		cols, args = append(cols, k+"=?"), append(args, v)
	}
	_, err := db.Changed("UPDATE "+table+" SET "+strings.Join(cols, ",")+" WHERE id=?", append(args, id)...)
	return err
}

func paths(in []string) []string {
	out := []string{}
	for _, p := range in {
		if p = wire.Clean(p, 1000, false); p != "" && len(out) < wire.MostFiles {
			out = append(out, p)
		}
	}
	return out
}

// trim forgets the oldest output, at least so many bytes.
func trim(db store, lane, over int64) (freed int64, err error) {
	rs, err := db.All("SELECT off,length(data) AS n FROM chunks WHERE lane_id=? ORDER BY off", lane)
	if err != nil {
		return 0, err
	}
	for _, r := range rs[:max(0, len(rs)-1)] {
		if freed >= over+mostStored/8 { // not a little with every piece
			break
		}
		if _, err := db.Changed("DELETE FROM chunks WHERE lane_id=? AND off=?", lane, r.I("off")); err != nil {
			return freed, err
		}
		freed += r.I("n")
	}
	return freed, nil
}

// clash finds other open work on the same files.
func (s *service) clash(db store, later func(func()), l Row) error {
	me, err := db.One("SELECT id,touched,(SELECT from_lane FROM tasks t WHERE t.id=lanes.task_id) AS before FROM lanes WHERE id=?", l.I("id"))
	if err != nil {
		return err
	}
	mine := unjs[[]string](me.S("touched"))
	if len(mine) == 0 {
		return nil
	}
	rs, err := db.All(openWork, l.I("workspace_id"), l.S("project"), l.I("id"))
	if err != nil {
		return err
	}
	for _, o := range rs {
		both := common(mine, unjs[[]string](o.S("touched")))
		if len(both) == 0 || kin(me, o) {
			continue
		}
		a, b := min(l.I("id"), o.I("id")), max(l.I("id"), o.I("id"))
		n, err := db.Changed("INSERT OR IGNORE INTO clashes(a,b,at) VALUES(?,?,?)", a, b, s.now())
		if err != nil {
			return err
		}
		if n > 0 {
			if err := s.alarm(db, later, l.I("workspace_id"), "clash", l, fmt.Sprintf("Two agents change %s: %s and %s", both[0], l.S("title"), o.S("title"))); err != nil {
				return err
			}
		}
	}
	return nil
}

func common(a, b []string) []string {
	has := map[string]bool{}
	for _, x := range a {
		has[x] = true
	}
	out := []string{}
	for _, x := range b {
		if has[x] {
			out = append(out, x)
		}
	}
	slices.Sort(out)
	return out
}

// done closes an order.
func (s *service) done(m Row, d wire.Done) error {
	return s.tx(func(db store, later func(func())) error {
		o, err := db.One("SELECT * FROM orders WHERE id=? AND machine_id=?", d.ID, m.I("id"))
		if err != nil || o == nil || o.S("status") == "done" {
			return err
		}
		if o.S("status") == "failed" && o.S("kind") != wire.Type {
			return nil
		}
		status, now, note := "done", s.now(), wire.Clean(d.Note, 1000, false)
		if !d.OK {
			status = "failed"
		}
		if _, err := db.Changed("UPDATE orders SET status=?,note=?,body='',ended_at=? WHERE id=?", status, note, now, d.ID); err != nil {
			return err
		}
		l, err := db.One("SELECT * FROM lanes WHERE id=?", o.I("lane_id"))
		if err != nil || l == nil {
			return err
		}
		id := l.I("id")
		later(func() { s.moved(l.I("workspace_id"), id) })
		switch o.S("kind") {
		case wire.Start:
			if d.OK {
				return nil // the agent itself tells that it is there
			}
			if l.S("status") != "starting" {
				return nil
			}
			if d.Later { // back into the row, without this try
				if _, err := db.Changed("UPDATE tasks SET status='waiting',note=?,retry_at=? WHERE id=? AND status='running'", note, now+60, l.I("task_id")); err != nil {
					return err
				}
				_, err := db.Changed("DELETE FROM lanes WHERE id=?", id)
				return err
			}
			return s.end(db, later, l, wire.End{How: "failed", Code: -1, Note: note})
		case wire.Merge:
			if !d.OK || !wire.GoodSum(d.Head) {
				return nil
			}
			if _, err := db.Changed("UPDATE lanes SET verdict='merged',merged=? WHERE id=?", d.Head, id); err != nil {
				return err
			}
			if err := mark(db, id, o.I("user_id"), "merged", d.Head, now); err != nil {
				return err
			}
			if _, err := db.Changed("UPDATE tasks SET status='done',ended_at=? WHERE id=? AND status IN ('review','failed')", now, l.I("task_id")); err != nil {
				return err
			}
			later(func() { go s.dispatch(l.I("workspace_id")) })
		case wire.Remove:
			if !d.OK {
				return nil
			}
			kept := ""
			if strings.HasPrefix(note, "refs/gantry/") {
				kept = note
			}
			if _, err := db.Changed("UPDATE lanes SET put_away=1,kept=?,verdict=CASE verdict WHEN '' THEN 'put away' ELSE verdict END WHERE id=?", kept, id); err != nil {
				return err
			}
			return mark(db, id, o.I("user_id"), "removed", kept, now)
		}
		return nil
	})
}

func coins(micro int64) string {
	s := fmt.Sprintf("$%.4f", float64(micro)/1e6)
	for strings.HasSuffix(s, "0") && len(s)-strings.IndexByte(s, '.') > 3 {
		s = s[:len(s)-1]
	}
	return s
}
