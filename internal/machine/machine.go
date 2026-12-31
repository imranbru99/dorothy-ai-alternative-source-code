package machine

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/hold"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/tree"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/veil"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
)

// Version of the runner.
const Version = "1.0.0"

// Paces of the runner. Tests make them shorter.
var (
	Beat       = 250 * time.Millisecond
	Silence    = 300 * time.Millisecond
	Aged       = 700 * time.Millisecond
	TouchEvery = 15 * time.Second
	leastSpace = uint64(200 << 20)
)

const (
	mostBehind = 1 << 20
	catchUp    = 256 << 10
)

// Options of a run.
type Options struct {
	Keeper []string // how this program is called as a keeper
	Say    func(string)
	With   bool // agents end with the runner
}

type lane struct {
	ID      int64      `json:"id"`
	Agent   string     `json:"agent"`
	Project string     `json:"project"`
	Title   string     `json:"title"`
	Began   time.Time  `json:"began"`
	Tree    *tree.Lane `json:"tree"`
	End     *wire.End  `json:"end"`
	Told    bool       `json:"told"` // the end has arrived at the control room
	Cols    int        `json:"cols"`
	Rows    int        `json:"rows"`

	dir      string
	mu       sync.Mutex
	mask     mask
	sent     *hold.Log
	held     []byte // raw output that is not settled
	fresh    time.Time
	first    time.Time
	stamp    time.Time // of the newest output that is ready
	have     int64     // what the control room has; -1 while unknown
	size     bool      // the size is to be told
	touched  []string
	seen     bool // touched is to be told
	work     *wire.Work
	looked   time.Time
	jobs     chan func()
	starting atomic.Bool
	gone     atomic.Bool
}

type mask struct {
	Raw    int64       `json:"raw"`
	Sent   int64       `json:"sent"`
	Stream veil.Stream `json:"stream"`
}

type runner struct {
	c      *Config
	o      Options
	boot   string
	repos  map[string]*tree.Repo
	mu     sync.Mutex
	lanes  map[int64]*lane
	orders map[int64]*journal
	poke   chan struct{}
	web    *http.Client
	cut    bool // the key does not work any more
	linked bool
}

type journal struct {
	Done  *wire.Done `json:"done"` // nil while it is worked on
	Told  bool       `json:"told"`
	Since time.Time  `json:"since"`
}

func (r *runner) say(f string, a ...any) {
	if r.o.Say != nil {
		s, _ := veil.Text(fmt.Sprintf(f, a...))
		r.o.Say(wire.Clean(s, 1000, false))
	}
}

// Run works until the context ends.
func Run(cx context.Context, c *Config, o Options) error {
	if err := gitVersion(); err != nil {
		return err
	}
	if err := c.readKey(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(c.Folder, "lanes"), 0o700); err != nil {
		return err
	}
	free, err := lock(filepath.Join(c.Folder, "lock"))
	if err != nil {
		return fmt.Errorf("another runner works in %s", c.Folder)
	}
	defer free()
	r := &runner{c: c, o: o, repos: map[string]*tree.Repo{}, lanes: map[int64]*lane{}, orders: map[int64]*journal{}, poke: make(chan struct{}, 1)}
	r.web = &http.Client{Timeout: 70 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("the control room answers with another address; write the final one into the file")
	}}
	if r.boot, err = c.identity(); err != nil {
		return err
	}
	for n, p := range c.Projects {
		g, err := tree.Open(cx, n, p.Path, p.Base, filepath.Join(c.Folder, "git", n), c.Author.Name, c.Author.Email)
		if err != nil {
			return fmt.Errorf("project %s: %w", n, err)
		}
		r.repos[n] = g
	}
	if b, err := os.ReadFile(filepath.Join(c.Folder, "orders.json")); err == nil {
		if err := json.Unmarshal(b, &r.orders); err != nil {
			return fmt.Errorf("orders.json cannot be read, so it is not certain which orders were carried out: %w", err)
		}
		for id, j := range r.orders {
			if j.Done == nil { // begun before the runner fell over; the order may come once more
				delete(r.orders, id)
			}
		}
	}
	if err := r.find(); err != nil {
		return err
	}
	var wg sync.WaitGroup
	defer func() {
		wg.Wait()
		for _, l := range r.lanes {
			close(l.jobs)
		}
	}()
	wg.Go(func() { r.listen(cx) })
	wg.Go(func() { r.talk(cx) })
	t := time.NewTicker(Beat)
	defer t.Stop()
	for {
		select {
		case <-cx.Done():
			n := r.running()
			if o.With {
				wg.Wait() // no order comes after this
				r.stopAll()
			} else if n > 0 {
				r.say("the runner ends; %d agents go on. Start it again to see them, or stop them with: gantry stop all", n)
			}
			return nil
		case <-t.C:
			for _, l := range r.all() {
				r.pump(l)
			}
		}
	}
}

