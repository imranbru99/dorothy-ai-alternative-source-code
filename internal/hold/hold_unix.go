//go:build linux || darwin

package hold

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/term"
)

// Patience is the time between asking a program to end and ending it.
var Patience = 5 * time.Second

// Begin writes down what to start and starts a keeper for it. A folder can be used once: a second call fails, whatever
// became of the first.
func Begin(dir string, spec Spec, keeper []string) error {
	b, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, "out"), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "spec.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := unix.Mkfifo(filepath.Join(dir, "ctl"), 0o600); err != nil {
		return err
	}
	c := exec.Command(keeper[0], append(append([]string{}, keeper[1:]...), dir)...)
	c.Dir = dir
	c.Env = []string{"PATH=" + os.Getenv("PATH")}
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return err
	}
	go func() { _ = c.Wait() }()
	for range 500 {
		if s, err := Look(dir); err == nil && s != nil {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return errors.New("the keeper of the terminal did not answer")
}

// Alive reports whether a keeper looks after the folder.
func Alive(dir string) bool {
	f, err := os.Open(filepath.Join(dir, "alive"))
	if err != nil {
		return false
	}
	defer f.Close()
	if unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB) != nil {
		return true
	}
	return false
}

// Tell sends a message to the keeper.
func Tell(dir string, m Message) error {
	f, err := os.OpenFile(filepath.Join(dir, "ctl"), os.O_WRONLY|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.ENXIO) || errors.Is(err, os.ErrNotExist) {
		return ErrGone
	}
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		part := m
		if len(m.Type) > 2000 {
			part.Type = m.Type[:2000]
		}
		b, err := json.Marshal(part)
		if err != nil {
			return err
		}
		_ = f.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if _, err := f.Write(append(b, '\n')); err != nil { // short enough to arrive in one piece
			return err
		}
		if len(m.Type) <= 2000 {
			return nil
		}
		m = Message{Type: m.Type[2000:]}
	}
}

