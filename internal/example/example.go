// Package example holds small programs that behave in a terminal like coding agents do: they read a task, look at
// files, say what they are doing, ask before they write, and change files of the folder they run in.
//
// They follow fixed rules and use no language model. They are for the demo and for trying out a new machine. What they
// say about tokens and cost is made up, and they say so.
package example

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Names of the examples with what they do.
var Names = map[string]string{
	"tidy":    "Takes blanks from the ends of lines in text files and asks before it writes",
	"links":   "Checks that links between Markdown files lead somewhere and writes a report",
	"times":   "Reads every timetable in CSV files and fails when a time runs backwards",
	"index":   "Writes a list of all documents with their headings",
	"patient": "Says one sentence and then nothing for a long time",
}

type run struct {
	out  io.Writer
	in   *bufio.Reader
	pace time.Duration
	read int
	dir  string
}

func (r *run) at(p string) string { return filepath.Join(r.dir, p) }

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func (r *run) say(f string, a ...any) { fmt.Fprintf(r.out, f+"\n", a...) }

func (r *run) step(f string, a ...any) {
	r.say("\x1b[36m●\x1b[0m "+f, a...)
	r.rest(5)
}

func (r *run) rest(n int) { time.Sleep(time.Duration(n) * r.pace) }

// ask waits for an answer.
func (r *run) ask(q string) string {
	fmt.Fprintf(r.out, "\x1b[33m?\x1b[0m %s [y/n] ", q)
	l, _ := r.in.ReadString('\n')
	return strings.ToLower(strings.TrimSpace(l))
}

func (r *run) work(what string, n int) {
	for i := 1; i <= n; i++ {
		fmt.Fprintf(r.out, "\r\x1b[K\x1b[2m%s %s%s %d%%\x1b[0m", what, strings.Repeat("▰", i*12/n), strings.Repeat("▱", 12-i*12/n), i*100/n)
		r.rest(1)
	}
	fmt.Fprint(r.out, "\r\x1b[K")
}

// end reports in the form that the starting set of patterns reads.
func (r *run) end(start time.Time) {
	in, out := 800+r.read/4, 120+r.read/40
	r.say("\x1b[2mtokens: %d in, %d out · cost: $%.4f (made up: this example uses no model)\x1b[0m", in, out, float64(in)*2e-6+float64(out)*8e-6)
	r.say("\x1b[32m✔\x1b[0m Finished in %.1fs", time.Since(start).Seconds())
}

// Run is the example called name in the folder dir. The result is the exit code.
func Run(name, dir, task string, in io.Reader, out io.Writer, pace time.Duration) int {
	r := &run{out: out, in: bufio.NewReader(in), pace: pace, dir: dir}
	f, ok := map[string]func() error{"tidy": r.tidy, "links": r.links, "times": r.times, "index": r.index, "patient": r.patient}[name]
	if !ok {
		r.say("There is no example %q.", name)
		return 2
	}
	start := time.Now()
	r.say("\x1b[1m%s\x1b[0m, an example agent of Gantry without a language model", name)
	if task != "" {
		r.say("Task: %s", task)
	}
	r.rest(4)
	if err := f(); err != nil {
		r.say("\x1b[31m✘ %v\x1b[0m", err)
		return 1
	}
	r.end(start)
	return 0
}

