// Package term follows the output of a program the way a terminal does and keeps what would be on the screen.
//
// Everything that leaves this package is letters, colours and a position. Sequences that would set a title, write to
// the clipboard, open a link, ask the terminal a question or load anything are read and dropped, so whoever shows a
// screen later has nothing left to clean.
package term

import (
	"strings"
	"unicode/utf8"
)

// Style of a cell. Colours: 0 is the usual one, 1 to 256 the palette, and Exact marks a colour given in full.
type Style struct {
	FG, BG uint32
	Bits   uint8
}

// Exact marks a colour as red, green and blue.
const Exact = 1 << 24

// Bits of a style.
const (
	Bold = 1 << iota
	Dim
	Italic
	Under
	Strike
	Reverse
	Hidden
)

// Cell holds one letter with its marks. The second half of a wide letter has the width zero.
type Cell struct {
	Text  string
	Style Style
	Wide  uint8 // 0 for a narrow one, 2 for a wide one, 1 for the covered half
}

// Line is one row.
type Line struct {
	Cells []Cell
	Wraps bool // the text goes on in the next row
}

type spot struct {
	x, y  int
	style Style
	lines bool
	wrap  bool
}

// Screen is a terminal without a window.
type Screen struct {
	W, H int
	rows []Line
	main []Line // kept while the second page is shown
	hist []Line
	most int
	at   spot
	kept spot
	home spot
	top  int
	end  int
	alt  bool
	hide bool
	bell int64
	gone int64 // lines that went into the history since the beginning
	drop int64 // lines the history has forgotten
	mark []bool

	state  int
	args   []byte
	quiet  int // length of a swallowed text
	rest   []byte
	last   rune
	shift  bool
	insert bool
	asked  []byte
}

// Limits of the size.
const (
	MostW = 300
	MostH = 100
)

// Fit brings a size into the allowed range.
func Fit(w, h int) (int, int) {
	return min(max(w, 20), MostW), min(max(h, 5), MostH)
}

// New makes an empty screen that remembers up to history lines above it.
func New(w, h, history int) *Screen {
	w, h = Fit(w, h)
	s := &Screen{W: w, H: h, most: history}
	s.reset()
	return s
}

func (s *Screen) reset() {
	s.rows, s.mark = make([]Line, s.H), make([]bool, s.H)
	for i := range s.rows {
		s.rows[i], s.mark[i] = s.blank(Style{}), true
	}
	s.at, s.kept, s.home, s.top, s.end, s.alt, s.hide, s.main, s.shift, s.insert = spot{}, spot{}, spot{}, 0, s.H-1, false, false, nil, false, false
}

func (s *Screen) blank(st Style) Line {
	l := Line{Cells: make([]Cell, s.W)}
	for i := range l.Cells {
		l.Cells[i] = Cell{Text: " ", Style: Style{BG: st.BG}}
	}
	return l
}

const (
	ground = iota
	escape
	csi
	osc    // ends with BEL or ST
	str    // ends with ST only
	strEsc // an escape inside of a text
	oscEsc
	charset
	other
)

// longest text that is swallowed before the end is given up
const swallow = 64 << 10

// Write reads output. It never fails and never answers.
func (s *Screen) Write(p []byte) (int, error) {
	n := len(p)
	if len(s.rest) > 0 {
		p, s.rest = append(s.rest, p...), nil
	}
	for len(p) > 0 {
		b := p[0]
		if b < 0x80 {
			s.feed(rune(b))
			p = p[1:]
			continue
		}
		if !utf8.FullRune(p) {
			s.rest = append([]byte{}, p...)
			break
		}
		r, k := utf8.DecodeRune(p)
		s.feed(r)
		p = p[k:]
	}
	return n, nil
}

