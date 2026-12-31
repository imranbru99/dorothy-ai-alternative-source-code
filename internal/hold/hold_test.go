//go:build linux

package hold

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test program is its own keeper.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "keep-for-test" {
		Patience = 300 * time.Millisecond
		if Keep(os.Args[2]) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func start(t *testing.T, script string, more ...func(*Spec)) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "a lane with spaces")
	s := Spec{Args: []string{"/bin/sh", "-c", script}, Dir: t.TempDir(), Env: []string{"PATH=" + os.Getenv("PATH"), "TERM=xterm-256color", "HOME=/nonexistent"}, Cols: 80, Rows: 24, Most: 60}
	for _, f := range more {
		f(&s)
	}
	if err := Begin(dir, s, []string{os.Args[0], "keep-for-test"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = Tell(dir, Message{Stop: true})
		until(t, "the keeper to end", func() bool { return !Alive(dir) })
	})
	return dir
}

func until(t *testing.T, what string, f func() bool) {
	t.Helper()
	for range 1500 {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("waited in vain for " + what)
}

func output(dir string) string { b, _, _ := Read(dir, 0, 100<<20); return string(b) }

func end(t *testing.T, dir string) *State {
	t.Helper()
	until(t, "the end", func() bool { s, _ := Look(dir); return s != nil && s.Ended })
	s, _ := Look(dir)
	return s
}

func TestTypeSizeAndEnd(t *testing.T) {
	d := start(t, `stty size; tty >/dev/null && echo real; read a; echo "got $a"; stty size; exit 3`)
	until(t, "the first lines", func() bool { return strings.Contains(output(d), "24 80\r\nreal") })
	if !Alive(d) {
		t.Fatal("no keeper")
	}
	if err := Tell(d, Message{Cols: 100, Rows: 30}); err != nil {
		t.Fatal(err)
	}
	if err := Tell(d, Message{Type: []byte("héllo\r")}); err != nil {
		t.Fatal(err)
	}
	s := end(t, d)
	if o := output(d); s.Code != 3 || s.How != "ended" || !strings.Contains(o, "got héllo") || !strings.Contains(o, "30 100") {
		t.Fatalf("%+v %q", s, o)
	}
	until(t, "the keeper to go", func() bool { return !Alive(d) })
	if Tell(d, Message{Stop: true}) != ErrGone {
		t.Error("a message reached a keeper that is gone")
	}
	if Begin(d, Spec{Args: []string{"/bin/true"}}, []string{os.Args[0], "keep-for-test"}) == nil {
		t.Error("the same folder was started twice")
	}
	if Keep(d) == nil {
		t.Error("a second keeper started the program again")
	}
}

func TestQuestionsOfTheProgram(t *testing.T) {
	d := start(t, `stty raw -echo; printf 'ab\033[6n'; dd bs=1 count=6 2>/dev/null | od -c`)
	end(t, d)
	if o := output(d); !strings.Contains(o, "1   ;   3   R") {
		t.Fatalf("%q", o)
	}
}

func alivePid(p int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(p) + "/stat")
	return err == nil && !strings.Contains(string(b), ") Z ")
}

func pids(t *testing.T, dir string, n int) []int {
	t.Helper()
	out := []int{}
	until(t, "the numbers of the programs", func() bool {
		out = out[:0]
		for _, l := range strings.Split(output(dir), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "pid "); ok {
				p, _ := strconv.Atoi(v)
				out = append(out, p)
			}
		}
		return len(out) == n
	})
	return out
}

// A program that ignores the request to end, with children that have left its group and its session.
func TestStopReachesEverything(t *testing.T) {
	d := start(t, `trap '' TERM INT HUP; echo pid $$; setsid sh -c 'trap "" TERM HUP; echo pid $$; (setsid sh -c "trap \"\" TERM HUP; echo pid \$\$; sleep 50") & sleep 51'  & while :; do sleep 1; done`)
	ps := pids(t, d, 3)
	if err := Tell(d, Message{Stop: true}); err != nil {
		t.Fatal(err)
	}
	s := end(t, d)
	if s.How != "stopped" || s.Code != 137 {
		t.Errorf("%+v", s)
	}
	for _, p := range ps {
		if alivePid(p) {
			t.Errorf("program %d is still there", p)
		}
	}
}

func TestLeftBehind(t *testing.T) {
	d := start(t, `(setsid sh -c 'echo pid $$; sleep 40' &) ; sleep 0.3; echo bye`)
	s := end(t, d)
	if p := pids(t, d, 1); alivePid(p[0]) || s.Left < 1 || s.Code != 0 || s.How != "ended" {
		t.Errorf("%+v, alive: %v", s, alivePid(p[0]))
	}
}

func TestTimeLimitAndMissingProgram(t *testing.T) {
	d := start(t, `sleep 30`, func(s *Spec) { s.Most = 1 })
	if s := end(t, d); s.How != "stopped" || s.Note == "" {
		t.Errorf("%+v", s)
	}
	d = start(t, ``, func(s *Spec) { s.Args = []string{"/nonexistent/tool"} })
	if s := end(t, d); s.Code != 127 || s.Note == "" {
		t.Errorf("%+v", s)
	}
}

// Much output keeps only its last parts, with places that still count from the beginning.
func TestMuchOutput(t *testing.T) {
	d := start(t, `i=0; head -c 40000000 /dev/zero | tr '\0' x; echo; echo the end`)
	s := end(t, d)
	b, skipped, err := Read(d, 0, 100<<20)
	if err != nil || s.Code != 0 || skipped == 0 || !strings.HasSuffix(string(b), "the end\r\n") || skipped+int64(len(b)) != Size(d) || Size(d) != 40000000+11 {
		t.Fatalf("%v %+v skipped %d, %d bytes, size %d", err, s, skipped, len(b), Size(d))
	}
	if len(b) > (parts+1)*partSize {
		t.Errorf("%d bytes are kept", len(b))
	}
}

// When the keeper itself is ended, the program is found by its start time and ended on the next look.
func TestSweep(t *testing.T) {
	d := start(t, `trap '' HUP; echo pid $$; while :; do sleep 1; done`)
	p := pids(t, d, 1)[0]
	s, _ := Look(d)
	_ = syscall.Kill(s.Keeper, syscall.SIGKILL)
	until(t, "the keeper to end", func() bool { return !Alive(d) })
	if !alivePid(p) {
		t.Skip("the program ended with its terminal")
	}
	Sweep(d)
	until(t, "the program to end", func() bool { return !alivePid(p) })
	if s, _ := Look(d); s.Ended {
		t.Error("the end was made up")
	}
}

func TestLogGoesOn(t *testing.T) {
	dir := t.TempDir()
	l, err := OpenLog(filepath.Join(dir, "out"), 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		if err := l.Put([]byte(strings.Repeat(fmt.Sprint(i), 1<<20))); err != nil {
			t.Fatal(err)
		}
	}
	l.Close()
	for _, off := range []int64{5<<20 + 7, 4 << 20, 1<<20 + 3} {
		l, err = OpenLog(filepath.Join(dir, "out"), off)
		if err != nil {
			t.Fatal(err)
		}
		if Size(dir) != off {
			t.Fatal(Size(dir), off)
		}
		if err := l.Put([]byte("new")); err != nil {
			t.Fatal(err)
		}
		l.Close()
		if b, _, _ := Read(dir, off-2, 100); len(b) != 5 || string(b[2:]) != "new" {
			t.Fatalf("%q", b)
		}
	}
}
