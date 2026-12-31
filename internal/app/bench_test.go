package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/cli"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/machine"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/platform"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/web"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "hold" || os.Args[1] == "example") { // this file is the keeper and the practice agents too
		os.Exit(cli.Main(os.Args[1:], []string{os.Args[0], "hold"}, os.Stdout))
	}
	machine.Beat, machine.Silence, machine.Aged, machine.TouchEvery = 40*time.Millisecond, 60*time.Millisecond, 200*time.Millisecond, 300*time.Millisecond
	os.Setenv("EXAMPLE_PACE", "10ms")
	os.Exit(m.Run())
}

// bench is a control room with real runners on real repositories. All of it lies in a temporary folder of the test.
type bench struct {
	t     *testing.T
	dir   string
	s     *service
	url   string
	h     atomic.Value // handler
	ahead atomic.Int64 // seconds the clock is wrong
	stop  func()
	ws    int64
	ids   map[string]int64
}

type handler struct{ http.Handler }

func newBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{t: t, dir: t.TempDir(), ids: map[string]int64{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { b.h.Load().(handler).ServeHTTP(w, r) }))
	b.url = srv.URL
	b.boot()
	t.Cleanup(func() { b.stop(); srv.CloseClientConnections(); srv.Close() })
	for _, n := range []string{"owner", "manager", "editor", "viewer", "stranger"} {
		id, err := b.s.a.CreateUser(n, n+"@x.test", "password-1", "user")
		b.ok(err)
		b.ids[n] = id
	}
	var err error
	b.ws, err = b.s.a.CreateWorkspace("One", b.ids["owner"])
	b.ok(err)
	for _, n := range []string{"manager", "editor", "viewer"} {
		b.ok(b.s.a.AddMember(b.ws, b.ids[n], n))
	}
	_, err = b.s.a.CreateWorkspace("Two", b.ids["stranger"])
	b.ok(err)
	_, err = b.s.a.DB.Run("UPDATE workspaces SET plan='large'")
	b.ok(err)
	return b
}

func (b *bench) ok(err error) {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
}

// boot starts the server, also a second time on the same data.
func (b *bench) boot() {
	b.ok(os.MkdirAll(filepath.Join(b.dir, "data"), 0o700))
	a, err := platform.New(platform.Config{DataDir: filepath.Join(b.dir, "data"), Secret: strings.Repeat("s", 32), BaseURL: b.url, AllowPrivateNet: true}, Brand, web.FS)
	b.ok(err)
	bg, cancel := context.WithCancel(context.Background())
	s := newService(bg, a)
	s.now = func() int64 { return time.Now().Unix() + b.ahead.Load() }
	b.ok(s.prepare())
	b.s = s
	b.h.Store(handler{a.Handler()})
	var wg sync.WaitGroup
	wg.Go(func() {
		for bg.Err() == nil {
			s.beat()
			s.dispatchAll()
			s.deliver()
			s.timers()
			time.Sleep(100 * time.Millisecond)
		}
	})
	b.stop = sync.OnceFunc(func() {
		b.h.Store(handler{http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) })})
		cancel()
		wg.Wait()
		_ = a.DB.Close()
	})
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@x.test", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@x.test")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (b *bench) repo(name string) string {
	d := filepath.Join(b.dir, name)
	b.ok(fill(d, map[string]string{"a.txt": "one  \ntwo\n", "b.txt": "three\n"}))
	git(b.t, d, "init", "-q", "-b", "main")
	git(b.t, d, "add", "-A")
	git(b.t, d, "commit", "-q", "-m", "first")
	return d
}

type rig struct {
	b    *bench
	id   int64
	dir  string
	conf map[string]any
	mu   sync.Mutex
	says []string
	end  func()
}

// machine adds a machine whose agents are small shell programs.
func (b *bench) machine(name string, repos, scripts map[string]string) *rig {
	b.t.Helper()
	g := &rig{b: b, dir: filepath.Join(b.dir, "m "+name)}
	b.ok(os.MkdirAll(g.dir, 0o700))
	key := wire.KeyPrefix + platform.Token(24)
	b.ok(b.s.tx(func(db store, _ func(func())) (err error) {
		g.id, err = b.s.newMachine(db, b.ws, b.ids["manager"], name, key)
		return err
	}))
	b.ok(os.WriteFile(filepath.Join(g.dir, "key"), []byte(key), 0o600))
	ps, as := map[string]any{}, map[string]any{"tidy": map[string]any{"run": []string{os.Args[0], "example", "tidy"}, "env": []string{"EXAMPLE_PACE"}}}
	for n, p := range repos {
		ps[n] = map[string]any{"path": p, "base": "main"}
	}
	for n, text := range scripts {
		f := filepath.Join(g.dir, n+".sh")
		b.ok(os.WriteFile(f, []byte(text), 0o700))
		as[n] = map[string]any{"run": []string{"/bin/sh", f}}
	}
	g.conf = map[string]any{"server": b.url, "key_file": "key", "folder": "work", "places": 3, "answers": true, "projects": ps, "agents": as}
	return g
}