// files finds readable text files with one of the endings, without following links.
func (r *run) files(ends ...string) ([]string, error) {
	out := []string{}
	err := filepath.WalkDir(r.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p, err = filepath.Rel(r.dir, p); err != nil {
			return err
		}
		if p != "." && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() && slices.Contains(ends, filepath.Ext(p)) && len(out) < 500 {
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

func (r *run) open(p string) ([]byte, error) {
	b, err := os.ReadFile(r.at(p))
	r.read += len(b)
	return b, err
}

func (r *run) tidy() error {
	fs, err := r.files(".md", ".txt", ".csv")
	if err != nil {
		return err
	}
	r.step("Reading %d text files", len(fs))
	r.work("looking for blanks at the ends of lines", 24)
	change, lines := map[string][]byte{}, 0
	for _, f := range fs {
		b, err := r.open(f)
		if err != nil {
			return err
		}
		ls, n := strings.Split(string(b), "\n"), 0
		for i, l := range ls {
			if t := strings.TrimRight(l, " \t\r"); t != l {
				ls[i], n = t, n+1
			}
		}
		text := strings.TrimRight(strings.Join(ls, "\n"), "\n") + "\n"
		if text != string(b) {
			change[f] = []byte(text)
			lines += n
			r.say("  %s: %s", f, count(n, "line", "lines"))
			r.rest(2)
		}
	}
	if len(change) == 0 {
		r.step("Everything is tidy already")
		return nil
	}
	for {
		switch a := r.ask(fmt.Sprintf("Write %d files with %d tidied lines?", len(change), lines)); a {
		case "y", "yes":
			names := []string{}
			for f := range change {
				names = append(names, f)
			}
			sort.Strings(names)
			for _, f := range names {
				if err := os.WriteFile(r.at(f), change[f], 0o644); err != nil {
					return err
				}
				r.step("Wrote %s", f)
			}
			return nil
		case "n", "no", "":
			r.step("Nothing was written")
			return nil
		default:
			r.say("Please answer y or n.")
		}
	}
}

var link = regexp.MustCompile(`\[[^\]]*\]\(([^)\s]+)\)`)

func (r *run) links() error {
	fs, err := r.files(".md")
	if err != nil {
		return err
	}
	r.step("Following links in %d documents", len(fs))
	var rep strings.Builder
	rep.WriteString("# Links that lead nowhere\n\n")
	bad, all := 0, 0
	for _, f := range fs {
		b, err := r.open(f)
		if err != nil {
			return err
		}
		r.work(f, 6)
		for i, l := range strings.Split(string(b), "\n") {
			for _, m := range link.FindAllStringSubmatch(l, -1) {
				to, _, _ := strings.Cut(m[1], "#")
				if to == "" || strings.Contains(to, "://") || strings.HasPrefix(to, "mailto:") {
					continue
				}
				all++
				if !filepath.IsLocal(filepath.Join(filepath.Dir(f), to)) {
					continue
				}
				if _, err := os.Stat(r.at(filepath.Join(filepath.Dir(f), to))); err != nil {
					bad++
					r.say("  \x1b[31m%s:%d\x1b[0m leads to %s, which is not there", f, i+1, to)
					fmt.Fprintf(&rep, "- %s, line %d: `%s`\n", f, i+1, to)
				}
			}
		}
	}
	if bad == 0 {
		rep.WriteString("None.\n")
	}
	r.step("%d of %d links lead nowhere, writing LINKS.md", bad, all)
	return os.WriteFile(r.at("LINKS.md"), []byte(rep.String()), 0o644)
}

func (r *run) times() error {
	fs, err := r.files(".csv")
	if err != nil {
		return err
	}
	r.step("Checking %d timetables", len(fs))
	bad := 0
	for _, f := range fs {
		b, err := r.open(f)
		if err != nil {
			return err
		}
		c := csv.NewReader(bytes.NewReader(b))
		c.FieldsPerRecord = -1
		rows, err := c.ReadAll()
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		r.work(f, 8)
		wrong := 0
		for i, row := range rows {
			last := -1
			for _, v := range row {
				h, m, ok := strings.Cut(strings.TrimSpace(v), ":")
				hh, e1 := strconv.Atoi(h)
				mm, e2 := strconv.Atoi(m)
				if !ok || e1 != nil || e2 != nil {
					continue
				}
				if hh*60+mm < last {
					wrong++
					r.say("  \x1b[31mFAIL\x1b[0m %s, row %d: %s comes after a later time", f, i+1, v)
				}
				last = hh*60 + mm
			}
		}
		if wrong == 0 {
			r.say("  \x1b[32mok\x1b[0m   %s, %d rows", f, len(rows))
		}
		bad += wrong
	}
	if bad > 0 {
		if bad == 1 {
			return fmt.Errorf("%d time runs backwards", bad)
		}
		return fmt.Errorf("%d times run backwards", bad)
	}
	return nil
}

func (r *run) index() error {
	fs, err := r.files(".md")
	if err != nil {
		return err
	}
	r.step("Collecting headings of %d documents", len(fs))
	var b strings.Builder
	b.WriteString("# All documents\n\n")
	for _, f := range fs {
		if f == "INDEX.md" {
			continue
		}
		t, err := r.open(f)
		if err != nil {
			return err
		}
		head := f
		for _, l := range strings.Split(string(t), "\n") {
			if h, ok := strings.CutPrefix(l, "# "); ok {
				head = strings.TrimSpace(h)
				break
			}
		}
		r.work(f, 5)
		r.say("  %s", head)
		fmt.Fprintf(&b, "- [%s](%s)\n", head, filepath.ToSlash(f))
	}
	r.step("Writing INDEX.md")
	return os.WriteFile(r.at("INDEX.md"), []byte(b.String()), 0o644)
}

func (r *run) patient() error {
	r.step("Waiting for a build that takes its time")
	r.rest(12000)
	return nil
}
