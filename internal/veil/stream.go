package veil

import (
	"bytes"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Stream hides secrets in output that arrives in pieces. The state is small and can be stored, so that a runner that
// starts again goes on where it was.
type Stream struct {
	Swallow bool     // the rest of a word that began like a secret is dropped
	Key     int      // lines of a private key that were dropped so far, 0 outside of one
	Line    string   // the letters of the line that has begun, whether they were shown or not
	Exact   []string `json:"-"` // values that are secret whatever they look like
}

// most bytes that are held back while a line is not finished
const mostHeld = 16 << 10

// the beginning of a word that may still become a secret
var begins = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])((?:sk|pk|rk)[-_]|gh[pousr]_|github_pat_|glpat-|gy_|akia|asia|aiza|xox[a-z]-|whsec_|eyj|[a-z0-9_.-]*(?:passwo?r?d|secret|token|api[_-]?key|access[_-]?key|private[_-]?key)s?["']?[:=]["']?)[^\s]*$`)

const (
	keyBegins = "PRIVATE KEY"
	mostKey   = 200
	mostLine  = 1000 // letters of a line that are remembered
)

// Take reads raw output and returns what may be shown and how many bytes of the input are settled. Without quiet, a
// line that has no end yet is held back, because the next bytes may complete a secret. With quiet it is shown, and a
// word at its end that begins like a secret is hidden together with all that still belongs to it.
func (s *Stream) Take(raw []byte, quiet bool) (out []byte, used int) {
	end := bytes.LastIndexByte(raw, '\n') + 1
	if quiet || len(raw)-end > mostHeld {
		end = len(raw)
		for i := 1; i < utf8.UTFMax && i <= end; i++ { // not in the middle of a letter
			if b := raw[end-i]; utf8.RuneStart(b) {
				if !utf8.FullRune(raw[end-i : end]) {
					end -= i
				}
				break
			}
		}
		end = s.wait(raw[:end])
	}
	for from := 0; from < end; {
		to := end
		if i := bytes.IndexByte(raw[from:end], '\n'); i >= 0 {
			to = from + i + 1
		}
		out = append(out, s.piece(raw[from:to])...)
		from = to
	}
	return out, end
}

// wait finds where to stop when the output pauses: before a sequence for the terminal that is not complete, and before
// letters with which a known secret value begins. Those bytes stay with the caller until more arrives.
func (s *Stream) wait(raw []byte) int {
	end := len(raw)
	if i := bytes.LastIndexByte(raw, 0x1b); i >= 0 && end-i < 4096 && open(raw[i:]) {
		end = i
	}
	from := bytes.LastIndexByte(raw[:end], '\n') + 1
	fresh, at := lettersOf(raw[from:end])
	for _, x := range s.Exact {
		if len(x) < 6 {
			continue
		}
		for n := min(len(x)-1, len(fresh)); n > 0; n-- {
			if strings.HasSuffix(fresh, x[:n]) {
				end = min(end, from+at[len(fresh)-n])
				break
			}
		}
	}
	return end
}

// open reports whether a sequence that begins with an escape still goes on.
func open(b []byte) bool {
	if len(b) < 2 {
		return true
	}
	switch b[1] {
	case '[':
		for _, c := range b[2:] {
			if c >= 0x40 && c <= 0x7e {
				return false
			}
		}
		return true
	case ']', 'P', '^', '_', 'X':
		return bytes.IndexByte(b, 7) < 0
	case '(', ')':
		return len(b) < 3
	}
	return false
}

// piece hides secrets in one line or in the part of it that is there.
func (s *Stream) piece(raw []byte) []byte {
	fresh, at := lettersOf(raw)
	whole := bytes.HasSuffix(raw, []byte("\n"))
	old := len(s.Line)
	plain := s.Line + fresh
	s.Line = ""
	if !whole {
		s.Line = plain[max(0, len(plain)-mostLine):]
	}
	if s.Key > 0 {
		s.Swallow = false
		if whole {
			s.Key++
			if strings.Contains(plain, "-----END") || s.Key > mostKey {
				s.Key = 0
			}
			return []byte("\r\n")
		}
		return nil
	}
	gone, marks := make([]bool, len(raw)), make([]bool, len(raw)+1)
	hide := func(a, b int, mark bool) {
		a, b = max(a-old, 0), b-old
		for i := a; i < b; i++ {
			gone[at[i]] = true
		}
		if a < b && mark {
			marks[at[a]] = true
		}
	}
	swallowed := old
	if s.Swallow {
		for swallowed < len(plain) && plain[swallowed] > ' ' {
			swallowed++
		}
		hide(old, swallowed, false)
		s.Swallow = swallowed == len(plain) && !whole
	}
	for _, x := range Spans(plain, s.Exact...) {
		if x[1] <= swallowed {
			continue
		}
		if x[1] == len(plain) && !whole {
			s.Swallow = true
		}
		hide(max(x[0], swallowed), x[1], x[0] >= swallowed || swallowed == old)
	}
	if i := strings.Index(plain, "-----BEGIN"); i >= 0 && strings.Contains(plain[i:], keyBegins) && !strings.Contains(plain, "-----END") {
		s.Key = 1
	}
	if !whole && !s.Swallow && s.Key == 0 {
		if m := begins.FindStringSubmatchIndex(plain); m != nil {
			a := m[2]
			if strings.ContainsAny(plain[m[2]:m[3]], ":=") { // the name may stay
				a = m[3]
			}
			hide(a, len(plain), true)
			s.Swallow = a < len(plain) || strings.HasSuffix(plain, "=")
		}
	}
	out := make([]byte, 0, len(raw))
	for i, b := range raw {
		if marks[i] {
			out = append(out, Mark...)
		}
		if !gone[i] {
			out = append(out, b)
		}
	}
	return out
}

// lettersOf takes sequences for the terminal out of a line, and tells for each byte that is left where it was.
func lettersOf(raw []byte) (string, []int) {
	out, at := make([]byte, 0, len(raw)), make([]int, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == 0x1b && i+1 < len(raw) {
			i++
			switch raw[i] {
			case '[':
				for i++; i < len(raw) && (raw[i] < 0x40 || raw[i] > 0x7e); i++ {
				}
			case ']', 'P', '^', '_', 'X':
				for i++; i < len(raw) && raw[i] != 7 && raw[i] != 0x1b; i++ {
				}
				if i+1 < len(raw) && raw[i] == 0x1b && raw[i+1] == '\\' {
					i++
				}
			case '(', ')':
				i++
			}
			continue
		}
		out, at = append(out, raw[i]), append(at, i)
	}
	return string(out), at
}
