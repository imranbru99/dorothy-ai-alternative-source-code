// Package veil hides what looks like a secret. It runs on the machine of the agents before anything is sent, and once
// more on the server for texts that people write.
//
// It works with fixed forms, with the values of variables that are secret by name, and with the measure of disorder in
// a word. It cannot find every secret.
package veil

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strings"
)

// Mark stands in place of a secret.
const Mark = "[hidden]"

var forms = []*regexp.Regexp{
	regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|\z)`),
	regexp.MustCompile(`\b(?:sk|pk|rk)[-_](?:[A-Za-z0-9]+[-_])*[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|glpat-[A-Za-z0-9_-]{16,}|gy_[0-9a-f]{40,})`),
	regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}`),
	regexp.MustCompile(`\bxox[abeprs]-[0-9A-Za-z-]{10,}`),
	regexp.MustCompile(`\bwhsec_[0-9A-Za-z]{16,}`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*`),
	regexp.MustCompile(`https://hooks\.slack\.com/services/[A-Za-z0-9/]+`),
}

// the part in the second group goes
var named = []*regexp.Regexp{
	regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^\s/:@"'<>]*:)([^\s/@"'<>]+)(@)`),
	regexp.MustCompile(`(?i)(\bauthorization["']?\s*[:=]\s*["']?(?:bearer|basic|token)\s+)([^\s"',;]{6,})()`),
	regexp.MustCompile(`(?i)(\bbearer\s+)([a-z0-9._~+/-]{16,}=*)()`),
	regexp.MustCompile(`(?i)((?:^|[^a-z])[a-z0-9_.-]*(?:passwo?r?d|passwd|passphrase|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|client[_-]?secret|credential)s?["']?\s*(?::=|=>|[:=])\s*")((?:[^"\\\n]|\\.){4,})(")`),
	regexp.MustCompile(`(?i)((?:^|[^a-z])[a-z0-9_.-]*(?:passwo?r?d|passwd|passphrase|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|client[_-]?secret|credential)s?["']?\s*(?::=|=>|[:=])\s*')((?:[^'\\\n]|\\.){4,})(')`),
	regexp.MustCompile(`(?im)(^\s*(?:export\s+)?[A-Z0-9_]*(?:PASSWORD|PASSWD|PASS|SECRET|TOKEN|API_?KEY|ACCESS_KEY|PRIVATE_KEY|CREDENTIALS?)[A-Z0-9_]*\s*=\s*)([^\s"'#$(]{4,})([ \t\r]*(?:$|[#;]))`),
}

var word = regexp.MustCompile(`[A-Za-z0-9+/_=-]{24,}`)

// Spans finds the parts of a text that look like a secret, in their order and without overlaps.
func Spans(s string, exact ...string) [][2]int {
	out := [][2]int{}
	for _, f := range forms {
		for _, m := range f.FindAllStringIndex(s, -1) {
			out = append(out, [2]int{m[0], m[1]})
		}
	}
	for _, f := range named {
		for _, m := range f.FindAllStringSubmatchIndex(s, -1) {
			if v := s[m[4]:m[5]]; !strings.Contains(v, Mark) && !harmless(v) {
				out = append(out, [2]int{m[4], m[5]})
			}
		}
	}
	for _, m := range word.FindAllStringIndex(s, -1) {
		if random(s[m[0]:m[1]]) {
			out = append(out, [2]int{m[0], m[1]})
		}
	}
	for _, x := range exact {
		for from := 0; len(x) >= 6; {
			i := strings.Index(s[from:], x)
			if i < 0 {
				break
			}
			out = append(out, [2]int{from + i, from + i + len(x)})
			from += i + len(x)
		}
	}
	slices.SortFunc(out, func(a, b [2]int) int { return cmp.Or(a[0]-b[0], b[1]-a[1]) })
	all := out[:0]
	for _, x := range out {
		if n := len(all); n > 0 && x[0] < all[n-1][1] {
			all[n-1][1] = max(all[n-1][1], x[1])
			continue
		}
		all = append(all, x)
	}
	return all
}

// Text returns a text with secrets replaced, and how many there were.
func Text(s string) (string, int) {
	sp := Spans(s)
	if len(sp) == 0 {
		return s, 0
	}
	var b strings.Builder
	at := 0
	for _, x := range sp {
		b.WriteString(s[at:x[0]] + Mark)
		at = x[1]
	}
	return b.String() + s[at:], len(sp)
}

func harmless(v string) bool {
	switch strings.ToLower(v) {
	case "true", "false", "null", "none", "string", "required", "optional", "password", "secret", "token", "changeme", "example", "undefined":
		return true
	}
	return strings.HasPrefix(v, "$") || strings.HasPrefix(v, "<") || strings.HasPrefix(v, "{{") || strings.Trim(v, "*.x…") == ""
}

// random reports long words of mixed signs without a pattern. Fingerprints of
// files and commits (only hexadecimal) and paths stay.
func random(w string) bool {
	var low, up, dig, slash int
	count := map[rune]int{}
	for _, r := range w {
		count[r]++
		switch {
		case r >= 'a' && r <= 'z':
			low++
		case r >= 'A' && r <= 'Z':
			up++
		case r >= '0' && r <= '9':
			dig++
		case r == '/':
			slash++
		}
	}
	if low < 4 || up < 4 || dig < 3 || slash > len(w)/16 {
		return false
	}
	h := 0.0
	for _, c := range count {
		p := float64(c) / float64(len(w))
		h -= p * math.Log2(p)
	}
	return h > 4
}
