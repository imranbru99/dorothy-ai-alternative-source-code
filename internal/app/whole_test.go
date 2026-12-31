package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
)

func TestFromTheBoardToTheMerge(t *testing.T) {
	b := newBench(t)
	repo := b.repo("the repo #1 äö")
	m := b.machine("one", map[string]string{"shop": repo}, map[string]string{"after": "cat a.txt; echo over"}).run(true)
	// a title that would leave a file behind if any shell ever read it
	id := b.work(newTask{title: "Tidy --all; touch planted \"$HOME\" `touch planted`", project: "shop", agent: "tidy"})
	task := b.lane(id).I("task_id")
	next := b.task(newTask{title: "After it", project: "shop", agent: "after", needs: []int64{task}, easy: true})
	b.state(id, "waits")
	if w := b.lane(id).S("why"); !strings.Contains(w, "[y/n]") {
		t.Error("the page does not say why:", w)
	}
	at := fmt.Sprintf("/app/lanes/%d", id)
	if f, err := b.s.film(b.lane(id)); err != nil || len(f) < 2 || f[0].T != 0 || f[len(f)-1].T > 120_000 {
		t.Error("the clock of the replay does not begin with the agent:", f, err)
	}
	viewer, editor, stranger := b.user("viewer"), b.user("editor"), b.user("stranger")
	for _, p := range []string{"type", "stop", "size", "look", "merge", "remove", "close", "draft"} {
		if c, _ := viewer.post(at+"/"+p, "text", "y"); c != 403 {
			t.Errorf("a viewer may %s: %d", p, c)
		}
		if c, _ := stranger.post(at+"/"+p, "text", "y"); c != 404 {
			t.Errorf("a stranger gets %d for %s", c, p)
		}
	}
	for _, p := range []string{"", "/screen", "/live", "/film", "/text", "/patch", "/hand-on"} {
		if c, _ := stranger.get(at + p); c != 404 {
			t.Errorf("a stranger reads %s: %d", p, c)
		}
	}
	if c, _ := editor.post(at+"/wipe", "x", "1"); c != 403 {
		t.Error("an editor may delete output:", c)
	}
	if n := b.s.a.DB.Int("SELECT COUNT(*) FROM orders WHERE kind='type'"); n != 0 {
		t.Fatal("something was typed by people without the right")
	}
	editor.post(at+"/type", "text", "y")
	b.state(id, "ended")
	b.until("the change arrives", func() bool { return b.lane(id).S("head") != "" })
	if tk := b.one("SELECT status FROM tasks WHERE id=?", task); tk.S("status") != "review" {
		t.Error("the task is", tk)
	}
	if n := b.s.a.DB.Int("SELECT COUNT(*) FROM lanes WHERE task_id=?", next); n != 0 {
		t.Error("the next task did not wait")
	}
	if _, page := editor.get(at); !strings.Contains(page, "Merge into main") || !strings.Contains(page, `class="tx">+one</td>`) {
		t.Error("the page does not show the change")
	}
	editor.post(at+"/merge", "head", strings.Repeat("0", 40))
	time.Sleep(200 * time.Millisecond)
	if b.lane(id).S("verdict") != "" {
		t.Error("merged without having seen it")
	}
	editor.post(at+"/merge", "head", b.lane(id).S("head"))
	b.until("it is merged", func() bool { return b.lane(id).S("verdict") == "merged" })
	if s, _ := os.ReadFile(filepath.Join(repo, "a.txt")); string(s) != "one\ntwo\n" {
		t.Errorf("the project has %q", s)
	}
	if s := git(t, repo, "status", "--porcelain"); s != "" {
		t.Error("the repository is not clean:", s)
	}
	// the next one starts from the merged state, and counts as done by itself
	b.until("the next task is done", func() bool { return b.one("SELECT status FROM tasks WHERE id=?", next).S("status") == "done" })
	last := b.one("SELECT MAX(id) AS id FROM lanes").I("id")
	b.until("its output", func() bool { return strings.Contains(b.text(last), "one\ntwo\nover") })
	editor.post(at+"/remove", "x", "1")
	b.until("the folder is gone", func() bool { return b.lane(id).B("put_away") })
	if _, err := os.Stat(filepath.Join(m.dir, "work", "lanes", strconv.FormatInt(id, 10))); !os.IsNotExist(err) {
		t.Error("the folder is still there", err)
	}
	if k := b.lane(id).S("kept"); k == "" || git(t, repo, "rev-parse", k) == "" {
		t.Error("nothing was kept")
	}
	_ = filepath.WalkDir(b.dir, func(p string, d os.DirEntry, _ error) error {
		if d != nil && d.Name() == "planted" {
			t.Error("a shell has read the title:", p)
		}
		return nil
	})
}