func (s *Screen) feed(r rune) {
	switch r { // these work in every state
	case 0x18, 0x1a:
		s.state = ground
		return
	}
	switch s.state {
	case osc, str:
		s.quiet++
		switch {
		case r == 0x1b:
			if s.state == osc {
				s.state = oscEsc
			} else {
				s.state = strEsc
			}
		case r == 7 && s.state == osc, r == 0x9c, s.quiet > swallow:
			s.state = ground
		}
		return
	case oscEsc, strEsc:
		if r == '\\' {
			s.state = ground
			return
		}
		s.state = escape
		s.feed(r)
		return
	}
	if r == 0x1b {
		s.state = escape
		return
	}
	if r < 0x20 || r == 0x7f {
		s.control(r)
		return
	}
	switch s.state {
	case ground:
		if r >= 0x80 && r < 0xa0 {
			switch r { // the short forms of the sequences
			case 0x9b:
				s.state, s.args = csi, s.args[:0]
			case 0x9d:
				s.state, s.quiet = osc, 0
			case 0x90, 0x98, 0x9e, 0x9f:
				s.state, s.quiet = str, 0
			}
			return
		}
		s.put(r)
	case escape:
		s.escaped(r)
	case charset:
		s.state = ground
		s.at.lines = r == '0'
	case other:
		s.state = ground
	case csi:
		if r >= 0x40 && r <= 0x7e {
			s.state = ground
			s.command(byte(r))
			return
		}
		if r > 0x7e || len(s.args) > 200 {
			s.state = ground
			return
		}
		s.args = append(s.args, byte(r))
	}
}

func (s *Screen) control(r rune) {
	switch r {
	case 7:
		s.bell++
	case 8:
		s.at.wrap = false
		s.at.x = max(0, s.at.x-1)
	case 9:
		s.at.x = min(s.W-1, (s.at.x/8+1)*8)
	case 10, 11, 12:
		s.down()
	case 13:
		s.at.x, s.at.wrap = 0, false
	case 14:
		s.shift = true
	case 15:
		s.shift = false
	}
}

func (s *Screen) escaped(r rune) {
	s.state = ground
	switch r {
	case '[':
		s.state, s.args = csi, s.args[:0]
	case ']':
		s.state, s.quiet = osc, 0
	case 'P', 'X', '^', '_', 'k':
		s.state, s.quiet = str, 0
	case '(':
		s.state = charset
	case ')', '*', '+', '-', '.', '/', '#', '%', ' ':
		s.state = other
	case '7':
		s.kept = s.at
	case '8':
		s.back(s.kept)
	case 'D':
		s.down()
	case 'E':
		s.at.x = 0
		s.down()
	case 'M':
		s.at.wrap = false
		if s.at.y == s.top {
			s.scroll(s.top, s.end, -1)
		} else {
			s.at.y = max(0, s.at.y-1)
		}
	case 'c':
		s.reset()
	}
}

func (s *Screen) back(p spot) {
	s.at = p
	s.at.x, s.at.y = min(p.x, s.W-1), min(p.y, s.H-1)
}

func (s *Screen) down() {
	s.at.wrap = false
	if s.at.y == s.end {
		s.scroll(s.top, s.end, 1)
	} else if s.at.y < s.H-1 {
		s.at.y++
	}
}

// scroll moves the rows from top to end up by n, or down when n is negative.
func (s *Screen) scroll(top, end, n int) {
	size := end - top + 1
	if n == 0 || size < 1 {
		return
	}
	n = min(max(n, -size), size)
	if n > 0 {
		if top == 0 && !s.alt {
			for _, l := range s.rows[:n] {
				s.keep(l)
			}
		}
		copy(s.rows[top:end+1], s.rows[top+n:end+1])
		for i := end - n + 1; i <= end; i++ {
			s.rows[i] = s.blank(s.at.style)
		}
	} else {
		copy(s.rows[top-n:end+1], s.rows[top:end+1+n])
		for i := top; i < top-n; i++ {
			s.rows[i] = s.blank(s.at.style)
		}
	}
	for i := top; i <= end; i++ {
		s.mark[i] = true
	}
}

func (s *Screen) keep(l Line) {
	s.gone++
	if s.most == 0 {
		s.drop++
		return
	}
	s.hist = append(s.hist, l)
	if len(s.hist) > s.most+s.most/4 {
		cut := len(s.hist) - s.most
		s.hist = append([]Line{}, s.hist[cut:]...)
		s.drop += int64(cut)
	}
}

