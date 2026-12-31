package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/machine"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
)

func TestJudge(t *testing.T) {
	b := newBench(t)
	rs := b.s.patterns(b.ws)
	if len(rs) == 0 {
		t.Fatal("a new workspace has no patterns")
	}
	for _, x := range []struct {
		silent int64
		line   string
		want   string
	}{
		{1000, "Overwrite it? [y/N]", "works"}, {2500, "Overwrite it? [y/N]", "waits"}, {2500, "│ Do you want to continue? (y/n) │", "waits"},
		{2500, "compiled 12 files", "works"}, {5000, "Error: rate limit reached", "works"}, {11000, "Error: rate limit reached", "stuck"}, {299000, "compiled", "works"}, {300000, "compiled", "quiet"}, {-5000, "x [y/n]", "works"},
	} {
		if got, why := judge(1e12, 1e12-x.silent, []string{"before", x.line}, rs, "a", 5); got != x.want {
			t.Errorf("%q after %d ms: %s (%s)", x.line, x.silent, got, why)
		}
	}
	// further up than four lines it is history
	if got, _ := judge(1e12, 1e12-3000, []string{"Go on? [y/n]", "a", "b", "c", "d"}, rs, "a", 5); got != "works" {
		t.Error(got)
	}
}

func TestUsage(t *testing.T) {
	b := newBench(t)
	rs, l := b.s.patterns(b.ws), Row{"agent": "a"}
	feed := func(s string) {
		tail, set := usage(l, s, rs)
		l["tail"] = tail
		for k, v := range set {
			l[k] = v
		}
	}
	feed("tokens: 1,204 in, 88 out · cost: $0.0231\r\ncost: $0.")
	if l.I("tokens_in") != 1204 || l.I("tokens_out") != 88 || l.I("cost") != 23100 {
		t.Error(l)
	}
	feed("05\r\n")
	feed("cost: $0.01\n") // an old total printed once more
	if l.I("cost") != 50000 {
		t.Error(l.I("cost"))
	}
	feed(strings.Repeat("x", 9000))
	feed("cost: $99999999999999999999\ncost: $NaN\ncost: $-4\n")
	if l.I("cost") != 50000 {
		t.Error(l.I("cost"))
	}
}

func TestSlots(t *testing.T) {
	at := func(zone, s string) int64 {
		l, _ := time.LoadLocation(zone)
		x, err := time.ParseInLocation("2006-01-02 15:04", s, l)
		if err != nil {
			t.Fatal(err)
		}
		return x.Unix()
	}
	const v = "Europe/Vienna"
	for _, x := range []struct{ every, at, now, want string }{
		{"day", "06:30", "2026-06-10 06:29", "2026-06-09 06:30"}, {"day", "06:30", "2026-06-10 06:30", "2026-06-10 06:30"},
		{"weekday", "06:30", "2026-06-14 12:00", "2026-06-12 06:30"}, {"monday", "23:59", "2026-06-10 00:00", "2026-06-08 23:59"},
		{"day", "06:30", "2026-10-25 12:00", "2026-10-25 06:30"}, // the clocks went back in the night
	} {
		if got := slot(Row{"every": x.every, "at": x.at, "zone": v}, at(v, x.now)); got != at(v, x.want) {
			t.Errorf("%v: %s", x, time.Unix(got, 0).UTC())
		}
	}
	// an hour that is missing and one that comes twice are each due once
	for _, day := range []string{"2026-03-29", "2026-10-25"} {
		seen := map[int64]bool{}
		for n := at(v, day+" 00:00"); n < at(v, day+" 23:00"); n += 60 {
			if s := slot(Row{"every": "day", "at": "02:30", "zone": v}, n); s >= at(v, day+" 00:00") {
				seen[s] = true
			}
		}
		if len(seen) != 1 {
			t.Error(day, len(seen))
		}
	}
	if slot(Row{"every": "day", "at": "02:30", "zone": "Nowhere/Land"}, 1e9) != 0 {
		t.Error("an unknown zone")
	}
}