func TestOnlyWhatTheMachineAllows(t *testing.T) {
	b := newBench(t)
	mark := filepath.Join(b.dir, "marks")
	m := b.machine("one", map[string]string{"shop": b.repo("shop"), "other": b.repo("other")}, map[string]string{"quiet": "echo $# >>'" + mark + "'; read x; echo got $x"})
	m.agent("quiet")["answers"] = false
	m.agent("tidy")["projects"] = []string{"other"}
	m.run(true)
	id := b.work(newTask{project: "shop", agent: "quiet"})
	b.user("editor").post(fmt.Sprintf("/app/lanes/%d/type", id), "text", "hello")
	if n := b.s.a.DB.Int("SELECT COUNT(*) FROM orders WHERE kind='type'"); n != 0 {
		t.Error("the control room asks for something the machine does not allow")
	}
	force := func(l Row, o wire.Order) int64 {
		var n int64
		b.ok(b.s.tx(func(db store, later func(func())) error {
			if err := b.s.order(db, later, l, 0, o); err != nil {
				return err
			}
			n = db.Int("SELECT MAX(id) FROM orders")
			return nil
		}))
		b.until("an answer to the order", func() bool { return b.one("SELECT status FROM orders WHERE id=?", n).S("status") != "open" })
		return n
	}
	// a control room that was taken over: the runner itself has to refuse
	o := force(b.lane(id), wire.Order{Kind: wire.Type, Text: "hello", Keys: []string{"enter"}})
	b.until("the refusal", func() bool {
		return strings.Contains(b.one("SELECT note FROM orders WHERE id=?", o).S("note"), "does not allow")
	})
	if strings.Contains(b.text(id), "got") {
		t.Error("typed against the file of the machine")
	}
	for i, x := range []wire.Order{{Agent: "/bin/true", In: "shop"}, {Agent: "true", In: "shop"}, {Agent: "quiet", In: "../shop"}, {Agent: "tidy", In: "shop"}, {Agent: "quiet", In: "shop", From: "--upload-pack=true"}} {
		n, err := b.s.a.DB.Insert("lanes", Row{"workspace_id": b.ws, "machine_id": m.id, "agent": x.Agent, "project": x.In, "title": "t", "created_at": b.s.now()})
		b.ok(err)
		x.Kind = wire.Start
		force(b.lane(n), x)
		if l := b.lane(n); l.S("state") != "failed" || l.I("have") != 0 {
			t.Errorf("case %d: %v", i, l)
		}
	}
	if s, _ := os.ReadFile(mark); string(s) != "0\n" {
		t.Errorf("started more than once, or with words of its own: %q", s)
	}
}

