package app

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/term"
)

const pastLines = 2000

// view is the screen of one agent as the server keeps it.
type view struct {
	mu   sync.Mutex
	scr  *term.Screen
	off  int64 // output that is in the screen
	gone int64 // lines already told to open pages
	n    int64 // number of the last message to open pages
	used time.Time
}

// Span is a piece of a row in one style. It holds text and nothing that could act.
type Span struct {
	T string `json:"t"`
	F string `json:"f,omitempty"`
	B string `json:"b,omitempty"`
	C string `json:"c,omitempty"` // letters: b bold, d dim, i italic, u underlined, s struck, w wide, o one column
}

var palette = [16]string{"#2b3338", "#ff6b5e", "#4fd67f", "#f2c14b", "#62a8ff", "#d98cf0", "#4dd0d0", "#d9e0e4", "#7b878f", "#ff938a", "#86eba9", "#ffd978", "#95c5ff", "#ebb5fb", "#8ce6e6", "#ffffff"}

const (
	paper = "#0c1013"
	ink   = "#d9e0e4"
)

func colour(c uint32) string {
	switch {
	case c == 0:
		return ""
	case c >= term.Exact:
		return fmt.Sprintf("#%06x", c&0xffffff)
	case c <= 16:
		return palette[c-1]
	case c <= 232:
		n := c - 17
		v := func(x uint32) uint32 {
			if x == 0 {
				return 0
			}
			return 55 + 40*x
		}
		return fmt.Sprintf("#%02x%02x%02x", v(n/36), v(n/6%6), v(n%6))
	}
	g := 8 + 10*(c-233)
	return fmt.Sprintf("#%02x%02x%02x", g, g, g)
}

func spans(l term.Line) []Span {
	cs := l.Cells
	for len(cs) > 0 && cs[len(cs)-1].Text == " " && cs[len(cs)-1].Style.BG == 0 && cs[len(cs)-1].Style.Bits&(term.Reverse|term.Under) == 0 {
		cs = cs[:len(cs)-1]
	}
	out := []Span{}
	for _, c := range cs {
		if c.Wide == 1 {
			continue
		}
		s := Span{T: c.Text, F: colour(c.Style.FG), B: colour(c.Style.BG)}
		b := c.Style.Bits
		if b&term.Bold != 0 {
			s.C += "b"
		}
		if b&term.Dim != 0 {
			s.C += "d"
		}
		if b&term.Italic != 0 {
			s.C += "i"
		}
		if b&term.Under != 0 {
			s.C += "u"
		}
		if b&term.Strike != 0 {
			s.C += "s"
		}
		if b&term.Reverse != 0 {
			if s.F == "" {
				s.F = ink
			}
			if s.B == "" {
				s.B = paper
			}
			s.F, s.B = s.B, s.F
		}
		if b&term.Hidden != 0 {
			s.T = strings.Repeat(" ", max(1, int(c.Wide)))
		} else if c.Wide == 2 {
			s.C += "w"
		} else if len(c.Text) > 1 { // another font may give it another width
			s.C += "o"
		}
		alone := strings.ContainsAny(s.C, "wo")
		if n := len(out); n > 0 && !alone && out[n-1].F == s.F && out[n-1].B == s.B && out[n-1].C == s.C {
			out[n-1].T += s.T
			continue
		}
		out = append(out, s)
	}
	return out
}

func rowsOf(ls []term.Line) [][]Span {
	out := make([][]Span, len(ls))
	for i, l := range ls {
		out[i] = spans(l)
	}
	return out
}

// RowSpan is a row that has changed.
type RowSpan struct {
	Y int    `json:"y"`
	S []Span `json:"s"`
}

// Shot is a whole screen with what is above it.
type Shot struct {
	N    int64    `json:"n"`
	W    int      `json:"w"`
	H    int      `json:"h"`
	Past [][]Span `json:"past"`
	Rows [][]Span `json:"rows"`
	X    int      `json:"x"`
	Y    int      `json:"y"`
	On   bool     `json:"on"`
}

// step is what one piece of the recorded output did.
type step struct {
	at         int64
	data       string
	cols, rows int
}

func (s *service) steps(db reader, lane int64) ([]step, int64, error) {
	cs, err := db.All("SELECT off,at,size,data FROM chunks WHERE lane_id=? ORDER BY off", lane)
	if err != nil {
		return nil, 0, err
	}
	zs, err := db.All("SELECT off,cols,rows FROM sizes WHERE lane_id=? ORDER BY off", lane)
	if err != nil {
		return nil, 0, err
	}
	out, end := []step{}, int64(0)
	for _, c := range cs {
		for len(zs) > 0 && zs[0].I("off") <= c.I("off") {
			out = append(out, step{at: c.I("at"), cols: int(zs[0].I("cols")), rows: int(zs[0].I("rows"))})
			zs = zs[1:]
		}
		out = append(out, step{at: c.I("at"), data: c.S("data")})
		end = c.I("off") + c.I("size")
	}
	for _, z := range zs {
		out = append(out, step{cols: int(z.I("cols")), rows: int(z.I("rows"))})
	}
	return out, end, nil
}