var drawing = map[rune]rune{'j': '┘', 'k': '┐', 'l': '┌', 'm': '└', 'n': '┼', 'q': '─', 't': '├', 'u': '┤', 'v': '┴', 'w': '┬', 'x': '│', 'a': '▒', '`': '◆', 'f': '°', 'g': '±', '~': '·', 'o': '⎺', 's': '⎽', 'y': '≤', 'z': '≥', '{': 'π', '|': '≠', '}': '£', '.': '▼', ',': '◀', '+': '▶', '-': '▲', 'h': '█', '0': '█'}

func (s *Screen) put(r rune) {
	if s.at.lines {
		if d, ok := drawing[r]; ok {
			r = d
		}
	}
	w := Width(r)
	if w < 0 {
		return // a sign that cannot be seen or that turns the direction of the text
	}
	if w == 0 { // a mark belongs to the letter before it
		x := s.at.x - 1
		if s.at.wrap {
			x = s.at.x
		}
		if x < 0 {
			return
		}
		c := &s.rows[s.at.y].Cells[x]
		if c.Wide == 1 && x > 0 {
			c = &s.rows[s.at.y].Cells[x-1]
		}
		if len(c.Text) < 32 {
			c.Text += string(r)
			s.mark[s.at.y] = true
		}
		return
	}
	if s.at.wrap || s.at.x+w > s.W {
		s.rows[s.at.y].Wraps = true
		s.at.x = 0
		s.down()
	}
	if s.insert {
		s.chars(w)
	}
	l := s.rows[s.at.y].Cells
	s.split(s.at.x)
	s.split(s.at.x + w)
	l[s.at.x] = Cell{Text: string(r), Style: s.at.style}
	if w == 2 {
		l[s.at.x].Wide = 2
		l[s.at.x+1] = Cell{Style: s.at.style, Wide: 1}
	}
	s.mark[s.at.y], s.last = true, r
	s.at.x += w
	if s.at.x >= s.W {
		s.at.x, s.at.wrap = s.W-1, true
	}
}

// split makes sure that a cut before column x does not leave half of a wide letter.
func (s *Screen) split(x int) {
	l := s.rows[s.at.y].Cells
	if x > 0 && x < s.W && l[x].Wide == 1 {
		l[x-1].Text, l[x-1].Wide = " ", 0
		l[x].Text, l[x].Wide = " ", 0
	}
}

// chars moves the rest of the row by n columns to the right, or to the left when n is negative.
func (s *Screen) chars(n int) {
	l, x := s.rows[s.at.y].Cells, s.at.x
	n = min(max(n, x-s.W), s.W-x)
	s.split(x)
	if n > 0 {
		copy(l[x+n:], l[x:s.W-n])
		s.fill(l[x : x+n])
	} else {
		s.split(x - n)
		copy(l[x:], l[x-n:])
		s.fill(l[s.W+n:])
	}
	if last := &l[s.W-1]; last.Wide == 2 {
		last.Text, last.Wide = " ", 0
	}
	s.mark[s.at.y] = true
}

func (s *Screen) erase(y, from, to int) {
	l := s.rows[y].Cells
	from, to = max(from, 0), min(to, s.W)
	if from >= to {
		return
	}
	if l[from].Wide == 1 && from > 0 {
		l[from-1].Text, l[from-1].Wide = " ", 0
	}
	if to < s.W && l[to].Wide == 1 {
		l[to].Text, l[to].Wide = " ", 0
	}
	s.fill(l[from:to])
	if to == s.W {
		s.rows[y].Wraps = false
	}
	s.mark[y] = true
}

func (s *Screen) fill(l []Cell) {
	for i := range l {
		l[i] = Cell{Text: " ", Style: Style{BG: s.at.style.BG}}
	}
}

// numbers reads the arguments of a sequence. Missing ones are -1.
func (s *Screen) numbers() (sign byte, ns []int, tail byte) {
	a := s.args
	if len(a) > 0 && a[0] >= '<' && a[0] <= '?' {
		sign, a = a[0], a[1:]
	}
	if len(a) > 0 && a[len(a)-1] >= 0x20 && a[len(a)-1] < '0' {
		tail, a = a[len(a)-1], a[:len(a)-1]
	}
	n := -1
	for _, b := range a {
		switch {
		case b >= '0' && b <= '9':
			n = min(max(n, 0)*10+int(b-'0'), 99999)
		case b == ';' || b == ':':
			ns = append(ns, n)
			n = -1
		}
	}
	return sign, append(ns, n), tail
}