// Keep is the life of a keeper. It returns when the program and everything it started have ended.
func Keep(dir string) error {
	alive, err := os.OpenFile(filepath.Join(dir, "alive"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer alive.Close()
	if err := unix.Flock(int(alive.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return errors.New("another keeper is at work here")
	}
	if s, err := Look(dir); err != nil || s != nil {
		return errors.Join(err, errors.New("this folder was used before"))
	}
	st := State{Keeper: os.Getpid()}
	note := func() error { return save(filepath.Join(dir, "state.json"), st) }
	fail := func(err error) error {
		st.Ended, st.Code, st.How, st.Note = true, 127, "ended", err.Error()
		return errors.Join(err, note())
	}
	b, err := os.ReadFile(filepath.Join(dir, "spec.json"))
	if err != nil {
		return err
	}
	var spec Spec
	if err := json.Unmarshal(b, &spec); err != nil {
		return err
	}
	// Before the start, so that a keeper that falls over now is never followed by a second start.
	if err := note(); err != nil {
		return err
	}
	adopt()
	ptm, pts, err := openPair()
	if err != nil {
		return fail(err)
	}
	defer ptm.Close()
	size := func(w, h int) {
		w, h = term.Fit(w, h)
		_ = unix.IoctlSetWinsize(int(ptm.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Col: uint16(w), Row: uint16(h)})
	}
	size(spec.Cols, spec.Rows)
	ctl, err := os.OpenFile(filepath.Join(dir, "ctl"), os.O_RDWR|unix.O_NONBLOCK, 0)
	if err != nil {
		pts.Close()
		return fail(err)
	}
	defer ctl.Close()
	out, err := OpenLog(filepath.Join(dir, "out"), 0)
	if err != nil {
		pts.Close()
		return fail(err)
	}
	defer out.Close()

	p, err := os.StartProcess(spec.Args[0], spec.Args, &os.ProcAttr{Dir: spec.Dir, Env: spec.Env, Files: []*os.File{pts, pts, pts}, Sys: &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}})
	pts.Close()
	if err != nil {
		return fail(err)
	}
	st.Pid, st.Began = p.Pid, began(p.Pid)
	_ = note()

	ended := make(chan int, 1)
	go func() { // also takes in what the program leaves behind
		for {
			var ws unix.WaitStatus
			pid, err := unix.Wait4(-1, &ws, 0, nil)
			if errors.Is(err, unix.EINTR) {
				continue
			}
			if err != nil { // nobody left; more may come as long as the program is there
				select {
				case ended <- -1:
				default:
				}
				return
			}
			if pid == st.Pid && (ws.Exited() || ws.Signaled()) {
				code := ws.ExitStatus()
				if ws.Signaled() {
					code = 128 + int(ws.Signal())
				}
				ended <- code
			}
		}
	}()

	typed := make(chan []byte, 64)
	go func() {
		for b := range typed {
			_, _ = ptm.Write(b)
		}
	}()
	enter := func(b []byte) {
		select {
		case typed <- b:
		default: // the program does not read
		}
	}
	read := make(chan struct{})
	screen := term.New(spec.Cols, spec.Rows, 0)
	resize := make(chan [2]int, 8)
	go func() {
		defer close(read)
		buf := make([]byte, 64<<10)
		for {
			n, err := ptm.Read(buf)
			if n > 0 {
				out.write(buf[:n])
				for len(resize) > 0 {
					s := <-resize
					screen.Resize(s[0], s[1])
				}
				_, _ = screen.Write(buf[:n])
				for _, q := range screen.Asked() {
					switch q {
					case 'p':
						x, y, _ := screen.Cursor()
						enter(fmt.Appendf(nil, "\x1b[%d;%dR", y+1, x+1))
					case 's':
						enter([]byte("\x1b[0n"))
					case 'c':
						enter([]byte("\x1b[?1;2c"))
					}
				}
			}
			if err != nil {
				return
			}
		}
	}()

	orders := make(chan Message)
	go func() {
		d := json.NewDecoder(ctl)
		for {
			var m Message
			if err := d.Decode(&m); err != nil {
				if errors.Is(err, os.ErrClosed) || errors.Is(err, io.EOF) {
					return
				}
				d = json.NewDecoder(ctl)
				time.Sleep(50 * time.Millisecond)
				continue
			}
			orders <- m
		}
	}()

	var late, limit <-chan time.Time
	if spec.Most > 0 {
		limit = time.After(time.Duration(spec.Most) * time.Second)
	}
	stop := func(why string) {
		if st.How == "" {
			st.How, st.Note = "stopped", why
			signal(st.Pid, unix.SIGTERM, true)
			signal(st.Pid, unix.SIGCONT, true)
			late = time.After(Patience)
		}
	}
	code := 0
	for running := true; running; {
		select {
		case m := <-orders:
			if len(m.Type) > 0 {
				enter(m.Type)
			}
			if m.Cols > 0 && m.Rows > 0 {
				size(m.Cols, m.Rows)
				select {
				case resize <- [2]int{m.Cols, m.Rows}:
				default:
				}
			}
			if m.Stop {
				stop("")
			}
		case <-limit:
			stop("the time limit was reached")
		case <-late:
			signal(st.Pid, unix.SIGKILL, true)
			late = time.After(time.Second)
		case code = <-ended:
			running = false
		}
	}
	// what it has started ends with it
	left := map[int]bool{}
	for round := 0; ; round++ {
		more := kin(st.Pid)
		if len(more) == 0 || round > 200 {
			break
		}
		for _, pid := range more {
			left[pid] = true
		}
		sig := unix.SIGTERM
		if round*50 >= int(min(Patience, 2*time.Second)/time.Millisecond) {
			sig = unix.SIGKILL
		}
		for _, pid := range more {
			_ = unix.Kill(pid, sig)
		}
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case <-read:
	case <-time.After(time.Second):
		_ = ptm.SetReadDeadline(time.Now())
		_ = ptm.Close()
		select {
		case <-read:
		case <-time.After(time.Second):
		}
	}
	st.Ended, st.Code, st.Left, st.Lost = true, code, len(left), out.all
	if st.How == "" {
		st.How = "ended"
	}
	for range 600 { // the disk may be full for a while
		if err = note(); err == nil {
			return nil
		}
		time.Sleep(time.Second)
	}
	return err
}

// signal reaches the group of the program, and with all also everything else that belongs to it.
func signal(pid int, sig unix.Signal, all bool) {
	if pid <= 1 {
		return
	}
	_ = unix.Kill(-pid, sig)
	if all {
		for _, k := range kin(pid) {
			_ = unix.Kill(k, sig)
		}
	}
}

// Sweep ends a program whose keeper is gone, if it is certain that it is still the same one.
func Sweep(dir string) {
	st, err := Look(dir)
	if err != nil || st == nil || st.Ended || st.Pid <= 1 || Alive(dir) || st.Began == "" || began(st.Pid) != st.Began {
		return
	}
	signal(st.Pid, unix.SIGKILL, true)
}