// view returns the screen of an agent, made from the stored output when it is not in memory.
func (s *service) view(l Row) (*view, error) {
	id := l.I("id")
	s.mu.Lock()
	v := s.views[id]
	if v == nil {
		v = &view{}
		s.views[id] = v
	}
	v.used = time.Now()
	s.mu.Unlock()
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.scr != nil {
		return v, nil
	}
	st, end, err := s.steps(s.a.DB, id)
	if err != nil {
		return nil, err
	}
	scr := term.New(int(l.I("cols")), int(l.I("rows")), pastLines)
	for _, x := range st {
		if x.cols > 0 {
			scr.Resize(x.cols, x.rows)
		} else {
			_, _ = scr.Write([]byte(x.data))
		}
	}
	scr.Asked()
	scr.Changed()
	past, first := scr.Past()
	v.scr, v.off, v.gone = scr, end, first+int64(len(past))
	return v, nil
}

func (v *view) shot(past int) Shot {
	v.mu.Lock()
	defer v.mu.Unlock()
	ls, _ := v.scr.Past()
	if len(ls) > past {
		ls = ls[len(ls)-past:]
	}
	x, y, on := v.scr.Cursor()
	return Shot{N: v.n, W: v.scr.W, H: v.scr.H, Past: rowsOf(ls), Rows: rowsOf(v.scr.Rows()), X: x, Y: y, On: on}
}

func (v *view) tail(n int) []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.scr.Tail(n)
}

func (v *view) text() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.scr.Text()
}

// show puts new output on the screen and tells open pages what changed.
func (s *service) show(l Row, off int64, data []byte, size int64, cols, rows int) {
	v, err := s.view(l)
	if err != nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	whole := false
	if cols > 0 && (cols != v.scr.W || rows != v.scr.H) {
		v.scr.Resize(cols, rows)
		whole = true
	}
	if off >= v.off && len(data) > 0 {
		_, _ = v.scr.Write(data)
		v.scr.Asked()
		v.off = off + size
	}
	topic := fmt.Sprintf("lane:%d", l.I("id"))
	past, first := v.scr.Past()
	total := first + int64(len(past))
	fresh := total - v.gone
	v.gone = total
	ch := v.scr.Changed()
	x, y, on := v.scr.Cursor()
	v.n++
	if whole || fresh > 300 {
		s.a.Hub.Publish(topic, "again", Row{"n": v.n})
		return
	}
	add := [][]Span{}
	if fresh > 0 {
		add = rowsOf(past[int64(len(past))-min(fresh, int64(len(past))):])
	}
	rs := []RowSpan{}
	for _, i := range ch {
		rs = append(rs, RowSpan{Y: i, S: spans(v.scr.Rows()[i])})
	}
	s.a.Hub.Publish(topic, "rows", Row{"n": v.n, "past": add, "rows": rs, "x": x, "y": y, "on": on})
}

// Frame is one step of a replay.
type Frame struct {
	T    int64     `json:"t"` // milliseconds since the first one
	W    int       `json:"w,omitempty"`
	H    int       `json:"h,omitempty"`
	Rows []RowSpan `json:"r"`
}

const mostFrames = 3000

// film plays the stored output into frames.
func (s *service) film(l Row) ([]Frame, error) {
	st, _, err := s.steps(s.a.DB, l.I("id"))
	if err != nil || len(st) == 0 {
		return []Frame{}, err
	}
	scr := term.New(int(l.I("cols")), int(l.I("rows")), 0)
	begin, every, out := int64(0), len(st)/mostFrames+1, []Frame{}
	w, h := 0, 0
	for i, x := range st {
		if i == 0 {
			begin = x.at
		}
		if x.cols > 0 {
			scr.Resize(x.cols, x.rows)
		} else {
			_, _ = scr.Write([]byte(x.data))
			scr.Asked()
		}
		if i%every != 0 && i != len(st)-1 {
			continue
		}
		f := Frame{T: max(0, x.at-begin)}
		if n := len(out); n > 0 {
			f.T = max(f.T, out[n-1].T)
		}
		if scr.W != w || scr.H != h {
			w, h = scr.W, scr.H
			f.W, f.H = w, h
		}
		for _, y := range scr.Changed() {
			f.Rows = append(f.Rows, RowSpan{Y: y, S: spans(scr.Rows()[y])})
		}
		out = append(out, f)
	}
	return out, nil
}