func TestScheduleWhenTheClockJumps(t *testing.T) {
	b := newBench(t)
	b.machine("one", map[string]string{"shop": b.repo("shop")}, nil).run(true)
	now := b.s.now()
	at := time.Unix(now-120, 0).UTC().Format("15:04")
	id, err := b.s.a.DB.Insert("timers", Row{"workspace_id": b.ws, "created_by": b.ids["editor"], "name": "Every day", "text": "", "project": "shop", "agent": "tidy", "every": "day", "at": at, "zone": "UTC", "active": 1, "last_slot": now - 7200, "created_at": now, "updated_at": now})
	b.ok(err)
	n := func() int64 { return b.s.a.DB.Int("SELECT COUNT(*) FROM tasks WHERE timer_id=?", id) }
	b.until("the first one", func() bool { return n() == 1 })
	b.ok(b.s.tx(func(db store, _ func(func())) error {
		_, err := db.Changed("UPDATE tasks SET status='done'")
		return err
	}))
	b.ahead.Store(-3600) // back
	time.Sleep(300 * time.Millisecond)
	b.ahead.Store(0)
	time.Sleep(300 * time.Millisecond)
	if n() != 1 {
		t.Error("the same time counted twice")
	}
	b.ahead.Store(86400) // the next day; the day after comes only once too
	b.until("the next day", func() bool { return n() == 2 })
	b.ok(b.s.tx(func(db store, _ func(func())) error {
		_, err := db.Changed("UPDATE tasks SET status='done'")
		return err
	}))
	b.ahead.Store(400 * 86400) // a wrong year, and back
	time.Sleep(400 * time.Millisecond)
	b.ahead.Store(86400)
	time.Sleep(400 * time.Millisecond)
	if l := b.one("SELECT last_slot FROM timers WHERE id=?", id).I("last_slot"); l > now+3*86400 {
		t.Error("the schedule is dead until", time.Unix(l, 0))
	}
}

func TestDiff(t *testing.T) {
	p := "diff --git a/a.txt b/a.txt\nindex 1..2 100644\n--- a/a.txt\n+++ b/a.txt\n@@ -1,2 +1,2 @@\n--- x\n+++ y\n same\ndiff --git a/n b/n\nnew file mode 100644\n"
	d := diffOf([]wire.File{{Path: "a.txt", Add: 1, Del: 1, Kind: "changed"}, {Path: "n", Kind: "new"}}, p)
	if len(d) != 2 || len(d[0].Lines) != 4 || d[0].Lines[1].Kind != "del" || d[0].Lines[1].Text != "-- x" || d[0].Lines[2].Text != "++ y" || d[0].Lines[3].New != 2 {
		t.Errorf("%+v", d)
	}
}

func TestLimitOfCost(t *testing.T) {
	for in, want := range map[string]int64{"": 0, "0.5": 500000, "0.000001": 1} {
		if n, err := micro(in); err != nil || n != want {
			t.Error(in, n, err)
		}
	}
	for _, in := range []string{"-1", "NaN", "1e9", "x", "Inf"} {
		if _, err := micro(in); err == nil {
			t.Error(in)
		}
	}
	for in, want := range map[int64]string{0: "$0.00", 23100: "$0.0231", 1500000: "$1.50"} {
		if s := coins(in); s != want {
			t.Error(s, want)
		}
	}
}

// What the README shows has to work.
func TestTheFileInTheReadme(t *testing.T) {
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Skip("the README is not written yet")
	}
	n := 0
	for _, m := range regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(string(b), -1) {
		if !strings.Contains(m[1], `"key_file"`) {
			continue
		}
		n++
		f := filepath.Join(t.TempDir(), "gantry.json")
		if err := os.WriteFile(f, []byte(m[1]), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := machine.Load(f); err != nil {
			t.Error(err)
		}
		var v map[string]any
		if json.Unmarshal([]byte(m[1]), &v) != nil || v["answers"] != false {
			t.Error("the example should not allow answers to everything")
		}
	}
	if n == 0 {
		t.Error("the README shows no file for a machine")
	}
}