func TestNothingIsLostOrStartedTwice(t *testing.T) {
	b := newBench(t)
	mark, gate := filepath.Join(b.dir, "marks"), filepath.Join(b.dir, "gate")
	script := "echo x >>'" + mark + "'; i=0; while [ $i -lt 400 ]; do echo line $i; i=$((i+1)); [ $((i%40)) = 0 ] && sleep 0.1; done; while [ ! -e '" + gate + "' ]; do sleep 0.05; done; echo last"
	m := b.machine("one", map[string]string{"shop": b.repo("shop")}, map[string]string{"long": script}).run(false)
	id := b.work(newTask{project: "shop", agent: "long"})
	b.until("the first lines", func() bool { return strings.Contains(b.text(id), "line 30") })
	m.end() // the runner falls over while the agent writes
	time.Sleep(300 * time.Millisecond)
	b.stop() // and the server too
	b.boot()
	m.says = nil
	m.run(true)
	b.until("the lines of the middle", func() bool { return strings.Contains(b.text(id), "line 399") })
	b.stop()
	b.ok(os.WriteFile(gate, nil, 0o600)) // it ends while nobody listens
	time.Sleep(500 * time.Millisecond)
	b.boot()
	b.state(id, "ended")
	want := []string{}
	for i := range 400 {
		want = append(want, fmt.Sprintf("line %d", i))
	}
	if got := strings.TrimSpace(b.text(id)); got != strings.Join(want, "\n")+"\nlast" {
		t.Errorf("the output has holes or doubles: %d bytes\n%.300s", len(got), got)
	}
	if s, _ := os.ReadFile(mark); string(s) != "x\n" {
		t.Errorf("started %d times", len(s)/2)
	}
	if n := b.s.a.DB.Int("SELECT COUNT(*) FROM lanes"); n != 1 {
		t.Error("lanes:", n)
	}
}

