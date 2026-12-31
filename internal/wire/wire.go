// Package wire names what a machine and the control room tell each other.
//
// The machine calls, the control room answers. An order from the control room can only name an agent and a project. The
// words behind the names stand in a file on the machine and are never sent.
package wire

import (
	"regexp"
	"strings"
	"unicode"
)

// Limits of both sides.
const (
	MostNews   = 1 << 20   // bytes of output in one message
	MostPatch  = 400 << 10 // bytes of a change
	MostTyped  = 2000      // letters of an answer
	MostText   = 20000     // letters of a task
	MostFiles  = 300       // files in a list
	KeyPrefix  = "gy_"
	BranchRoot = "gantry/"
)

// Hello is what a machine offers.
type Hello struct {
	Boot     string    `json:"boot"` // name of the working folder; one key serves one folder at a time
	Version  string    `json:"version"`
	System   string    `json:"system"`
	Places   int       `json:"places"`
	Projects []Project `json:"projects"`
	Agents   []Agent   `json:"agents"`
	Lanes    []int64   `json:"lanes"` // lanes the machine knows
}

// Project is a repository on the machine. Its folder is not told.
type Project struct {
	Name string `json:"name"`
	Base string `json:"base"`
}

// Agent is a command the machine is willing to start. The command is not told.
type Agent struct {
	Name     string   `json:"name"`
	Say      string   `json:"say"`
	Answers  bool     `json:"answers"`
	Projects []string `json:"projects,omitempty"`
}

// Welcome is the answer to Hello.
type Welcome struct {
	Machine string `json:"machine"`
}

// Wait asks for orders. Known are those that are being worked on, which need not be sent again.
type Wait struct {
	Boot  string  `json:"boot"`
	Known []int64 `json:"known"`
}

// Kinds of orders.
const (
	Start  = "start"
	Type   = "type"
	Stop   = "stop"
	Size   = "size"
	Look   = "look" // compare the folder now
	Merge  = "merge"
	Remove = "remove"
)

// Order is one thing a machine is asked to do. The same order may arrive twice and is carried out once.
type Order struct {
	ID    int64    `json:"id"`
	Kind  string   `json:"kind"`
	Lane  int64    `json:"lane"`
	Task  int64    `json:"task,omitempty"`
	Agent string   `json:"agent,omitempty"`
	In    string   `json:"in,omitempty"` // project
	Title string   `json:"title,omitempty"`
	Text  string   `json:"text,omitempty"` // of the task, or what is typed
	Keys  []string `json:"keys,omitempty"`
	From  string   `json:"from,omitempty"` // commit to begin with, when work is handed on
	Head  string   `json:"head,omitempty"` // commit a person has looked at
	Cols  int      `json:"cols,omitempty"`
	Rows  int      `json:"rows,omitempty"`
}

// Done is the end of an order.
type Done struct {
	ID int64 `json:"id"`
	OK bool  `json:"ok"`
	// Later means that a start did not happen, for a reason that may pass.
	Later bool   `json:"later,omitempty"`
	Note  string `json:"note,omitempty"`
	Head  string `json:"head,omitempty"`
}

// File is a changed file.
type File struct {
	Path string `json:"path"`
	Add  int    `json:"add"`
	Del  int    `json:"del"`
	Kind string `json:"kind"` // new, changed, deleted
}

// Work is what stands in the folder of a lane, compared with where it began.
type Work struct {
	Base    string   `json:"base"`
	Head    string   `json:"head"`
	Files   []File   `json:"files"`
	Patch   string   `json:"patch"`
	Cut     bool     `json:"cut,omitempty"`     // the patch is too long to be shown whole
	Ignored []string `json:"ignored,omitempty"` // files Git leaves alone; they go with the folder
	Note    string   `json:"note,omitempty"`
}

// End says how a program ended.
type End struct {
	Code int    `json:"code"`
	How  string `json:"how"`  // ended, stopped, lost
	Left int    `json:"left"` // programs it had left running, which were stopped
	Note string `json:"note,omitempty"`
}

// Lane is what is new about one agent.
type Lane struct {
	ID      int64    `json:"id"`
	Branch  string   `json:"branch,omitempty"`
	Off     int64    `json:"off"`
	Skip    int64    `json:"skip,omitempty"` // bytes before Off that are left out
	Out     []byte   `json:"out,omitempty"`
	Ago     int64    `json:"ago,omitempty"` // milliseconds since the output was seen
	Cols    int      `json:"cols,omitempty"`
	Rows    int      `json:"rows,omitempty"`
	Touched []string `json:"touched,omitempty"`
	Seen    bool     `json:"seen,omitempty"` // Touched is told, also when it is empty
	Work    *Work    `json:"work,omitempty"`
	End     *End     `json:"end,omitempty"`
}

// News is one message of a machine.
type News struct {
	Boot  string `json:"boot"`
	Lanes []Lane `json:"lanes"`
	Done  []Done `json:"done"`
}

// Got is the answer: how far the output of each lane is stored, and which orders are settled.
type Got struct {
	Have  map[int64]int64 `json:"have"`
	Done  []int64         `json:"done"`
	Drop  []int64         `json:"drop"` // lanes the control room does not know any more
	Ended []int64         `json:"ended"`
}

// Names of keys that can be pressed, with what they send.
var Keys = map[string]string{"enter": "\r", "escape": "\x1b", "tab": "\t", "space": " ", "backspace": "\x7f", "up": "\x1b[A", "down": "\x1b[B", "right": "\x1b[C", "left": "\x1b[D", "interrupt": "\x03"}

var name = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

// GoodName reports whether s can be the name of an agent or a project.
func GoodName(s string) bool { return name.MatchString(s) }

var sum = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// GoodSum reports whether s is the full name of a commit.
func GoodSum(s string) bool { return sum.MatchString(s) }

// GoodBranch is stricter than Git: no branch may look like an option or hold signs with a meaning.
func GoodBranch(s string) bool {
	if s == "" || len(s) > 200 || strings.HasPrefix(s, "-") || strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") || strings.HasSuffix(s, ".") || strings.HasSuffix(s, ".lock") || strings.Contains(s, "..") || strings.Contains(s, "//") || strings.Contains(s, "@{") || strings.Contains(s, "/.") || strings.HasPrefix(s, ".") || strings.HasPrefix(s, "refs/") || s == "HEAD" {
		return false
	}
	for _, r := range s {
		if r <= ' ' || r == 0x7f || strings.ContainsRune("~^:?*[\\\"'`$;&|<>(){}!#", r) || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// Clean takes out signs that cannot be seen or that turn the direction of a text, and keeps line breaks when asked to.
func Clean(s string, most int, lines bool) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\r\n", "\n"), "")
	var b strings.Builder
	n := 0
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r':
			r = '\n'
			if !lines {
				r = ' '
			}
		case r == '\t':
			if !lines {
				r = ' '
			}
		case unicode.IsControl(r), r == 0x61c, r >= 0x200b && r <= 0x200f && r != 0x200c && r != 0x200d, r >= 0x2028 && r <= 0x202e, r >= 0x2060 && r <= 0x206f, r == 0xfeff, r >= 0xe0000 && r <= 0xe0fff:
			continue
		}
		if n++; n > most {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// Slug makes a part of a branch or folder name out of a title.
func Slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if n := b.Len(); n > 0 && b.String()[n-1] != '-' {
			b.WriteByte('-')
		}
		if b.Len() >= 40 {
			break
		}
	}
	if s = strings.Trim(b.String(), "-"); s == "" {
		return "work"
	}
	return s
}
