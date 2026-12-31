package machine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/hold"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "hold" {
		_ = hold.Keep(os.Args[2])
		os.Exit(0)
	}
	Beat, Silence, Aged, TouchEvery = 30*time.Millisecond, 50*time.Millisecond, 100*time.Millisecond, 200*time.Millisecond
	os.Exit(m.Run())
}

func write(t *testing.T, name, text string) string {
	t.Helper()
	if err := os.WriteFile(name, []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestTheFileIsStrict(t *testing.T) {
	good := `{"server":"https://g.test","key_file":"k","places":2,"projects":{"shop":{"path":"~/x"}},"agents":{"a":{"run":["agent","--text={task}"]}}}`
	d := t.TempDir()
	c, err := Load(write(t, filepath.Join(d, "good.json"), good))
	if err != nil || c.Projects["shop"].Base != "main" || c.answers(c.Agents["a"]) || !filepath.IsAbs(c.KeyFile) {
		t.Fatal(err, c)
	}
	for _, x := range [][2]string{
		{`https://g.test`, `http://g.test`}, {`https://g.test`, `ftp://g.test`}, {`https://g.test`, `https://u:p@g.test`},
		{`"places":2`, `"places":0`}, {`"places":2`, `"places":2,"palces":3`}, {`"shop":`, `"../shop":`}, {`"path":"~/x"`, `"path":"~/x","base":"--exec=x"`},
		{`"agent","--text={task}"`, `"sh","-c","agent {task}"`}, {`"agent","--text={task}"`, `"python3","-c","{title}"`}, {`"agent","--text={task}"`, `"{task}"`},
		{`"agent","--text={task}"`, `"agent","{secret}"`}, {`"agent","--text={task}"`, `"agent","say {task}"`}, {`"agent","--text={task}"`, ``},
		{`"run":[`, `"env":["A=b"],"run":[`}, {`"run":[`, `"projects":["other"],"run":[`},
	} {
		bad := strings.Replace(good, x[0], x[1], 1)
		if bad == good {
			t.Fatal("the case changes nothing:", x)
		}
		if _, err := Load(write(t, filepath.Join(d, "bad.json"), bad)); err == nil {
			t.Error("accepted:", bad)
		}
	}
}

func TestTheWordsOfATaskStayOneArgument(t *testing.T) {
	a := Agent{Run: []string{"agent", "--text={task}", "{title}", "{file}", "x"}}
	got := a.command("--version {task}", "a b; `c` {file} {title}", "/f g")
	if len(got) != 5 || got[3] != "/f g" || got[4] != "x" || !strings.HasSuffix(got[1], "a b; `c` {file} {title}") {
		t.Errorf("%q", got)
	}
	if strings.HasPrefix(got[2], "-") {
		t.Errorf("a title became an option: %q", got[2])
	}
}

func TestOnlyNamedVariablesReachTheAgent(t *testing.T) {
	t.Setenv("OTHER_SECRET", "nothing-for-agents")
	t.Setenv("MY_AGENT_KEY", "value-of-the-key")
	env, hide := Agent{Env: []string{"MY_AGENT_KEY"}, Set: map[string]string{"MODE": "x"}}.env()
	if s := strings.Join(env, "\n"); strings.Contains(s, "OTHER_SECRET") || !strings.Contains(s, "MY_AGENT_KEY=value-of-the-key") || !strings.Contains(s, "MODE=x") {
		t.Error(s)
	}
	if !slices.Contains(hide, "value-of-the-key") {
		t.Error("the value is not hidden in the output")
	}
}

// room is a control room of a few lines.
type room struct {
	mu   sync.Mutex
	give []wire.Order
	done []wire.Done
	have map[int64]int64
	end  map[int64]*wire.End
}

func (r *room) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch filepath.Base(q.URL.Path) {
	case "hello":
		_ = json.NewEncoder(w).Encode(wire.Welcome{Machine: "m"})
	case "wait":
		os := r.give
		r.give = nil
		r.mu.Unlock()
		if len(os) == 0 {
			time.Sleep(30 * time.Millisecond)
		}
		r.mu.Lock()
		_ = json.NewEncoder(w).Encode(os)
	case "send":
		var n wire.News
		_ = json.NewDecoder(q.Body).Decode(&n)
		g := wire.Got{Have: map[int64]int64{}}
		for _, l := range n.Lanes {
			if len(l.Out) > 0 {
				r.have[l.ID] = l.Off + int64(len(l.Out))
			}
			g.Have[l.ID] = r.have[l.ID]
			if l.End != nil {
				r.end[l.ID] = l.End
				g.Ended = append(g.Ended, l.ID)
			}
		}
		for _, d := range n.Done {
			r.done = append(r.done, d)
			g.Done = append(g.Done, d.ID)
		}
		_ = json.NewEncoder(w).Encode(g)
	}
}

func (r *room) answer(t *testing.T, n int) wire.Done {
	t.Helper()
	for range 400 {
		r.mu.Lock()
		if len(r.done) >= n {
			d := r.done[n-1]
			r.mu.Unlock()
			return d
		}
		r.mu.Unlock()
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("no answer")
	return wire.Done{}
}

func (r *room) order(o ...wire.Order) { r.mu.Lock(); r.give = append(r.give, o...); r.mu.Unlock() }

func setup(t *testing.T, script string) (*room, func(), string) {
	d := t.TempDir()
	repo := filepath.Join(d, "repo")
	for _, a := range [][]string{{"init", "-q", "-b", "main", repo}, {"-C", repo, "-c", "user.name=T", "-c", "user.email=t@x.test", "commit", "-q", "--allow-empty", "-m", "first"}} {
		if b, err := exec.Command("git", a...).CombinedOutput(); err != nil {
			t.Fatalf("%s", b)
		}
	}
	r := &room{have: map[int64]int64{}, end: map[int64]*wire.End{}}
	srv := httptest.NewServer(r)
	write(t, filepath.Join(d, "k"), wire.KeyPrefix+strings.Repeat("a", 48))
	if err := os.Chmod(filepath.Join(d, "k"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"server": srv.URL, "key_file": "k", "folder": "work", "places": 2, "projects": map[string]any{"p": map[string]string{"path": repo}}, "agents": map[string]any{"a": map[string]any{"run": []string{"/bin/sh", write(t, filepath.Join(d, "a.sh"), script)}}}})
	c, err := Load(write(t, filepath.Join(d, "gantry.json"), string(b)))
	if err != nil {
		t.Fatal(err)
	}
	cx, cancel := context.WithCancel(context.Background())
	over := make(chan struct{})
	go func() {
		defer close(over)
		if err := Run(cx, c, Options{Keeper: []string{os.Args[0], "hold"}, With: true, Say: func(string) {}}); err != nil {
			t.Error(err)
		}
	}()
	stop := sync.OnceFunc(func() { cancel(); <-over })
	t.Cleanup(func() { stop(); srv.CloseClientConnections(); srv.Close() })
	return r, stop, d
}

func start(id, lane int64) wire.Order {
	return wire.Order{ID: id, Kind: wire.Start, Lane: lane, Agent: "a", In: "p", Title: "t", Cols: 80, Rows: 24}
}

func TestAnOrderIsCarriedOutOnce(t *testing.T) {
	r, _, d := setup(t, `echo x >>"$(dirname "$0")/count"; sleep 60`)
	o := start(1, 7)
	r.order(o, o, o)
	if a := r.answer(t, 1); !a.OK {
		t.Fatal(a)
	}
	r.order(o)
	again := o
	again.ID = 2 // the same agent under a new number
	r.order(again)
	r.answer(t, 3)
	time.Sleep(200 * time.Millisecond)
	if b, _ := os.ReadFile(filepath.Join(d, "count")); string(b) != "x\n" {
		t.Errorf("%q", b)
	}
}

func TestAStopRightAfterTheStart(t *testing.T) {
	r, _, _ := setup(t, `sleep 60`)
	r.order(start(1, 7), wire.Order{ID: 2, Kind: wire.Stop, Lane: 7})
	for range 400 {
		r.mu.Lock()
		e := r.end[7]
		r.mu.Unlock()
		if e != nil {
			if e.How != "stopped" {
				t.Error(e)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("the agent goes on although it was stopped")
}

func TestAFullDisk(t *testing.T) {
	old := leastSpace
	leastSpace = 1 << 62
	r, stop, d := setup(t, `echo never >"$(dirname "$0")/count"`)
	t.Cleanup(func() { stop(); leastSpace = old })
	r.order(start(1, 7))
	if a := r.answer(t, 1); a.OK || !a.Later || !strings.Contains(a.Note, "free on the disk") {
		t.Error(a)
	}
	if _, err := os.Stat(filepath.Join(d, "count")); err == nil {
		t.Error("it was started")
	}
	if es, _ := os.ReadDir(filepath.Join(d, "work", "lanes")); len(es) != 0 {
		t.Error("something was left behind")
	}
}

func TestPlacesAreTheMachinesOwn(t *testing.T) {
	r, _, _ := setup(t, `sleep 60`)
	r.order(start(1, 1), start(2, 2), start(3, 3), wire.Order{ID: 4, Kind: "run", Lane: 1}, wire.Order{ID: 5, Kind: wire.Merge, Lane: 99})
	r.answer(t, 5)
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.done {
		if want := d.ID < 3; d.OK != want {
			t.Error(d)
		}
		if d.ID == 3 && !d.Later {
			t.Error("a third agent should come later:", d)
		}
	}
}

// The practice machines promise that their agents end with them, also one that is just being started.
func TestTheEndReachesAnAgentThatIsBeingStarted(t *testing.T) {
	for i := range 12 {
		r, stop, d := setup(t, `echo $$ >"$(dirname "$0")/pid"; sleep 60`)
		r.order(start(1, 7))
		for range 400 { // the order has arrived
			r.mu.Lock()
			n := len(r.give)
			r.mu.Unlock()
			if n == 0 {
				break
			}
			time.Sleep(time.Millisecond)
		}
		time.Sleep(time.Duration(i*6) * time.Millisecond)
		stop()
		dir := filepath.Join(d, "work", "lanes", "7")
		time.Sleep(300 * time.Millisecond)
		if hold.Alive(dir) {
			_ = hold.Tell(dir, hold.Message{Stop: true})
			t.Fatalf("after %d ms the agent goes on without its runner", i*6)
		}
	}
}