func TestMessagesTwiceMixedAndForged(t *testing.T) {
	b := newBench(t)
	keys := map[string]string{}
	mk := func(name string, ws int64) int64 {
		var id int64
		keys[name] = wire.KeyPrefix + name
		b.ok(b.s.tx(func(db store, _ func(func())) (err error) {
			id, err = b.s.newMachine(db, ws, 1, name, keys[name])
			return err
		}))
		return id
	}
	one, two := mk("one", b.ws), mk("two", b.one("SELECT id FROM workspaces WHERE name='Two'").I("id"))
	boot, other := strings.Repeat("a", 32), strings.Repeat("b", 32)
	hello := func(key, boot string, lanes ...int64) int {
		c, _ := b.call("POST", "/api/v1/machine/hello", key, js(wire.Hello{Boot: boot, Places: 2, Projects: []wire.Project{{Name: "shop", Base: "main"}}, Agents: []wire.Agent{{Name: "a"}}, Lanes: lanes}))
		return c
	}
	id, err := b.s.a.DB.Insert("lanes", Row{"workspace_id": b.ws, "machine_id": one, "agent": "a", "project": "shop", "title": "t", "status": "running", "state": "works", "created_at": b.s.now(), "started_at": b.s.now()})
	b.ok(err)
	if hello(keys["one"], boot, id) != 200 || hello(keys["two"], other) != 200 {
		t.Fatal("no contact")
	}
	send := func(key, boot string, l ...wire.Lane) (int, map[string]any) {
		return b.call("POST", "/api/v1/machine/send", key, js(wire.News{Boot: boot, Lanes: l}))
	}
	a, z := wire.Lane{ID: id, Off: 0, Out: []byte("first\r\n")}, wire.Lane{ID: id, Off: 7, Out: []byte("second\r\n")}
	send(keys["one"], boot, z) // too early
	send(keys["one"], boot, a)
	send(keys["one"], boot, a)
	send(keys["one"], boot, z)
	send(keys["one"], boot, a, z)
	send(keys["one"], boot, wire.Lane{ID: id, Off: 3, Skip: -9, Out: []byte("x")}, wire.Lane{ID: id, Off: 1 << 40, Out: []byte("x")})
	if got := b.text(id); strings.TrimSpace(got) != "first\nsecond" {
		t.Errorf("%q", got)
	}
	if c, v := send(keys["two"], other, wire.Lane{ID: id, Off: 15, Out: []byte("evil"), End: &wire.End{How: "ended"}}); c != 200 || !strings.Contains(js(v), strconv.FormatInt(id, 10)) {
		t.Error("another team's machine:", c, v)
	}
	if c, _ := send(keys["one"], other, wire.Lane{ID: id, Off: 15, Out: []byte("evil")}); c != 409 {
		t.Error("a second runner with the same key:", c)
	}
	if c := hello(keys["one"], other); c != 409 {
		t.Error("a second runner says hello:", c)
	}
	for _, k := range []string{"", "gy_x", b.key("owner"), keys["one"][:4]} {
		if c, _ := send(k, boot, z); c != 401 {
			t.Errorf("key %.4q: %d", k, c)
		}
		if c := hello(k, boot); c != 401 {
			t.Errorf("key %.4q: %d", k, c)
		}
	}
	if c, _ := b.call("GET", "/api/v1/agents", keys["one"], ""); c != 401 {
		t.Error("the key of a machine opens the API:", c)
	}
	for _, body := range []string{"", "[]", "{", `{"boot":"x"}`, `{"boot":"` + boot + `","places":99}`, `{"boot":"` + boot + `","places":1,"projects":[{"name":"../x","base":"main"}]}`, `{"boot":"` + boot + `","places":1,"projects":[{"name":"x","base":"--force"}]}`} {
		if c, _ := b.call("POST", "/api/v1/machine/hello", keys["one"], body); c != 400 {
			t.Errorf("%q: %d", body, c)
		}
	}
	if l := b.lane(id); l.S("status") != "running" || strings.Contains(b.text(id), "evil") {
		t.Error("somebody else changed it")
	}
	// an order is closed once; a late second answer changes nothing
	b.ok(b.s.tx(func(db store, later func(func())) error {
		return b.s.order(db, later, b.lane(id), 1, wire.Order{Kind: wire.Merge})
	}))
	o := b.one("SELECT MAX(id) AS id FROM orders").I("id")
	done := func(key, boot string, d wire.Done) {
		b.call("POST", "/api/v1/machine/send", keys[key], js(wire.News{Boot: boot, Done: []wire.Done{d}}))
	}
	done("two", other, wire.Done{ID: o, OK: true, Head: strings.Repeat("a", 40)})
	if b.lane(id).S("verdict") != "" {
		t.Error("another team's machine closes orders")
	}
	done("one", boot, wire.Done{ID: o, Note: "conflict"})
	done("one", boot, wire.Done{ID: o, OK: true, Head: strings.Repeat("a", 40)})
	if b.lane(id).S("verdict") != "" {
		t.Error("a refused merge became one")
	}
	// removed: the key is dead at once
	manager := b.user("manager")
	manager.post(fmt.Sprintf("/app/machines/%d/remove", one), "x", "1")
	if c, _ := send(keys["one"], boot, z); c != 401 {
		t.Error("a removed machine still talks:", c)
	}
	if l := b.lane(id); l.S("state") != "lost" {
		t.Error(l.S("state"))
	}
	if c, _ := manager.post(fmt.Sprintf("/app/machines/%d/remove", two), "x", "1"); c != 404 {
		t.Error("another team's machine:", c)
	}
}

