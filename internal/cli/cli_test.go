package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/example"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/machine"
)

func run(args ...string) (int, string) {
	var b strings.Builder
	n := Main(args, nil, &b)
	return n, b.String()
}

func TestWords(t *testing.T) {
	for _, a := range [][]string{nil, {"help"}, {"--help"}} {
		if n, s := run(a...); n != 0 || s != help {
			t.Error(a, n)
		}
	}
	for _, a := range [][]string{{"rnu"}, {"run", "now"}, {"stop"}, {"--stop-agent", "run"}, {"check", "x"}} {
		if n, s := run(a...); n != 2 || !strings.Contains(s, help) {
			t.Error(a, n, s)
		}
	}
	if n, s := run("version"); n != 0 || strings.TrimSpace(s) != machine.Version {
		t.Error(n, s)
	}
}

func TestInitMakesAGoodFileOnce(t *testing.T) {
	f := filepath.Join(t.TempDir(), "gantry.json")
	if n, s := run("init", "https://g.test", "--file", f); n != 0 {
		t.Fatal(s)
	}
	if _, err := machine.Load(f); err != nil {
		t.Error(err)
	}
	st, _ := os.Stat(f)
	if st.Mode().Perm() != 0o600 {
		t.Error(st.Mode())
	}
	if n, _ := run("init", "https://other.test", "--file="+f); n != 1 {
		t.Error("an existing file was written over")
	}
	if n, s := run("status", "--file="+f); n != 0 || !strings.Contains(s, "no agents") {
		t.Error(n, s)
	}
}

func TestExamples(t *testing.T) {
	files := map[string]string{"a.md": "# One  \n[two](b.md) [gone](c.md)\n", "b.md": "# Two\n", "l.csv": "A,B\n06:00,05:00\n"}
	for _, x := range []struct {
		name, in string
		code     int
		file     string
		want     string
	}{{"tidy", "y\n", 0, "a.md", "# One\n"}, {"tidy", "n\n", 0, "a.md", "# One  \n"}, {"links", "", 0, "LINKS.md", "c.md"}, {"index", "", 0, "INDEX.md", "Two"}, {"times", "", 1, "l.csv", "06:00"}, {"nothing", "", 2, "l.csv", "06:00"}} {
		d := t.TempDir()
		for n, s := range files {
			if err := os.WriteFile(filepath.Join(d, n), []byte(s), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		var out strings.Builder
		n := example.Run(x.name, d, "", strings.NewReader(x.in), &out, time.Microsecond)
		if b, _ := os.ReadFile(filepath.Join(d, x.file)); n != x.code || !strings.Contains(string(b), x.want) {
			t.Errorf("%s: %d, %q\n%s", x.name, n, b, out.String())
		}
	}
}
