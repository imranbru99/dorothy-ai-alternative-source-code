package veil

import (
	"math/rand"
	"strings"
	"testing"
)

func feed(s *Stream, raw string, cut func(left int) (int, bool)) string {
	out, held := "", []byte{}
	for len(raw) > 0 {
		n, quiet := cut(len(raw))
		held, raw = append(held, raw[:n]...), raw[n:]
		o, used := s.Take(held, quiet)
		out += string(o)
		held = append([]byte{}, held[used:]...)
	}
	o, _ := s.Take(held, true)
	return out + string(o)
}

// Whatever the pieces are, and wherever the program falls silent, no part of a secret longer than its first letters is shown.
func TestSecretsInPieces(t *testing.T) {
	gh := "gh" + "p_" + "Abcdefghijklmnopqrstuvwx1234"
	text := "start\r\n\x1b[32mtoken:\x1b[0m " + gh + " end\r\nexport API_KEY=\x1b[1mtide22wave\x1b[0m\r\nüber ok\r\n-----BEGIN PRIVATE KEY-----\r\nMIIabcdef\r\nMIIghijkl\r\n-----END PRIVATE KEY-----\r\nmy own value: garden-gate-9 here\r\nlast 漢字"
	r := rand.New(rand.NewSource(3))
	for range 4000 {
		out := feed(&Stream{Exact: []string{"garden-gate-9"}}, text, func(left int) (int, bool) { return 1 + r.Intn(min(left, 40)), r.Intn(3) == 0 })
		for _, bad := range []string{"abcdefghijkl", "mnopq", "uvwx1234", "ide22wave", "MIIabcd", "MIIghi", "garden"} {
			if strings.Contains(out, bad) {
				t.Fatalf("%q in %q", bad, out)
			}
		}
		for _, good := range []string{"start", " end", "\x1b[32m", "API_KEY=", "über ok", "my own value: ", " here", "last 漢字"} {
			if !strings.Contains(out, good) {
				t.Fatalf("%q is missing in %q", good, out)
			}
		}
	}
	out := feed(&Stream{Exact: []string{"garden-gate-9"}}, text, func(left int) (int, bool) { return left, false })
	if strings.Contains(out, "garden-gate") || strings.Count(out, Mark) != 4 {
		t.Fatalf("%q", out)
	}
}

func TestOrdinaryOutputIsTheSame(t *testing.T) {
	text := "\x1b[2J\x1b[1;1Hbuild 14%\r\x1b[Kbuild 15%\r\nthe secret of a good table: sort it\r\nskip-me sk risk\r\n漢字 \x1b]0;title\x07x\r\n> "
	r := rand.New(rand.NewSource(4))
	for range 2000 {
		if out := feed(&Stream{}, text, func(left int) (int, bool) { return 1 + r.Intn(min(left, 9)), r.Intn(4) == 0 }); out != text {
			t.Fatalf("%q\n%q", out, text)
		}
	}
}
