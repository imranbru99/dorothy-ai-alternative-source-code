// Package app is the control room: machines, tasks, agents at work, their terminals and what came out.
package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/agent"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/platform"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
)

type (
	// Row is a database record.
	Row = platform.Row
	ctx = platform.Ctx
)

func userErr(f string, a ...any) error { return platform.UserError(fmt.Sprintf(f, a...)) }

func asUser(err error) bool { var u platform.UserError; return errors.As(err, &u) }

const schema = `
CREATE TABLE IF NOT EXISTS machines(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, name TEXT NOT NULL, hash TEXT NOT NULL UNIQUE, status TEXT NOT NULL DEFAULT 'active', places INTEGER NOT NULL DEFAULT 0, pause INTEGER NOT NULL DEFAULT 0, offer TEXT NOT NULL DEFAULT '{}', boot TEXT NOT NULL DEFAULT '', version TEXT NOT NULL DEFAULT '', system TEXT NOT NULL DEFAULT '', seen_at INTEGER NOT NULL DEFAULT 0, away INTEGER NOT NULL DEFAULT 0, user_id INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_machines ON machines(workspace_id);
CREATE TABLE IF NOT EXISTS tasks(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, title TEXT NOT NULL, text TEXT NOT NULL DEFAULT '', project TEXT NOT NULL, agent TEXT NOT NULL, machine_id INTEGER NOT NULL DEFAULT 0, guide_id INTEGER NOT NULL DEFAULT 0, priority INTEGER NOT NULL DEFAULT 1, cap INTEGER NOT NULL DEFAULT 0, easy INTEGER NOT NULL DEFAULT 0, start_from TEXT NOT NULL DEFAULT '', from_lane INTEGER NOT NULL DEFAULT 0, timer_id INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'waiting', note TEXT NOT NULL DEFAULT '', retry_at INTEGER NOT NULL DEFAULT 0, user_id INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, ended_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_tasks ON tasks(workspace_id,status);
CREATE TABLE IF NOT EXISTS needs(task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE, needs_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE, PRIMARY KEY(task_id,needs_id));
CREATE TABLE IF NOT EXISTS lanes(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, task_id INTEGER NOT NULL DEFAULT 0, machine_id INTEGER NOT NULL, agent TEXT NOT NULL, project TEXT NOT NULL, title TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'starting', state TEXT NOT NULL DEFAULT 'starting', why TEXT NOT NULL DEFAULT '', state_at INTEGER NOT NULL DEFAULT 0, branch TEXT NOT NULL DEFAULT '', code INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL DEFAULT '', cols INTEGER NOT NULL DEFAULT 100, rows INTEGER NOT NULL DEFAULT 28,
 have INTEGER NOT NULL DEFAULT 0, stored INTEGER NOT NULL DEFAULT 0, cut INTEGER NOT NULL DEFAULT 0, out_at INTEGER NOT NULL DEFAULT 0, tail BLOB NOT NULL DEFAULT '', touched TEXT NOT NULL DEFAULT '[]', files TEXT NOT NULL DEFAULT '[]', ignored TEXT NOT NULL DEFAULT '[]', patch TEXT NOT NULL DEFAULT '', patch_cut INTEGER NOT NULL DEFAULT 0, base TEXT NOT NULL DEFAULT '', head TEXT NOT NULL DEFAULT '', work_note TEXT NOT NULL DEFAULT '', work_at INTEGER NOT NULL DEFAULT 0,
 cost INTEGER NOT NULL DEFAULT 0, tokens_in INTEGER NOT NULL DEFAULT 0, tokens_out INTEGER NOT NULL DEFAULT 0, cap INTEGER NOT NULL DEFAULT 0, verdict TEXT NOT NULL DEFAULT '', merged TEXT NOT NULL DEFAULT '', kept TEXT NOT NULL DEFAULT '', put_away INTEGER NOT NULL DEFAULT 0, user_id INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, started_at INTEGER NOT NULL DEFAULT 0, ended_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_lanes ON lanes(workspace_id,status);
CREATE INDEX IF NOT EXISTS ix_lanes_machine ON lanes(machine_id,status);
CREATE INDEX IF NOT EXISTS ix_lanes_task ON lanes(task_id);
CREATE TABLE IF NOT EXISTS chunks(lane_id INTEGER NOT NULL REFERENCES lanes(id) ON DELETE CASCADE, off INTEGER NOT NULL, at INTEGER NOT NULL, size INTEGER NOT NULL, data BLOB NOT NULL, PRIMARY KEY(lane_id,off)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS sizes(lane_id INTEGER NOT NULL REFERENCES lanes(id) ON DELETE CASCADE, off INTEGER NOT NULL, cols INTEGER NOT NULL, rows INTEGER NOT NULL, PRIMARY KEY(lane_id,off));
CREATE TABLE IF NOT EXISTS marks(id INTEGER PRIMARY KEY AUTOINCREMENT, lane_id INTEGER NOT NULL REFERENCES lanes(id) ON DELETE CASCADE, kind TEXT NOT NULL, text TEXT NOT NULL DEFAULT '', user_id INTEGER NOT NULL DEFAULT 0, at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_marks ON marks(lane_id,id);
CREATE TABLE IF NOT EXISTS orders(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, machine_id INTEGER NOT NULL REFERENCES machines(id) ON DELETE CASCADE, lane_id INTEGER NOT NULL REFERENCES lanes(id) ON DELETE CASCADE, kind TEXT NOT NULL, body TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'open', sent INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL DEFAULT '', user_id INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, ended_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_orders ON orders(machine_id,status);
CREATE INDEX IF NOT EXISTS ix_orders_lane ON orders(lane_id,kind);
CREATE TABLE IF NOT EXISTS clashes(a INTEGER NOT NULL REFERENCES lanes(id) ON DELETE CASCADE, b INTEGER NOT NULL REFERENCES lanes(id) ON DELETE CASCADE, at INTEGER NOT NULL, PRIMARY KEY(a,b));
CREATE TABLE IF NOT EXISTS calls(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE, alarm_id INTEGER NOT NULL, name TEXT NOT NULL, way TEXT NOT NULL, kind TEXT NOT NULL, lane_id INTEGER NOT NULL DEFAULT 0, body TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'open', tries INTEGER NOT NULL DEFAULT 0, next_at INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_calls ON calls(status,next_at);
CREATE TABLE IF NOT EXISTS prefs(workspace_id INTEGER PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE, quiet INTEGER NOT NULL DEFAULT 5, keep_days INTEGER NOT NULL DEFAULT 60, hold INTEGER NOT NULL DEFAULT 0);
CREATE VIRTUAL TABLE IF NOT EXISTS said USING fts5(title, text, tokenize='unicode61 remove_diacritics 2');
CREATE TRIGGER IF NOT EXISTS lanes_said AFTER DELETE ON lanes BEGIN DELETE FROM said WHERE rowid=old.id; END;
INSERT INTO said(said, rank) VALUES('secure-delete', 1);
`