func TestWhatAProgramWritesStaysText(t *testing.T) {
	b := newBench(t)
	script := `printf '\033]0;TITLE-X\007\033]52;c;ZXZpbA==\007\033]8;;http://evil.test\033\\link\033]8;;\033\\ <img src=x onerror=alert(1)></script>\r\n'
printf '\033P+q\033\\\033[6n\033[c\033]10;?\007'
printf 'WIDE \346\274\242\345\255\227 \327\251\327\234\327\225\327\235 \342\200\256gnp.exe\r\n'
printf 'key gh''p_0123456789abcdefghijklmnopqrstuvwxyz end\n'
printf '=1+1\n'; exit 3`
	b.machine("one", map[string]string{"shop": b.repo("shop")}, map[string]string{"loud": script}).run(true)
	id := b.work(newTask{title: "=HYPERLINK(1) <b>x</b>", project: "shop", agent: "loud"})
	b.state(id, "failed")
	u := b.user("viewer")
	at := fmt.Sprintf("/app/lanes/%d", id)
	for _, p := range []string{at, at + "/screen", at + "/film", at + "/text", "/app/wall", "/app/lanes?q=link"} {
		c, page := u.get(p)
		if c != 200 {
			t.Fatal(p, c)
		}
		for _, bad := range []string{"TITLE-X", "ZXZpbA", "evil.test", "0123456789abcdef", "\x1b", "\u202e"} {
			if strings.Contains(page, bad) {
				t.Errorf("%s has %q", p, bad)
			}
		}
		if p != at+"/text" && (strings.Contains(page, "<img src=x") || strings.Contains(page, "<b>x</b>")) {
			t.Errorf("%s has markup from outside", p)
		}
		if strings.HasPrefix(p, at) && !strings.Contains(page, "漢") {
			t.Errorf("%s has lost letters", p)
		}
	}
	if s := b.text(id); !strings.Contains(s, "key [hidden] end") {
		t.Errorf("%q", s)
	}
	if _, csv := u.get("/app/lanes/export.csv"); !strings.Contains(csv, "'=HYPERLINK") {
		t.Error("a cell of the export is a formula:", csv)
	}
}

func TestLimitsStopsAndClashes(t *testing.T) {
	b := newBench(t)
	loop := "trap '' INT TERM HUP; while :; do sleep 1; done"
	b.machine("one", map[string]string{"shop": b.repo("shop")}, map[string]string{
		"dear": "echo 'cost: $0.20'; echo 'cost: $0.90'; sleep 60", "mule": loop, "edit": "echo z >>a.txt; echo ready; sleep 60",
	}).run(true)
	dear := b.work(newTask{project: "shop", agent: "dear", cap: 500000})
	b.state(dear, "stopped")
	if l := b.lane(dear); l.I("cost") != 900000 {
		t.Error("cost:", l.I("cost"))
	}
	mule := b.work(newTask{project: "shop", agent: "mule"})
	e1, e2 := b.work(newTask{title: "first", project: "shop", agent: "edit"}), b.work(newTask{title: "second", project: "shop", agent: "edit"})
	b.until("the warning", func() bool { return b.s.a.DB.Int("SELECT COUNT(*) FROM clashes WHERE a=? AND b=?", e1, e2) == 1 })
	wait := b.task(newTask{project: "shop", agent: "edit"})
	if r := b.s.reason(b.one("SELECT * FROM tasks WHERE id=?", wait), false); r != "Waits for a free place on one." {
		t.Error(r)
	}
	u := b.user("editor")
	if _, p := u.get("/app"); !strings.Contains(p, "also changes") {
		t.Error("the wall does not warn")
	}
	u.post("/app/stop-all", "x", "1")
	for _, id := range []int64{mule, e1, e2} {
		b.state(id, "stopped")
	}
	time.Sleep(400 * time.Millisecond)
	if n := b.s.a.DB.Int("SELECT COUNT(*) FROM lanes WHERE task_id=?", wait); n != 0 {
		t.Error("a new one started after stopping all")
	}
	u.post("/app/hold", "hold", "0")
	b.until("it goes on", func() bool { return b.s.a.DB.Int("SELECT COUNT(*) FROM lanes WHERE task_id=?", wait) == 1 })
}