func (s *Screen) command(end byte) {
	sign, ns, tail := s.numbers()
	arg := func(i, usual int) int {
		if i >= len(ns) || ns[i] < 0 {
			return usual
		}
		return ns[i]
	}
	one := func(i int) int { return max(1, arg(i, 1)) }
	if tail != 0 { // the shape of the cursor and the like
		if tail == '!' && end == 'p' {
			s.at.style, s.top, s.end, s.hide, s.insert = Style{}, 0, s.H-1, false, false
		}
		return
	}
	if sign != 0 {
		if sign == '?' && (end == 'h' || end == 'l') {
			for i := range ns {
				s.mode(arg(i, 0), end == 'h')
			}
		}
		if sign != '?' || end != 'J' && end != 'K' {
			return
		}
	}
	if end != 'm' && end != 'b' {
		s.at.wrap = false
	}
	low, high := 0, s.H-1
	if s.at.y >= s.top && s.at.y <= s.end {
		low, high = s.top, s.end
	}
	switch end {
	case 'A':
		s.at.y = max(low, s.at.y-one(0))
	case 'B', 'e':
		s.at.y = min(high, s.at.y+one(0))
	case 'C', 'a':
		s.at.x = min(s.W-1, s.at.x+one(0))
	case 'D':
		s.at.x = max(0, s.at.x-one(0))
	case 'E':
		s.at.x, s.at.y = 0, min(high, s.at.y+one(0))
	case 'F':
		s.at.x, s.at.y = 0, max(low, s.at.y-one(0))
	case 'G', '`':
		s.at.x = min(s.W, one(0)) - 1
	case 'd':
		s.at.y = min(s.H, one(0)) - 1
	case 'H', 'f':
		s.at.y, s.at.x = min(s.H, one(0))-1, min(s.W, one(1))-1
	case 'I':
		for range min(one(0), 40) {
			s.control(9)
		}
	case 'Z':
		for range min(one(0), 40) {
			s.at.x = max(0, (s.at.x-1)/8*8)
		}
	case 'J':
		switch arg(0, 0) {
		case 0:
			s.erase(s.at.y, s.at.x, s.W)
			for y := s.at.y + 1; y < s.H; y++ {
				s.erase(y, 0, s.W)
			}
		case 1:
			for y := range s.at.y {
				s.erase(y, 0, s.W)
			}
			s.erase(s.at.y, 0, s.at.x+1)
		case 2:
			for y := range s.H {
				s.erase(y, 0, s.W)
			}
		}
	case 'K':
		switch arg(0, 0) {
		case 0:
			s.erase(s.at.y, s.at.x, s.W)
		case 1:
			s.erase(s.at.y, 0, s.at.x+1)
		case 2:
			s.erase(s.at.y, 0, s.W)
		}
	case 'X':
		s.erase(s.at.y, s.at.x, s.at.x+one(0))
	case '@':
		s.chars(one(0))
	case 'P':
		s.chars(-one(0))
	case 'L', 'M':
		if s.at.y >= s.top && s.at.y <= s.end {
			n := one(0)
			if end == 'L' {
				n = -n
			}
			top := s.top
			if keep := s.alt; !keep && s.at.y == 0 && n > 0 { // lines that are taken out do not belong to the history
				s.alt = true
				s.scroll(s.at.y, s.end, n)
				s.alt = keep
			} else {
				s.scroll(s.at.y, s.end, n)
			}
			s.top, s.at.x = top, 0
		}
	case 'S':
		s.scroll(s.top, s.end, one(0))
	case 'T':
		if len(ns) < 2 {
			s.scroll(s.top, s.end, -one(0))
		}
	case 'r':
		t, e := one(0)-1, min(s.H, max(1, arg(1, s.H)))-1
		if t < e {
			s.top, s.end, s.at.x, s.at.y = t, e, 0, 0
		}
	case 's':
		s.kept = s.at
	case 'u':
		s.back(s.kept)
	case 'b':
		if s.last != 0 {
			for range min(one(0), s.W) {
				s.put(s.last)
			}
		}
	case 'h', 'l':
		if arg(0, 0) == 4 {
			s.insert = end == 'h'
		}
	case 'n', 'c':
		if len(s.asked) < 32 && (end == 'c' && arg(0, 0) == 0 || end == 'n' && (arg(0, 0) == 5 || arg(0, 0) == 6)) {
			s.asked = append(s.asked, map[int]byte{0: 'c', 5: 's', 6: 'p'}[arg(0, 0)])
		}
	case 'm':
		s.colour(ns)
	}
}