// Limits of the server.
const (
	mostStored = 4 << 20 // bytes of output of one agent
	away       = 45      // seconds of silence of a machine
	typeLife   = 30      // seconds in which an answer has to arrive
)

type service struct {
	a   *platform.App
	bg  context.Context
	now func() int64

	mu     sync.Mutex
	views  map[int64]*view
	bells  map[int64]chan struct{}
	locks  map[int64]*sync.Mutex
	plan   sync.Mutex
	rules  sync.Map // workspace -> compiled patterns
	calls  sync.Mutex
	drafts sync.WaitGroup
}

func newService(bg context.Context, a *platform.App) *service {
	return &service{a: a, bg: bg, now: platform.Now, views: map[int64]*view{}, bells: map[int64]chan struct{}{}, locks: map[int64]*sync.Mutex{}}
}

// reader is a database or a transaction.
type reader interface {
	All(q string, args ...any) ([]Row, error)
	One(q string, args ...any) (Row, error)
	Int(q string, args ...any) int64
}

// store offers the helpers of the database inside a transaction.
type store struct{ tx *sql.Tx }

func (s store) All(q string, args ...any) ([]Row, error) {
	rows, err := s.tx.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []Row{}
	for rows.Next() {
		vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		r := Row{}
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				r[c] = string(b)
			} else {
				r[c] = vals[i]
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s store) One(q string, args ...any) (Row, error) {
	rs, err := s.All(q, args...)
	if err != nil || len(rs) == 0 {
		return nil, err
	}
	return rs[0], nil
}

func (s store) Int(q string, args ...any) int64 {
	var n sql.NullInt64
	if s.tx.QueryRow(q, args...).Scan(&n) != nil {
		return 0
	}
	return n.Int64
}

func (s store) Changed(q string, args ...any) (int64, error) {
	r, err := s.tx.Exec(q, args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

func (s store) Insert(table string, r Row) (int64, error) {
	cols, marks, args := []string{}, []string{}, []any{}
	for k, v := range r {
		cols, marks, args = append(cols, k), append(marks, "?"), append(args, v)
	}
	res, err := s.tx.Exec("INSERT INTO "+table+"("+strings.Join(cols, ",")+") VALUES("+strings.Join(marks, ",")+")", args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// tx runs fn in one transaction. Functions given to later run after it has been stored.
func (s *service) tx(fn func(db store, later func(func())) error) error {
	t, err := s.a.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = t.Rollback() }()
	after := []func(){}
	if err := fn(store{t}, func(f func()) { after = append(after, f) }); err != nil {
		return err
	}
	if err := t.Commit(); err != nil {
		return err
	}
	for _, f := range after {
		f()
	}
	return nil
}

// got turns a missing record into the 404 page.
func got(r Row, err error) (Row, error) {
	if err == nil && r == nil {
		err = platform.ErrNotFound
	}
	return r, err
}

func js(v any) string { b, _ := json.Marshal(v); return string(b) }

func unjs[T any](s string) T { var v T; _ = json.Unmarshal([]byte(s), &v); return v }

func (s *service) laneOf(db reader, ws, id int64) (Row, error) {
	return got(db.One("SELECT l.*,m.name AS machine,m.offer,m.seen_at,m.status AS machine_status FROM lanes l JOIN machines m ON m.id=l.machine_id WHERE l.id=? AND l.workspace_id=?", id, ws))
}

func taskOf(db reader, ws, id int64) (Row, error) {
	return got(db.One("SELECT * FROM tasks WHERE id=? AND workspace_id=?", id, ws))
}

func machineOf(db reader, ws, id int64) (Row, error) {
	return got(db.One("SELECT * FROM machines WHERE id=? AND workspace_id=?", id, ws))
}

func laneHref(id int64) string { return fmt.Sprintf("/app/lanes/%d", id) }
func taskHref(id int64) string { return fmt.Sprintf("/app/tasks/%d", id) }

// moved tells open pages that something is different.
func (s *service) moved(ws, lane int64) {
	s.a.Hub.Publish(fmt.Sprintf("ws:%d", ws), "moved", Row{"lane": lane})
}

func mark(db store, lane, user int64, kind, text string, at int64) error {
	_, err := db.Insert("marks", Row{"lane_id": lane, "user_id": user, "kind": kind, "text": text, "at": at})
	return err
}

// order writes down something a machine has to do.
func (s *service) order(db store, later func(func()), l Row, user int64, o wire.Order) error {
	o.Lane = l.I("id")
	if _, err := db.Insert("orders", Row{"workspace_id": l.I("workspace_id"), "machine_id": l.I("machine_id"), "lane_id": o.Lane, "kind": o.Kind, "body": js(o), "user_id": user, "created_at": s.now()}); err != nil {
		return err
	}
	later(func() { s.ring(l.I("machine_id")) })
	return nil
}

func (s *service) bell(machine int64) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bells[machine] == nil {
		s.bells[machine] = make(chan struct{})
	}
	return s.bells[machine]
}

// ring wakes a machine that is waiting for orders.
func (s *service) ring(machine int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.bells[machine]; c != nil {
		close(c)
		delete(s.bells, machine)
	}
}

func (s *service) lock(machine int64) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locks[machine] == nil {
		s.locks[machine] = &sync.Mutex{}
	}
	return s.locks[machine]
}

// names are the people of a workspace.
func (s *service) names(ws int64) map[int64]string {
	rs, _ := s.a.DB.All("SELECT u.id,u.name FROM members m JOIN users u ON u.id=m.user_id WHERE m.workspace_id=?", ws)
	m := map[int64]string{}
	for _, r := range rs {
		m[r.I("id")] = r.S("name")
	}
	return m
}

func (s *service) prefs(db reader, ws int64) Row {
	r, _ := db.One("SELECT * FROM prefs WHERE workspace_id=?", ws)
	if r == nil {
		r = Row{"quiet": int64(5), "keep_days": int64(60), "hold": int64(0)}
	}
	return r
}

// model is the connection a workspace uses, its own or the shared one.
func (s *service) model(ws int64) agent.Model {
	t := .2
	w, _ := s.a.DB.One("SELECT * FROM workspaces WHERE id=?", ws)
	if w.S("llm_base") != "" && w.S("llm_model") != "" {
		return agent.Model{Base: w.S("llm_base"), Name: w.S("llm_model"), Key: s.a.Open(w.S("llm_key")), AllowPrivate: s.a.Cfg.AllowPrivateNet, Temperature: &t, MaxTokens: 1200}
	}
	return agent.Model{Base: s.a.Cfg.LLMBase, Name: s.a.Cfg.LLMModel, Key: s.a.Cfg.LLMKey, AllowPrivate: true, Temperature: &t, MaxTokens: 1200}
}

// Setup adds the product to the platform.
func Setup(bg context.Context, a *platform.App) error {
	s := newService(bg, a)
	if err := s.prepare(); err != nil {
		return err
	}
	a.Every(bg, 2*time.Second, func(context.Context) { s.beat() })
	a.Every(bg, 5*time.Second, func(context.Context) { s.dispatchAll() })
	a.Every(bg, 5*time.Second, func(context.Context) { s.deliver() })
	a.Every(bg, 20*time.Second, func(context.Context) { s.timers() })
	a.Every(bg, time.Hour, func(context.Context) { s.forget() })
	return nil
}

func (s *service) prepare() error {
	if _, err := s.a.DB.Exec(schema); err != nil {
		return err
	}
	if err := s.modules(); err != nil {
		return err
	}
	s.wallRoutes()
	s.laneRoutes()
	s.taskRoutes()
	s.machineRoutes()
	s.wireRoutes()
	s.numberRoutes()
	s.alarmRoutes()
	s.apiRoutes()
	s.a.Dashboard = s.wall
	s.a.Starter = s.starter
	return nil
}

// forget deletes output that is older than a workspace wants to keep it.
func (s *service) forget() {
	const old = "SELECT l.id FROM lanes l LEFT JOIN prefs p ON p.workspace_id=l.workspace_id WHERE l.ended_at>0 AND l.stored>0 AND l.ended_at<?-86400*COALESCE(p.keep_days,60)"
	rs, err := s.a.DB.All(old, s.now())
	for _, r := range rs {
		if e := s.tx(func(db store, _ func(func())) error { return wipe(db, r.I("id")) }); e != nil {
			err = e
		}
	}
	for _, q := range []string{"DELETE FROM calls WHERE status<>'open' AND created_at<?", "DELETE FROM orders WHERE status<>'open' AND created_at<?"} {
		if _, e := s.a.DB.Run(q, s.now()-60*86400); e != nil {
			err = e
		}
	}
	if err != nil {
		slog.Error("cleaning", "err", err)
	}
	s.mu.Lock()
	for id, v := range s.views {
		if time.Since(v.used) > 10*time.Minute {
			delete(s.views, id)
		}
	}
	s.mu.Unlock()
}

// wipe deletes the output of an agent and everything that was taken from it.
func wipe(db store, lane int64) error {
	for _, q := range []string{"DELETE FROM chunks WHERE lane_id=?", "DELETE FROM sizes WHERE lane_id=?", "DELETE FROM said WHERE rowid=?", "UPDATE lanes SET stored=0,cut=1,tail='',patch='' WHERE id=?"} {
		if _, err := db.Changed(q, lane); err != nil {
			return err
		}
	}
	return nil
}
