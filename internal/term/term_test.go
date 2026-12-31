package term

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

func show(s *Screen) string {
	out := []string{}
	for _, l := range s.Rows() {
		out = append(out, l.Text())
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

func TestScreens(t *testing.T) {
	for name, c := range map[string][2]string{
		"lines":            {"one\r\ntwo", "one\ntwo"},
		"progress":         {"10%\r100%", "100%"},
		"erase":            {"wrong word\r\x1b[Kright", "right"},
		"move":             {"\x1b[3;5Hx\x1b[1;1Hy\x1b[2Bz", "y\n\n z  x"},
		"wrap":             {strings.Repeat("a", 20) + "b", strings.Repeat("a", 20) + "\nb"},
		"wide wraps whole": {strings.Repeat("a", 19) + "漢", strings.Repeat("a", 19) + "\n漢"},
		"half a letter":    {"漢字\x1b[1;2Hx", " x字"},
		"mark":             {"e\u0301a", "e\u0301a"},
		"insert":           {"abc\x1b[1;2H\x1b[2@", "a  bc"},
		"delete":           {"abcdef\x1b[1;2H\x1b[2P", "adef"},
		"insert line":      {"a\r\nb\x1b[1;1H\x1b[L", "\na\nb"},
		"delete line":      {"a\r\nb\r\nc\x1b[1;1H\x1b[M", "b\nc"},
		"region":           {"1\r\n2\r\n3\r\n4\r\n5\x1b[2;4r\x1b[4;1H\nx", "1\n3\n4\nx\n5"},
		"back index":       {"a\r\nb\x1b[1;1H\x1bMtop", "top\na\nb"},
		"second page":      {"main\x1b[?1049hother\x1b[?1049l+", "main+"},
		"drawing":          {"\x1b(0lqk\x1b(B x", "┌─┐ x"},
		"repeat":           {"-\x1b[4b", "-----"},
		"tab":              {"a\tb", "a       b"},
		"saved":            {"ab\x1b7cd\x1b8X", "abXd"},
		"reset":            {"junk\x1bcnew", "new"},
	} {
		s := New(20, 5, 100)
		_, _ = s.Write([]byte(c[0]))
		if got := show(s); got != c[1] {
			t.Errorf("%s: %q, want %q", name, got, c[1])
		}
	}
}

// Nothing that acts on the terminal of a reader gets through, whichever way it is written or cut off.
func TestActingSequencesAreDropped(t *testing.T) {
	for _, evil := range []string{
		"\x1b]0;BAD title\x07", "\x1b]2;BAD\x1b\\", "\x1b]52;c;QkFE\x07", "\x1b]52;c;?\x07", "\x1b]8;;http://bad.test\x07", "\x1b]1337;File=name=BAD:QkFE\x07", "\x1b]50;BAD\x07",
		"\x1bP$qBAD\x1b\\", "\x1bP+q424144\x1b\\", "\x1b_GBAD\x1b\\", "\x1b^BAD\x1b\\", "\x1bXBAD\x1b\\", "\x1bkBAD\x1b\\", "\u009d0;BAD\u009c", "\u0090BAD\u009c",
		"\x1b[21t", "\x1b[>c", "\x1b[=c", "\x1b[?6n", "\x1b[14t", "\x05", "\x1bZ", "\u202e", "\u2066", "\u200b", "\ufeff", "\x1b[8;500;500t", "\x1b[?1000h", "\x1b[?2004h", "\x1b[5i", "\x1b[>4;1m",
	} {
		s := New(40, 5, 100)
		_, _ = s.Write([]byte("a" + evil + "b"))
		if got := s.Text(); got != "ab\n" {
			t.Errorf("%q leaves %q", evil, got)
		}
		if a := s.Asked(); len(a) > 0 {
			t.Errorf("%q asks %q", evil, a)
		}
	}
	s := New(40, 5, 100)
	_, _ = s.Write([]byte("\x1b]0;never ends " + strings.Repeat("x", 2*swallow) + "\r\nstill here"))
	if !strings.Contains(s.Text(), "still here") {
		t.Error("a text without an end swallows everything")
	}
	_, _ = s.Write([]byte("\x1b[6n\x1b[5n\x1b[c"))
	if a := string(s.Asked()); a != "psc" {
		t.Errorf("asked %q", a)
	}
}

func TestHistory(t *testing.T) {
	s := New(20, 5, 100)
	for i := range 1000 {
		_, _ = fmt.Fprintf(s, "line %d\r\n", i)
	}
	h, first := s.Past()
	if n := first + int64(len(h)); n != 996 || h[len(h)-1].Text() != "line 995" || h[0].Text() != fmt.Sprintf("line %d", first) || len(h) > 126 {
		t.Error(n, len(h), first)
	}
	if tail := s.Tail(6); len(tail) != 6 || tail[5] != "line 999" || tail[0] != "line 994" {
		t.Error(tail)
	}
	_, _ = s.Write([]byte("\x1b[?1049h" + strings.Repeat("x\r\n", 50)))
	if _, f := s.Past(); f != first {
		t.Error("the second page went into the history")
	}
}

func TestColours(t *testing.T) {
	s := New(20, 5, 0)
	_, _ = s.Write([]byte("\x1b[1;31;42ma\x1b[38;5;200mb\x1b[38;2;1;2;3mc\x1b[38:2::4:5:6md\x1b[0;91me\x1b[mf"))
	want := []Style{{FG: 2, BG: 3, Bits: Bold}, {FG: 201, BG: 3, Bits: Bold}, {FG: Exact | 0x010203, BG: 3, Bits: Bold}, {FG: Exact | 0x040506, BG: 3, Bits: Bold}, {FG: 10}, {}}
	for i, w := range want {
		if got := s.Rows()[0].Cells[i].Style; got != w {
			t.Errorf("%d: %+v want %+v", i, got, w)
		}
	}
}

// Cut anywhere, a text gives the same screen. Random sequences and sizes never leave half of a wide letter behind.
func TestPiecesAndNoise(t *testing.T) {
	bits := []string{"漢", "字", "a", "é", "e\u0301", "\u0301", "\x1b[", "\x1b]", "\x07", "\x1b\\", ";", "5", "12", "H", "K", "J", "m", "P", "@", "L", "M", "X", "r", "\r\n", "\n", "\b", "\t", "\x1b[?1049h", "\x1b[?1049l", "\x1b7", "\x1b8", "\x1bM", "S", "T", "b", "ש", "👍", "\x1b[4h", "\x1b[4l", "\xff", "\x1b(0", "\x1b(B", "\x18"}
	r := rand.New(rand.NewSource(5))
	for round := range 3000 {
		var b strings.Builder
		for range 60 {
			b.WriteString(bits[r.Intn(len(bits))])
		}
		text := b.String()
		one, two := New(20, 6, 50), New(20, 6, 50)
		_, _ = one.Write([]byte(text))
		for raw := []byte(text); len(raw) > 0; {
			n := 1 + r.Intn(min(len(raw), 5))
			_, _ = two.Write(raw[:n])
			raw = raw[n:]
		}
		if one.Text() != two.Text() {
			t.Fatalf("%d: cut into pieces %q\n%q\n%q", round, text, one.Text(), two.Text())
		}
		for range 3 {
			two.Resize(5+r.Intn(60), 1+r.Intn(20))
			_, _ = two.Write([]byte(text))
			for _, l := range append(two.Rows(), two.hist...) {
				for i, c := range l.Cells {
					if c.Wide == 2 && (i+1 >= len(l.Cells) || l.Cells[i+1].Wide != 1) || c.Wide == 1 && (i == 0 || l.Cells[i-1].Wide != 2) {
						t.Fatalf("%d: half a letter at %d in %q after %q", round, i, l.Text(), text)
					}
				}
			}
		}
	}
}

func TestPlain(t *testing.T) {
	in := "a\x1b[31mb\x1b]0;title\x07c\x1b[2J\x1b(0d\x1bMe\x1b]52;c;x\x1b\\f\u202eg\n漢\u009d1;x\u009ch\x1bci"
	if got := Plain([]byte(in)); got != "abcdefg\n漢hi" {
		t.Errorf("%q", got)
	}
}