// Asked returns harmless questions of the program since the last call: p for the place of the cursor, s for a sign of
// life, c for the kind of terminal. Only the computer on which the program runs answers them, with numbers.
func (s *Screen) Asked() []byte { a := s.asked; s.asked = nil; return a }

func (s *Screen) mode(n int, on bool) {
	switch n {
	case 25:
		s.hide = !on
	case 47, 1047, 1049:
		if on == s.alt {
			return
		}
		if on {
			if n == 1049 {
				s.home = s.at
			}
			s.main, s.alt = s.rows, true
			s.rows = make([]Line, s.H)
			for i := range s.rows {
				s.rows[i] = s.blank(Style{})
			}
		} else {
			s.rows, s.main, s.alt = s.main, nil, false
			if n == 1049 {
				s.back(s.home)
			}
		}
		s.top, s.end = 0, s.H-1
		for i := range s.mark {
			s.mark[i] = true
		}
	}
}

func (s *Screen) colour(ns []int) {
	st := &s.at.style
	for i := 0; i < len(ns); i++ {
		n := max(0, ns[i])
		switch {
		case n == 0:
			*st = Style{}
		case n == 1:
			st.Bits |= Bold
		case n == 2:
			st.Bits |= Dim
		case n == 3:
			st.Bits |= Italic
		case n == 4 || n == 21:
			st.Bits |= Under
		case n == 7:
			st.Bits |= Reverse
		case n == 8:
			st.Bits |= Hidden
		case n == 9:
			st.Bits |= Strike
		case n == 22:
			st.Bits &^= Bold | Dim
		case n == 23:
			st.Bits &^= Italic
		case n == 24:
			st.Bits &^= Under
		case n == 27:
			st.Bits &^= Reverse
		case n == 28:
			st.Bits &^= Hidden
		case n == 29:
			st.Bits &^= Strike
		case n >= 30 && n <= 37:
			st.FG = uint32(n - 29)
		case n == 39:
			st.FG = 0
		case n >= 40 && n <= 47:
			st.BG = uint32(n - 39)
		case n == 49:
			st.BG = 0
		case n >= 90 && n <= 97:
			st.FG = uint32(n - 81)
		case n >= 100 && n <= 107:
			st.BG = uint32(n - 91)
		case n == 38 || n == 48 || n == 58:
			var c uint32
			if i+2 < len(ns) && ns[i+1] == 5 {
				c = uint32(min(max(ns[i+2], 0), 255)) + 1
				i += 2
			} else if i+4 < len(ns) && ns[i+1] == 2 {
				k := i + 2
				if i+5 < len(ns) && ns[k] == -1 { // the form with colons has an empty place
					k++
				}
				c = Exact
				for _, v := range ns[k : k+3] {
					c = c&Exact | (c&0xffff)<<8 | uint32(min(max(v, 0), 255))
				}
				i = k + 2
			} else {
				return
			}
			switch n {
			case 38:
				st.FG = c
			case 48:
				st.BG = c
			}
		}
	}
}