func (g *rig) agent(name string) map[string]any {
	return g.conf["agents"].(map[string]any)[name].(map[string]any)
}

// run starts the runner. With false its agents go on when it ends.
func (g *rig) run(with bool) *rig {
	g.b.t.Helper()
	f := filepath.Join(g.dir, "gantry.json")
	g.b.ok(os.WriteFile(f, []byte(js(g.conf)), 0o600))
	c, err := machine.Load(f)
	g.b.ok(err)
	cx, cancel := context.WithCancel(context.Background())
	over := make(chan struct{})
	go func() {
		defer close(over)
		if err := machine.Run(cx, c, machine.Options{Keeper: []string{os.Args[0], "hold"}, With: with, Say: func(s string) { g.mu.Lock(); g.says = append(g.says, s); g.mu.Unlock() }}); err != nil {
			g.b.t.Error(err)
		}
	}()
	g.end = sync.OnceFunc(func() { cancel(); <-over })
	if with {
		g.b.t.Cleanup(g.end)
	}
	g.b.until("the machine is in contact", func() bool { return strings.Contains(g.said(), "connected as") })
	return g
}

func (g *rig) said() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return strings.Join(g.says, "\n")
}

func (b *bench) until(what string, f func() bool) {
	b.t.Helper()
	for end := time.Now().Add(25 * time.Second); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
		if f() {
			return
		}
	}
	rs, _ := b.s.a.DB.All("SELECT id,agent,status,state,why,note,verdict FROM lanes")
	os, _ := b.s.a.DB.All("SELECT id,lane_id,kind,status,note FROM orders")
	b.t.Fatalf("in vain: %s\n%v\n%v", what, rs, os)
}

func (b *bench) one(q string, args ...any) Row {
	b.t.Helper()
	r, err := b.s.a.DB.One(q, args...)
	b.ok(err)
	return r
}

func (b *bench) lane(id int64) Row { return b.one("SELECT * FROM lanes WHERE id=?", id) }

func (b *bench) task(t newTask) int64 {
	b.t.Helper()
	if t.title == "" {
		t.title = "A task"
	}
	t.user = b.ids["editor"]
	var id int64
	b.ok(b.s.tx(func(db store, later func(func())) (err error) { id, err = b.s.add(db, later, b.ws, t); return err }))
	return id
}

// work puts a task on the board and waits until an agent has it.
func (b *bench) work(t newTask) int64 {
	b.t.Helper()
	id := b.task(t)
	b.until("an agent takes the task", func() bool {
		return b.one("SELECT COUNT(*) AS n FROM lanes WHERE task_id=? AND status<>'starting'", id).I("n") > 0
	})
	return b.one("SELECT MAX(id) AS id FROM lanes WHERE task_id=?", id).I("id")
}

func (b *bench) state(id int64, want string) {
	b.t.Helper()
	b.until(fmt.Sprintf("agent %d is %s", id, want), func() bool { return b.lane(id).S("state") == want })
}

func (b *bench) text(id int64) string {
	b.t.Helper()
	v, err := b.s.view(b.lane(id))
	b.ok(err)
	return v.text()
}

type user struct {
	b *bench
	c *http.Client
}

func (b *bench) user(name string) *user {
	b.t.Helper()
	j, _ := cookiejar.New(nil)
	u := &user{b, &http.Client{Jar: j, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if code, _ := u.post("/login", "email", name+"@x.test", "password", "password-1"); code != 303 {
		b.t.Fatalf("%s cannot sign in: %d", name, code)
	}
	return u
}

func (u *user) do(method, path string, v url.Values) (int, string) {
	u.b.t.Helper()
	var body io.Reader
	if v != nil {
		body = strings.NewReader(v.Encode())
	}
	cx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r, _ := http.NewRequestWithContext(cx, method, u.b.url+path, body)
	r.Header.Set("Origin", u.b.url)
	if v != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	p, err := u.c.Do(r)
	u.b.ok(err)
	defer p.Body.Close()
	t, _ := io.ReadAll(p.Body)
	return p.StatusCode, string(t)
}

func (u *user) get(path string) (int, string) { u.b.t.Helper(); return u.do("GET", path, nil) }

func (u *user) post(path string, kv ...string) (int, string) {
	u.b.t.Helper()
	v := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		v.Add(kv[i], kv[i+1])
	}
	return u.do("POST", path, v)
}

func (b *bench) key(role string) string {
	k := "sk_" + platform.Token(24)
	_, err := b.s.a.DB.Insert("api_keys", Row{"workspace_id": b.ws, "name": "k", "prefix": k[:10], "hash": platform.Hash(k), "role": role, "created_by": b.ids["owner"], "created_at": platform.Now()})
	b.ok(err)
	return k
}

func (b *bench) call(method, path, key, body string) (int, map[string]any) {
	b.t.Helper()
	r, _ := http.NewRequest(method, b.url+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("Content-Type", "application/json")
	p, err := http.DefaultClient.Do(r)
	b.ok(err)
	defer p.Body.Close()
	var v map[string]any
	_ = json.NewDecoder(p.Body).Decode(&v)
	return p.StatusCode, v
}