func (c *Config) identity() (string, error) {
	name := filepath.Join(c.Folder, "id")
	if b, err := os.ReadFile(name); err == nil && len(b) == 32 {
		return string(b), nil
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	return id, hold.WriteFile(name, []byte(id))
}

func (r *runner) all() []*lane {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*lane, 0, len(r.lanes))
	for _, l := range r.lanes {
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (r *runner) running() (n int) {
	for _, l := range r.all() {
		l.mu.Lock()
		if l.End == nil {
			n++
		}
		l.mu.Unlock()
	}
	return n
}

// stopAll ends every agent, also those that are just being started.
func (r *runner) stopAll() {
	told := map[int64]bool{}
	for range 600 {
		busy := false
		for _, l := range r.all() {
			if l.starting.Load() {
				busy = true
			} else if hold.Alive(l.dir) {
				busy = true
				if !told[l.ID] {
					told[l.ID] = hold.Tell(l.dir, hold.Message{Stop: true}) == nil
				}
			}
		}
		if !busy {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (l *lane) save() error {
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return hold.WriteFile(filepath.Join(l.dir, "lane.json"), b)
}

// find reads the lanes that an earlier run has left. Not one is started again.
func (r *runner) find() error {
	es, err := os.ReadDir(filepath.Join(r.c.Folder, "lanes"))
	if err != nil {
		return err
	}
	for _, e := range es {
		id, err := strconv.ParseInt(e.Name(), 10, 64)
		if err != nil {
			continue
		}
		l := r.newLane(id)
		b, err := os.ReadFile(filepath.Join(l.dir, "lane.json"))
		if errors.Is(err, os.ErrNotExist) {
			l.End = &wire.End{How: "lost", Code: -1, Note: "the runner was interrupted before the start; nothing ran"}
		} else if err != nil {
			return err
		} else if err := json.Unmarshal(b, l); err != nil {
			return fmt.Errorf("%s: %w", l.dir, err)
		}
		if b, err := os.ReadFile(filepath.Join(l.dir, "mask.json")); err == nil {
			if err := json.Unmarshal(b, &l.mask); err != nil {
				return fmt.Errorf("%s: %w", l.dir, err)
			}
		}
		if l.sent, err = hold.OpenLog(filepath.Join(l.dir, "sent", "out"), l.mask.Sent); err != nil {
			return err
		}
		if a, ok := r.c.Agents[l.Agent]; ok {
			_, l.mask.Stream.Exact = a.env()
		}
		r.lanes[id] = l
		go l.work1()
	}
	return nil
}

func (r *runner) newLane(id int64) *lane {
	return &lane{ID: id, dir: filepath.Join(r.c.Folder, "lanes", strconv.FormatInt(id, 10)), have: -1, jobs: make(chan func(), 100), size: true}
}

func (l *lane) work1() {
	for f := range l.jobs {
		f()
	}
}

// pump takes new output of an agent, hides secrets in it and keeps the result until the control room has it.
func (r *runner) pump(l *lane) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gone.Load() || l.starting.Load() {
		return
	}
	now := time.Now()
	st, _ := hold.Look(l.dir)
	alive := hold.Alive(l.dir)
	if !alive && l.End == nil {
		st, _ = hold.Look(l.dir) // it may have written its last words just now
	}
	for {
		b, skipped, err := hold.Read(l.dir, l.mask.Raw+int64(len(l.held)), 256<<10)
		if err != nil {
			r.say("agent %d: its output cannot be read: %v", l.ID, err)
			break
		}
		if skipped > 0 {
			l.settle(fmt.Appendf(nil, "\x18\x1b[0m\r\n[%d bytes of output came too fast and are left out]\r\n", skipped+int64(len(l.held))), int64(len(l.held))+skipped)
			l.held = nil
		}
		if len(b) == 0 {
			break
		}
		if len(l.held) == 0 {
			l.first = now
		}
		l.held, l.fresh = append(l.held, b...), now
		if !l.take(false) {
			return // no room on the disk; the raw output waits
		}
		if len(b) < 256<<10 {
			break
		}
	}
	over := l.End != nil || st == nil && !alive || st != nil && st.Ended || !alive
	if len(l.held) > 0 && (over || now.Sub(l.fresh) >= Silence) {
		if l.take(true) && over && l.settle(nil, int64(len(l.held))) { // half a sequence, or the beginning of a secret
			l.held = nil
		}
	} else if len(l.held) > 0 && now.Sub(l.first) >= Aged {
		if i := bytes.LastIndexFunc(l.held, func(c rune) bool { return c <= ' ' }); i > 0 {
			rest := append([]byte{}, l.held[i:]...)
			l.held = l.held[:i]
			l.take(true)
			l.held, l.first = append(l.held, rest...), now
		}
	}
	if l.End == nil && over {
		switch {
		case st == nil:
			l.End = &wire.End{How: "lost", Code: -1, Note: "the agent could not be started"}
		case st.Ended:
			l.End = &wire.End{How: st.How, Code: st.Code, Left: st.Left, Note: st.Note}
			if st.Lost > 0 {
				l.End.Note = strings.TrimSpace(fmt.Sprintf("%s %d bytes of output found no place on the disk.", l.End.Note, st.Lost))
			}
		default:
			hold.Sweep(l.dir)
			l.End = &wire.End{How: "lost", Code: -1, Note: "the machine or the keeper of the terminal stopped while the agent was at work; its folder is as it was"}
		}
		if err := l.save(); err != nil {
			l.End = nil // tried again with the next beat
			return
		}
		r.say("agent %d (%s) %s, code %d", l.ID, l.Agent, l.End.How, l.End.Code)
		r.look(l, true)
	} else if l.End == nil && now.Sub(l.looked) > TouchEvery {
		r.look(l, false)
	}
}

// take settles held output. Without quiet only whole lines.
func (l *lane) take(quiet bool) bool {
	before := l.mask.Stream
	out, used := l.mask.Stream.Take(l.held, quiet)
	if used == 0 {
		return true
	}
	if !l.settle(out, int64(used)) {
		l.mask.Stream = before
		return false
	}
	l.held, l.first = append([]byte{}, l.held[used:]...), time.Now()
	return true
}

func (l *lane) settle(out []byte, used int64) bool {
	if len(out) > 0 {
		if err := l.sent.Put(out); err != nil {
			return false
		}
	}
	m := l.mask
	m.Raw, m.Sent = m.Raw+used, m.Sent+int64(len(out))
	b, err := json.Marshal(m)
	if err == nil {
		err = hold.WriteFile(filepath.Join(l.dir, "mask.json"), b)
	}
	if err != nil { // take the log back, so that both stay together
		l.sent.Close()
		if s, err := hold.OpenLog(filepath.Join(l.dir, "sent", "out"), l.mask.Sent); err == nil {
			l.sent = s
		}
		return false
	}
	l.mask, l.stamp = m, time.Now()
	return true
}

// look compares the folder in the background. The lane is locked by the caller.
func (r *runner) look(l *lane, whole bool) {
	g := r.repos[l.Project]
	if g == nil || l.Tree == nil {
		return
	}
	l.looked = time.Now()
	select {
	case l.jobs <- func() {
		if whole {
			if _, err := r.compare(l); err != nil {
				r.say("agent %d: %v", l.ID, err)
			}
			return
		}
		fs, err := g.Touched(context.Background(), l.Tree)
		if err != nil {
			return
		}
		l.mu.Lock()
		if !l.gone.Load() && (l.touched == nil || !slices.Equal(fs, l.touched)) {
			l.touched, l.seen = fs, true
		}
		l.mu.Unlock()
	}:
	default:
	}
}

func (r *runner) compare(l *lane) (*wire.Work, error) {
	g := r.repos[l.Project]
	if g == nil || l.Tree == nil {
		return nil, errors.New("this agent has no folder")
	}
	w, err := g.Look(context.Background(), l.Tree)
	if err != nil {
		w = &wire.Work{Base: l.Tree.Base, Note: "The folder could not be compared: " + err.Error()}
	}
	w.Patch, _ = veil.Text(w.Patch)
	w.Note, _ = veil.Text(w.Note)
	l.mu.Lock()
	defer l.mu.Unlock()
	_ = l.save()
	l.work, l.touched = w, []string{}
	for _, f := range w.Files {
		l.touched = append(l.touched, f.Path)
	}
	return w, err
}

// news collects what the control room does not have yet.
func (r *runner) news() wire.News {
	n := wire.News{Boot: r.boot}
	room, works := wire.MostNews, 0
	for _, l := range r.all() {
		l.mu.Lock()
		if l.gone.Load() || l.starting.Load() {
			l.mu.Unlock()
			continue
		}
		x := wire.Lane{ID: l.ID}
		tell := l.have < 0
		if l.Tree != nil && l.have < 0 {
			x.Branch = l.Tree.Branch
		}
		if l.size {
			x.Cols, x.Rows, tell = l.Cols, l.Rows, true
		}
		if l.have >= 0 && l.have < l.mask.Sent && room > 0 {
			from := l.have
			if l.mask.Sent-from > mostBehind {
				from = l.mask.Sent - catchUp
			}
			b, skipped, err := hold.Read(filepath.Join(l.dir, "sent"), from, min(room, 256<<10))
			if err == nil && len(b) > 0 {
				x.Off, x.Out = from+skipped, b
				x.Skip = x.Off - l.have
				x.Ago = max(0, time.Since(l.stamp).Milliseconds())
				room -= len(b)
				tell = true
			}
		}
		if l.seen {
			x.Touched, x.Seen, tell = l.touched, true, true
		}
		if l.work != nil && works < 3 {
			x.Work, tell = l.work, true
			works++
		}
		if l.End != nil && !l.Told && l.have == l.mask.Sent && len(l.held) == 0 {
			x.End, tell = l.End, true
		}
		if tell {
			n.Lanes = append(n.Lanes, x)
		}
		l.mu.Unlock()
	}
	r.mu.Lock()
	for _, j := range r.orders {
		if j.Done != nil && !j.Told && len(n.Done) < 100 {
			n.Done = append(n.Done, *j.Done)
		}
	}
	r.mu.Unlock()
	return n
}

// talk sends news. One message at a time, so nothing overtakes.
func (r *runner) talk(cx context.Context) {
	wait, last := time.Second, time.Time{}
	for cx.Err() == nil {
		pause := Beat
		if r.ready(cx) {
			n := r.news()
			if len(n.Lanes)+len(n.Done) > 0 || time.Since(last) > 15*time.Second {
				var g wire.Got
				if err := r.call(cx, "send", n, &g); err != nil {
					r.trouble(cx, err)
					pause, wait = wait, min(wait*2, 30*time.Second)
				} else {
					r.took(n, g)
					last, wait = time.Now(), time.Second
				}
			}
		} else {
			pause, wait = wait, min(wait*2, 30*time.Second)
		}
		select {
		case <-cx.Done():
		case <-time.After(pause):
		}
	}
}

func (r *runner) took(n wire.News, g wire.Got) {
	drop := map[int64]bool{}
	for _, id := range g.Drop {
		drop[id] = true
	}
	for _, x := range n.Lanes {
		r.mu.Lock()
		l := r.lanes[x.ID]
		r.mu.Unlock()
		if l == nil {
			continue
		}
		l.mu.Lock()
		if have, ok := g.Have[x.ID]; ok {
			l.have = min(have, l.mask.Sent)
		}
		if drop[x.ID] { // forgotten over there: the agent stays under the control of its own machine
			l.have = l.mask.Sent
			if l.End != nil {
				l.Told = true
				_ = l.save()
			}
		}
		if x.Cols > 0 && x.Cols == l.Cols && x.Rows == l.Rows {
			l.size = false
		}
		if x.Seen && slices.Equal(x.Touched, l.touched) {
			l.seen = false
		}
		if x.Work != nil && x.Work == l.work {
			l.work = nil
		}
		if x.End != nil && slices.Contains(g.Ended, x.ID) {
			l.Told = true
			_ = l.save()
		}
		l.mu.Unlock()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range g.Done {
		if j := r.orders[id]; j != nil {
			j.Told = true
		}
	}
	if len(g.Done) > 0 {
		for id, j := range r.orders {
			if j.Told && time.Since(j.Since) > 24*time.Hour {
				delete(r.orders, id)
			}
		}
		_ = r.saveOrders()
	}
}

func (r *runner) saveOrders() error {
	b, err := json.Marshal(r.orders)
	if err != nil {
		return err
	}
	return hold.WriteFile(filepath.Join(r.c.Folder, "orders.json"), b)
}

type refused struct {
	code int
	text string
}

func (e refused) Error() string { return e.text }

func (r *runner) call(cx context.Context, what string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	q, err := http.NewRequestWithContext(cx, "POST", r.c.Server+"/api/v1/machine/"+what, bytes.NewReader(b))
	if err != nil {
		return err
	}
	r.mu.Lock()
	q.Header.Set("Authorization", "Bearer "+r.c.key)
	r.mu.Unlock()
	q.Header.Set("Content-Type", "application/json")
	q.Header.Set("User-Agent", "gantry-runner/"+Version)
	p, err := r.web.Do(q)
	if err != nil {
		return err
	}
	defer p.Body.Close()
	b, err = io.ReadAll(io.LimitReader(p.Body, 8<<20))
	if err != nil {
		return err
	}
	if p.StatusCode != http.StatusOK {
		var e struct{ Error string }
		_ = json.Unmarshal(b, &e)
		if e.Error == "" {
			e.Error = "the control room answers " + p.Status
		}
		return refused{p.StatusCode, wire.Clean(e.Error, 300, false)}
	}
	return json.Unmarshal(b, out)
}

func (r *runner) trouble(cx context.Context, err error) {
	if cx.Err() != nil {
		return
	}
	r.mu.Lock()
	was := r.linked
	r.linked = false
	var no refused
	if errors.As(err, &no) && no.code == http.StatusUnauthorized && !r.cut {
		r.cut = true
		r.mu.Unlock()
		r.say("the key of this machine does not work any more. Nothing is sent and no orders are taken. %d agents go on here; stop them with: gantry stop all", r.running())
		return
	}
	cut := r.cut
	r.mu.Unlock()
	if was && !cut {
		r.say("no contact with the control room: %v", err)
	}
}

// ready says hello when that is due.
func (r *runner) ready(cx context.Context) bool {
	r.mu.Lock()
	linked, cut, key := r.linked, r.cut, r.c.key
	r.mu.Unlock()
	if cut { // only a new key in the file opens the way again
		c := *r.c
		if c.readKey() != nil || c.key == key {
			return false
		}
		r.mu.Lock()
		r.c.key, r.cut = c.key, false
		r.mu.Unlock()
	}
	if linked {
		return true
	}
	h := r.c.hello()
	h.Boot = r.boot
	for _, l := range r.all() {
		h.Lanes = append(h.Lanes, l.ID)
	}
	var w wire.Welcome
	if err := r.call(cx, "hello", h, &w); err != nil {
		r.mu.Lock()
		r.linked = true // so that the reason is said
		r.mu.Unlock()
		r.trouble(cx, err)
		return false
	}
	for _, l := range r.all() {
		l.mu.Lock()
		l.have, l.size = -1, true
		l.mu.Unlock()
	}
	r.mu.Lock()
	r.linked = true
	r.mu.Unlock()
	r.say("connected as %s", w.Machine)
	return true
}

func (c *Config) hello() wire.Hello {
	h := wire.Hello{Version: Version, System: runtime.GOOS + "/" + runtime.GOARCH, Places: c.Places}
	for n, p := range c.Projects {
		h.Projects = append(h.Projects, wire.Project{Name: n, Base: p.Base})
	}
	for n, a := range c.Agents {
		h.Agents = append(h.Agents, wire.Agent{Name: n, Say: a.Say, Answers: c.answers(a), Projects: a.Projects})
	}
	sort.Slice(h.Projects, func(i, j int) bool { return h.Projects[i].Name < h.Projects[j].Name })
	sort.Slice(h.Agents, func(i, j int) bool { return h.Agents[i].Name < h.Agents[j].Name })
	return h
}

// listen asks for orders and carries them out.
func (r *runner) listen(cx context.Context) {
	wait := time.Second
	for cx.Err() == nil {
		r.mu.Lock()
		linked := r.linked && !r.cut
		w := wire.Wait{Boot: r.boot}
		for id, j := range r.orders {
			if !j.Told {
				w.Known = append(w.Known, id)
			}
		}
		r.mu.Unlock()
		pause := time.Duration(0)
		if linked {
			var os []wire.Order
			if err := r.call(cx, "wait", w, &os); err != nil {
				r.trouble(cx, err)
				pause, wait = wait, min(wait*2, 30*time.Second)
			} else {
				wait = time.Second
				for _, o := range os {
					r.order(o)
				}
			}
		} else {
			pause = Beat
		}
		select {
		case <-cx.Done():
		case <-time.After(pause):
		}
	}
}

// order accepts an order once. It is written down before anything happens, so a repeated one is only answered.
func (r *runner) order(o wire.Order) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if j := r.orders[o.ID]; j != nil {
		j.Told = false // it asks again, so the answer was lost
		return
	}
	j := &journal{Since: time.Now()}
	if o.Kind == wire.Type { // rather lost than typed twice
		j.Done = &wire.Done{ID: o.ID, OK: true}
	}
	r.orders[o.ID] = j
	if err := r.saveOrders(); err != nil {
		if o.Kind != wire.Stop { // a stop always happens
			j.Done = &wire.Done{ID: o.ID, Later: true, Note: "the machine cannot write to its disk: " + err.Error()}
			return
		}
	}
	l := r.lanes[o.Lane]
	done := func(d wire.Done) {
		d.ID = o.ID
		d.Note, _ = veil.Text(wire.Clean(d.Note, 1000, false))
		r.mu.Lock()
		j.Done = &d
		_ = r.saveOrders()
		r.mu.Unlock()
	}
	if o.Kind == wire.Start {
		if l != nil { // from before a fall; it is there and tells itself how it is
			go done(wire.Done{OK: true})
			return
		}
		l = r.newLane(o.Lane)
		l.starting.Store(true)
		if n := r.busy(); n >= r.c.Places {
			go done(wire.Done{Later: true, Note: fmt.Sprintf("all %d places of the machine are taken", r.c.Places)})
			return
		}
		r.lanes[o.Lane] = l
		go l.work1()
		l.jobs <- func() { done(r.start(l, o)) }
		return
	}
	queue := func(f func()) {
		select {
		case l.jobs <- f:
		default:
			go done(wire.Done{Note: "this agent has too many orders to carry out already"})
		}
	}
	if l == nil {
		if o.Kind == wire.Remove {
			go done(wire.Done{OK: true, Note: "there is nothing left on the machine"})
		} else {
			go done(wire.Done{Note: "the machine does not know this agent any more"})
		}
		return
	}
	switch o.Kind {
	case wire.Type:
		go func() {
			if err := r.typed(l, o); err != nil {
				done(wire.Done{Note: err.Error()})
			}
		}()
	case wire.Stop:
		stop := func() {
			err := hold.Tell(l.dir, hold.Message{Stop: true})
			if errors.Is(err, hold.ErrGone) {
				err = nil
			}
			done(answer("", err))
		}
		if l.starting.Load() { // it waits for the start, or it would find nobody to stop
			queue(stop)
		} else {
			go stop()
		}
	case wire.Size:
		go func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			err := hold.Tell(l.dir, hold.Message{Cols: o.Cols, Rows: o.Rows})
			if err == nil && o.Cols > 0 && o.Rows > 0 {
				l.Cols, l.Rows, l.size = o.Cols, o.Rows, true
				err = l.save()
			}
			go done(answer("", err))
		}()
	case wire.Look, wire.Merge, wire.Remove:
		queue(func() { done(r.folder(l, o)) })
	default:
		go done(wire.Done{Note: "this runner does not know the order " + wire.Clean(o.Kind, 40, false)})
	}
}

func answer(head string, err error) wire.Done {
	if err != nil {
		return wire.Done{Note: err.Error()}
	}
	return wire.Done{OK: true, Head: head}
}

func (r *runner) busy() (n int) {
	for _, l := range r.lanes {
		if l.starting.Load() {
			n++
			continue
		}
		l.mu.Lock()
		if l.End == nil {
			n++
		}
		l.mu.Unlock()
	}
	return n
}

// typed passes on an answer. The control room has cleaned it already; this machine does not rely on that.
func (r *runner) typed(l *lane, o wire.Order) error {
	a, ok := r.c.Agents[l.Agent]
	if !ok || !r.c.answers(a) {
		return errors.New("the file of this machine does not allow answers to this agent")
	}
	b := []byte(wire.Clean(o.Text, wire.MostTyped, false))
	for _, k := range o.Keys {
		s, ok := wire.Keys[k]
		if !ok {
			return errors.New("unknown key")
		}
		b = append(b, s...)
	}
	if len(b) == 0 {
		return nil
	}
	return hold.Tell(l.dir, hold.Message{Type: b})
}

// start makes the folder and starts the command from the file of this machine.
func (r *runner) start(l *lane, o wire.Order) wire.Done {
	give := func(err error, later bool) wire.Done {
		r.mu.Lock()
		delete(r.lanes, l.ID)
		l.gone.Store(true)
		r.mu.Unlock()
		r.say("agent %d was not started: %v", l.ID, err)
		return wire.Done{Note: err.Error(), Later: later}
	}
	if err := r.c.may(o.Agent, o.In); err != nil {
		return give(err, false)
	}
	if n := space(r.c.Folder); n < leastSpace {
		return give(fmt.Errorf("only %d MB are free on the disk of the machine", n>>20), true)
	}
	a, g := r.c.Agents[o.Agent], r.repos[o.In]
	title := wire.Clean(o.Title, 200, false)
	text := wire.Clean(o.Text, wire.MostText, true)
	l.mu.Lock()
	l.Agent, l.Project, l.Title, l.Began = o.Agent, o.In, title, time.Now()
	l.Cols, l.Rows = max(o.Cols, 20), max(o.Rows, 5)
	l.mu.Unlock()
	if err := os.Mkdir(l.dir, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return give(errors.New("there is a folder for this agent already"), false)
		}
		return give(err, true)
	}
	undo := func(err error, later bool) wire.Done {
		if l.Tree != nil {
			if _, e := g.Remove(context.Background(), l.Tree); e != nil {
				return give(errors.Join(err, e), false)
			}
		}
		_ = os.RemoveAll(l.dir)
		return give(err, later)
	}
	mark := make([]byte, 3)
	_, _ = rand.Read(mark)
	branch := fmt.Sprintf("%s%d-%s-%s", wire.BranchRoot, l.ID, wire.Slug(title), hex.EncodeToString(mark))
	t, err := g.Add(context.Background(), filepath.Join(l.dir, "tree"), filepath.Join(l.dir, "index"), branch, o.From)
	if err != nil {
		return undo(err, false)
	}
	l.mu.Lock()
	l.Tree = t
	err = l.save()
	l.mu.Unlock()
	if err != nil {
		return undo(err, true)
	}
	file := filepath.Join(l.dir, "task.md")
	if err := os.WriteFile(file, []byte("# "+title+"\n\n"+text+"\n"), 0o600); err != nil {
		return undo(err, true)
	}
	if l.sent, err = hold.OpenLog(filepath.Join(l.dir, "sent", "out"), 0); err != nil {
		return undo(err, true)
	}
	env, hide := a.env()
	l.mask.Stream.Exact = hide
	argv := a.command(title, text, file)
	if argv[0], err = r.c.program(argv[0]); err != nil {
		return undo(err, false)
	}
	env = append(env, "GANTRY_TASK="+file, fmt.Sprintf("GANTRY_LANE=%d", l.ID), "GANTRY_PROJECT="+l.Project)
	// from here on the lane counts as started, whatever happens
	err = hold.Begin(l.dir, hold.Spec{Args: argv, Dir: t.Dir, Env: env, Cols: l.Cols, Rows: l.Rows, Most: int64(r.c.Hours * 3600)}, r.o.Keeper)
	r.mu.Lock()
	l.starting.Store(false)
	r.mu.Unlock()
	if err != nil {
		r.say("agent %d: %v", l.ID, err)
	} else {
		r.say("agent %d (%s) works on %s: %s", l.ID, l.Agent, l.Project, title)
	}
	return wire.Done{OK: true}
}

func (r *runner) folder(l *lane, o wire.Order) wire.Done {
	l.mu.Lock()
	ended, g := l.End != nil, r.repos[l.Project]
	l.mu.Unlock()
	if o.Kind == wire.Remove && l.Tree == nil {
		return r.forget(l, "")
	}
	if g == nil || l.Tree == nil {
		return wire.Done{Note: "the file of this machine does not name the project any more"}
	}
	switch o.Kind {
	case wire.Look:
		w, err := r.compare(l)
		return answer(w.Head, err)
	case wire.Merge:
		if !ended {
			return wire.Done{Note: "the agent is still at work; stop it first"}
		}
		title, _ := veil.Text(l.Title)
		head, err := g.Merge(context.Background(), l.Tree, o.Head, "Merge "+l.Tree.Branch+"\n\n"+title)
		_ = l.save()
		if errors.Is(err, tree.ErrMoved) {
			_, _ = r.compare(l)
		}
		return answer(head, err)
	}
	if !ended {
		return wire.Done{Note: "the agent is still at work; stop it first"}
	}
	kept, err := g.Remove(context.Background(), l.Tree)
	if err != nil {
		return wire.Done{Note: err.Error()}
	}
	return r.forget(l, kept)
}

func (r *runner) forget(l *lane, kept string) wire.Done {
	l.mu.Lock()
	l.gone.Store(true)
	l.sent.Close()
	l.mu.Unlock()
	if err := os.RemoveAll(l.dir); err != nil {
		return wire.Done{Note: err.Error()}
	}
	r.mu.Lock()
	delete(r.lanes, l.ID)
	r.mu.Unlock()
	return wire.Done{OK: true, Note: kept}
}