// Resize changes the size. Rows that no longer fit above go into the history.
func (s *Screen) Resize(w, h int) {
	w, h = Fit(w, h)
	if w == s.W && h == s.H {
		return
	}
	fit := func(rows []Line, own bool) []Line {
		for len(rows) > h {
			if last := len(rows) - 1; own && s.at.y < last && blankLine(rows[last]) {
				rows = rows[:last]
				continue
			}
			if !own || !s.alt {
				s.keep(rows[0])
			}
			rows = rows[1:]
			if own {
				s.at.y = max(0, s.at.y-1)
			}
		}
		out := make([]Line, 0, h)
		for _, l := range rows {
			c := make([]Cell, w)
			for i := range c {
				if i < len(l.Cells) {
					c[i] = l.Cells[i]
				} else {
					c[i] = Cell{Text: " "}
				}
			}
			if c[w-1].Wide == 2 {
				c[w-1] = Cell{Text: " ", Style: c[w-1].Style}
			}
			out = append(out, Line{Cells: c, Wraps: l.Wraps && w == s.W})
		}
		return out
	}
	rows := fit(s.rows, true)
	var main []Line
	if s.main != nil {
		main = fit(s.main, false)
	}
	s.W, s.H = w, h
	for len(rows) < h {
		rows = append(rows, s.blank(Style{}))
	}
	for main != nil && len(main) < h {
		main = append(main, s.blank(Style{}))
	}
	s.rows, s.main, s.top, s.end, s.mark = rows, main, 0, h-1, make([]bool, h)
	for i := range s.mark {
		s.mark[i] = true
	}
	s.at.x, s.at.y, s.at.wrap = min(s.at.x, w-1), min(s.at.y, h-1), false
}

func blankLine(l Line) bool { return strings.TrimSpace(l.Text()) == "" }

// Text is the row without colours.
func (l Line) Text() string {
	var b strings.Builder
	for _, c := range l.Cells {
		b.WriteString(c.Text)
	}
	return strings.TrimRight(b.String(), " ")
}

// Cursor is the place of the cursor, and whether it is shown.
func (s *Screen) Cursor() (x, y int, shown bool) { return s.at.x, s.at.y, !s.hide }

// Bells counts how often the program has rung.
func (s *Screen) Bells() int64 { return s.bell }

// Rows are the rows now on the screen.
func (s *Screen) Rows() []Line { return s.rows }

// Past returns the lines above the screen, and the number of the first one since the beginning.
func (s *Screen) Past() ([]Line, int64) { return s.hist, s.drop }

// Changed returns the rows that are different since the last call.
func (s *Screen) Changed() []int {
	out := []int{}
	for i, m := range s.mark {
		if m {
			out = append(out, i)
			s.mark[i] = false
		}
	}
	return out
}

// Tail is the text of the last n rows that are not empty, the newest at the end.
func (s *Screen) Tail(n int) []string {
	out := []string{}
	for i := len(s.rows) - 1; i >= 0 && len(out) < n; i-- {
		if t := s.rows[i].Text(); strings.TrimSpace(t) != "" {
			out = append(out, t)
		}
	}
	for i := len(s.hist) - 1; i >= 0 && len(out) < n && !s.alt; i-- {
		if t := s.hist[i].Text(); strings.TrimSpace(t) != "" {
			out = append(out, t)
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// Text is everything that is known, the history and the screen, with wrapped rows put together.
func (s *Screen) Text() string {
	var b strings.Builder
	put := func(ls []Line) {
		for _, l := range ls {
			b.WriteString(l.Text())
			if !l.Wraps {
				b.WriteByte('\n')
			}
		}
	}
	put(s.hist)
	if s.alt {
		put(s.main)
	}
	put(s.rows)
	return strings.TrimRight(b.String(), "\n ") + "\n"
}

// Plain takes all sequences out of a piece of output.
func Plain(p []byte) string {
	s := &Screen{W: MostW, H: 5}
	var b strings.Builder
	for _, r := range string(p) {
		if s.state == ground && r != 0x1b && !(r >= 0x80 && r < 0xa0) {
			if r == '\n' || r == '\t' || Width(r) >= 0 {
				b.WriteRune(r)
			}
			continue
		}
		if s.state == csi && r >= 0x40 && r <= 0x7e { // nothing is carried out
			s.state = ground
			continue
		}
		if s.state == ground {
			switch r {
			case 0x9b, 0x9d, 0x90, 0x98, 0x9e, 0x9f, 0x1b:
			default:
				continue
			}
		}
		s.plain(r)
	}
	return b.String()
}

func (s *Screen) plain(r rune) {
	if s.state == escape {
		switch r { // only those that open something longer
		case '[', ']', 'P', 'X', '^', '_', 'k', '(', ')', '*', '+', '-', '.', '/', '#', '%', ' ':
		default:
			s.state = ground
			return
		}
	}
	s.feed(r)
}