func TestTwoMachinesOnOneRepository(t *testing.T) {
	b := newBench(t)
	repo := b.repo("shared")
	s := map[string]string{"add": "echo $GANTRY_LANE >new-$GANTRY_LANE.txt; echo same $GANTRY_LANE >same.txt"}
	one, two := b.machine("one", map[string]string{"shop": repo}, s).run(true), b.machine("two", map[string]string{"shop": repo}, s).run(true)
	u := b.user("editor")
	ids := []int64{b.work(newTask{project: "shop", agent: "add", machine: one.id}), b.work(newTask{project: "shop", agent: "add", machine: two.id})}
	for _, id := range ids {
		b.until("the change", func() bool { return b.lane(id).S("head") != "" && b.lane(id).S("status") == "ended" })
	}
	u.post(fmt.Sprintf("/app/lanes/%d/merge", ids[0]), "head", b.lane(ids[0]).S("head"))
	b.until("the first is in", func() bool { return b.lane(ids[0]).S("verdict") == "merged" })
	before := git(t, repo, "rev-parse", "main")
	u.post(fmt.Sprintf("/app/lanes/%d/merge", ids[1]), "head", b.lane(ids[1]).S("head"))
	b.until("the conflict is told", func() bool {
		o := b.one("SELECT * FROM orders WHERE lane_id=? AND kind='merge'", ids[1])
		return o.S("status") == "failed" && strings.Contains(o.S("note"), "same.txt")
	})
	if git(t, repo, "rev-parse", "main") != before || git(t, repo, "status", "--porcelain") != "" {
		t.Error("a conflict changed the project")
	}
	// the next agent begins with the files of the second one, on its machine
	c, page := u.get(fmt.Sprintf("/app/lanes/%d/hand-on", ids[1]))
	if c != 200 || !strings.Contains(page, fmt.Sprintf("new-%d.txt", ids[1])) {
		t.Error("no summary:", c)
	}
	u.post("/app/tasks", "from", strconv.FormatInt(ids[1], 10), "title", "Go on", "project", "shop", "agent", "add", "machine", strconv.FormatInt(one.id, 10))
	b.until("the next one", func() bool { return b.s.a.DB.Int("SELECT COUNT(*) FROM lanes WHERE status='ended' AND head<>''") == 3 })
	l := b.one("SELECT * FROM lanes ORDER BY id DESC LIMIT 1")
	if l.I("machine_id") != two.id || !strings.Contains(l.S("files"), fmt.Sprintf("new-%d.txt", ids[1])) {
		t.Error("it did not begin with the files:", l.S("files"))
	}
	if n := b.s.a.DB.Int("SELECT COUNT(*) FROM clashes WHERE b=? AND a=?", l.I("id"), ids[1]); n != 0 {
		t.Error("a warning about work that was handed on")
	}
}

func TestAlarmsAreSignedAndSentOnce(t *testing.T) {
	b := newBench(t)
	var got atomic.Value
	var n, fail atomic.Int64
	fail.Store(1)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Add(-1) >= 0 {
			w.WriteHeader(500)
			return
		}
		n.Add(1)
		got.Store(r.Header.Get("Gantry-Signature"))
	}))
	defer hook.Close()
	b.machine("one", map[string]string{"shop": b.repo("shop")}, nil).run(true)
	if c, p := b.user("manager").post("/app/alarms", "name", "Hook", "event", "waits", "way", "webhook", "target", hook.URL, "secret", "a-long-secret-for-it", "active", "1"); c != 303 {
		t.Fatal(c, p)
	}
	id := b.work(newTask{project: "shop", agent: "tidy"})
	b.state(id, "waits")
	b.until("one failed try", func() bool { return b.s.a.DB.Int("SELECT COUNT(*) FROM calls WHERE tries=1 AND way='webhook'") == 1 })
	b.ahead.Add(3600)
	b.until("the message", func() bool { return n.Load() == 1 })
	b.ahead.Add(3600)
	time.Sleep(400 * time.Millisecond)
	if n.Load() != 1 || !strings.HasPrefix(got.Load().(string), "t=") {
		t.Error(n.Load(), got.Load())
	}
}
