package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/example"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/hold"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/platform"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/term"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
)

// The practice repositories: a small bus company that does not exist.
var demoRepos = map[string]map[string]string{
	"timetable": {
		"README.md":           "# Timetables of the Harbour Line   \n\nOne file for each line. Times are written as hours and minutes. \n\nThe rules are in [how we write times](docs/times.md).\n",
		"docs/times.md":       "# How we write times\n\nA row is a bus, a column is a stop.  \nTimes in a row never run backwards.\t\n",
		"docs/stops.md":       "# Names of the stops\n\n- Ferry Pier\n- Old Mill\n- Market Hall   \n- Hospital\n\nSee also the [map](map.png).\n",
		"lines/12.csv":        "Ferry Pier,Old Mill,Market Hall,Hospital\n06:05,06:11,06:19,06:30\n06:35,06:41,06:49,07:00\n07:05,07:11,07:19,07:30\n",
		"lines/14.csv":        "Hospital,Market Hall,Ferry Pier\n06:10,06:22,06:31\n06:40,06:52,06:47\n07:10,07:22,07:31\n",
		"lines/night.csv":     "Ferry Pier,Market Hall\n22:15,22:29\n23:15,23:29\n",
		"notes/2026-road.txt": "Mill Road is closed from the 4th to the 9th.   \nLine 12 uses the quay instead.  \n",
	},
	"handbook": {
		"README.md":           "# Handbook for new drivers\n\nBegin with [the first day](first-day.md), then read [tickets](tickets.md).\n\nThe [holiday plan](plans/holidays.md) is made in March.\n",
		"first-day.md":        "# The first day\n\nYou get a key, a jacket and somebody to ride with.   \n\nAsk where the [lost property](lost.md) goes.\n",
		"tickets.md":          "# Tickets\n\nChildren under six ride free.  \nDogs pay half.\n",
		"weather.md":          "# Snow, ice and storm\n\nThe control room decides whether we drive.\t\n",
		"plans/winter.md":     "# Winter timetable\n\nFrom the first Sunday in December.  \nBack to the [handbook](../README.md).\n",
		"plans/cleaning.md":   "# Cleaning\n\nEvery bus is swept in the evening.\n",
		"letters/welcome.txt": "Welcome on board!   \n",
	},
}

var demoMachines = []struct {
	name   string
	places int
}{{"workbench", 3}, {"attic", 2}}

func demoDir(a *platform.App) (string, error) {
	return filepath.Abs(filepath.Join(a.Cfg.DataDir, "demo"))
}

func demoGit(dir string, args ...string) error {
	c := exec.Command("git", append([]string{"-c", "core.hooksPath=" + os.DevNull, "-c", "init.defaultBranch=main"}, args...)...)
	c.Dir = dir
	c.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_AUTHOR_NAME=Mira Holm", "GIT_AUTHOR_EMAIL=mira@demo.test", "GIT_COMMITTER_NAME=Mira Holm", "GIT_COMMITTER_EMAIL=mira@demo.test"}
	if b, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("the demo needs git: %w %s", err, bytes.TrimSpace(b))
	}
	return nil
}

func fill(dir string, files map[string]string) error {
	for n, t := range files {
		p := filepath.Join(dir, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(t), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// tape keeps what a practice agent prints, piece by piece.
type tape struct{ parts [][]byte }

func (t *tape) Write(p []byte) (int, error) {
	t.parts = append(t.parts, bytes.ReplaceAll(p, []byte("\n"), []byte("\r\n")))
	return len(p), nil
}

// Seed makes repositories, machines and tasks, and a past that was invented.
func Seed(a *platform.App, ws, owner int64) error {
	s := newService(context.Background(), a)
	dir, err := demoDir(a)
	if err != nil {
		return err
	}
	for name, files := range demoRepos {
		d := filepath.Join(dir, "repositories", name)
		if err := fill(d, files); err != nil {
			return err
		}
		for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "-m", "What we have so far"}} {
			if err := demoGit(d, args...); err != nil {
				return err
			}
		}
	}
	if err := s.starter(ws, owner); err != nil {
		return err
	}
	now := s.now()
	who := map[string]int64{}
	us, err := a.DB.All("SELECT id,email FROM users")
	if err != nil {
		return err
	}
	for _, u := range us {
		n, _, _ := strings.Cut(u.S("email"), "@")
		who[n] = u.I("id")
	}
	return errors.Join(s.seedWork(ws, now, dir, who), s.seedPast(ws, now, who))
}

func (s *service) seedWork(ws, now int64, dir string, who map[string]int64) error {
	if _, err := s.a.DB.Insert("prefs", Row{"workspace_id": ws, "quiet": 1, "keep_days": 60}); err != nil {
		return err
	}
	guides := map[string]int64{}
	for _, g := range [][2]string{
		{"Careful reviewer", "Read the change as somebody who has to live with it.\n\n- Say first what is good about it.\n- Name every place with file and line.\n- Do not change files. Write your notes into REVIEW.md."},
		{"Leave these alone", "Do not touch files below letters/ and plans/. If the task needs it, stop and ask."},
		{"Small steps", "One thing at a time. Run the checks after each step, and stop when one of them fails."},
	} {
		id, err := s.a.DB.Insert("guides", Row{"workspace_id": ws, "created_by": who["owner"], "name": g[0], "text": g[1], "created_at": now - 20*86400, "updated_at": now - 6*86400})
		if err != nil {
			return err
		}
		guides[g[0]] = id
	}
	for _, m := range demoMachines {
		key := wire.KeyPrefix + platform.Token(24)
		d := filepath.Join(dir, m.name)
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(d, "gantry.key"), []byte(key+"\n"), 0o600); err != nil {
			return err
		}
		h := wire.Hello{Places: m.places, Projects: []wire.Project{{Name: "handbook", Base: "main"}, {Name: "timetable", Base: "main"}}, Agents: demoAgents()}
		if _, err := s.a.DB.Insert("machines", Row{"workspace_id": ws, "name": m.name, "hash": platform.Hash(key), "offer": js(h), "user_id": who["manager"], "created_at": now - 30*86400}); err != nil {
			return err
		}
	}
	h := wire.Hello{Version: "1.0.0", System: "darwin/arm64", Places: 2, Projects: []wire.Project{{Name: "ticket-shop", Base: "main"}}, Agents: []wire.Agent{{Name: "my-agent", Say: "The terminal agent on Elena's laptop", Answers: true}}}
	if _, err := s.a.DB.Insert("machines", Row{"workspace_id": ws, "name": "elena-laptop", "hash": platform.Hash(platform.Token(24)), "offer": js(h), "version": h.Version, "system": h.System, "seen_at": now - 14*3600, "away": 1, "user_id": who["manager"], "created_at": now - 12*86400}); err != nil {
		return err
	}
	if _, err := s.a.DB.Insert("timers", Row{"workspace_id": ws, "created_by": who["editor"], "name": "Check all timetables", "text": "Times in a row never run backwards.", "project": "timetable", "agent": "times", "every": "weekday", "at": "06:30", "zone": "Europe/Vienna", "active": 1, "last_slot": now, "created_at": now - 9*86400, "updated_at": now}); err != nil {
		return err
	}
	for _, x := range []Row{{"name": "Ready to look at", "event": "ready", "way": "page"}, {"name": "Failed at night", "event": "failed", "way": "mail", "target": "manager@demo.test"}} {
		x["workspace_id"], x["created_by"], x["active"], x["created_at"], x["updated_at"] = ws, who["manager"], 1, now, now
		if _, err := s.a.DB.Insert("alarms", x); err != nil {
			return err
		}
	}
	return s.tx(func(db store, later func(func())) error {
		ids := []int64{}
		for _, t := range []newTask{
			{title: "Tidy the ends of lines in the timetables", text: "Take blanks from the ends of lines. Ask before anything is written.", project: "timetable", agent: "tidy", priority: 2, cap: 500000, guide: guides["Small steps"]},
			{title: "Find links that lead nowhere", text: "Look at every document of the handbook and write down broken links in LINKS.md.", project: "handbook", agent: "links", priority: 1},
			{title: "Check line 14 before the print", text: "The printer needs the file today. Times in a row must not run backwards.", project: "timetable", agent: "times", priority: 2},
			{title: "Wait for the map of the stops", text: "The map comes from a build that takes its time.", project: "timetable", agent: "patient", priority: 1},
			{title: "Write an index of the handbook", text: "One line for each document, with its heading.", project: "handbook", agent: "index", priority: 1},
			{title: "Index with the winter plans", text: "Like the other index. Two agents on one file, to show the warning.", project: "handbook", agent: "index", priority: 0},
			{title: "Tidy the handbook after the index", text: "Only when the index is in.", project: "handbook", agent: "tidy", priority: 1, needs: []int64{5}},
			{title: "Check the night line", text: "Not before the new times are in.", project: "timetable", agent: "times", priority: 0, held: true},
		} {
			for i, n := range t.needs {
				t.needs[i] = ids[n-1]
			}
			t.user = who["editor"]
			id, err := s.add(db, func(func()) {}, ws, t)
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
		_ = later
		return nil
	})
}

func demoAgents() []wire.Agent {
	out := []wire.Agent{}
	for n, say := range example.Names {
		out = append(out, wire.Agent{Name: n, Say: say, Answers: true})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// pastDay spreads the invented agents over four weeks, on some days more than on others.
func pastDay(i int) int64 {
	perDay := []int{1, 3, 2, 0, 0, 4, 2, 3, 1, 2, 0, 1, 3, 4, 2, 2, 3, 0, 0, 2, 4, 1, 3, 2, 1, 0, 3, 3}
	for d, n := range perDay {
		if i < n {
			return int64(len(perDay) - d)
		}
		i -= n
	}
	return 1
}

// seedPast invents four weeks. The output of these agents was printed by the real practice programs.
func (s *service) seedPast(ws, now int64, who map[string]int64) error {
	tapes := map[string]*tape{}
	for _, x := range [][3]string{{"tidy", "handbook"}, {"links", "handbook"}, {"times", "timetable"}, {"index", "handbook"}, {"times", "timetable", "repaired"}} {
		d, err := os.MkdirTemp("", "gantry-demo-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(d)
		if err := fill(d, demoRepos[x[1]]); err != nil {
			return err
		}
		if x[2] != "" { // a day on which nothing was wrong
			f := filepath.Join(d, "lines", "14.csv")
			if err := os.WriteFile(f, []byte(strings.Replace(demoRepos[x[1]]["lines/14.csv"], "06:47", "07:01", 1)), 0o600); err != nil {
				return err
			}
		}
		t := &tape{}
		example.Run(x[0], d, "", strings.NewReader("y\n"), t, 0)
		tapes[x[0]+x[2]] = t
	}
	titles := map[string][]string{"tidy": {"Tidy the notes", "Tidy letters and notes", "Blanks at the ends of lines"}, "links": {"Look for broken links", "Links after the move of the plans"}, "times": {"Check all timetables", "Check line 12", "Check the summer times"}, "index": {"New index", "Index after the first-day chapter"}}
	names := []string{"times", "tidy", "links", "times", "index", "tidy", "times"}
	ms, err := s.a.DB.All("SELECT id FROM machines WHERE workspace_id=? ORDER BY id LIMIT 2", ws)
	if err != nil {
		return err
	}
	return s.tx(func(db store, _ func(func())) error {
		for i := range 52 {
			ag := names[i%len(names)]
			begin := now - pastDay(i)*86400 + int64(i%7)*4100 - 40000
			state, code, verdict := "ended", 0, "merged"
			switch {
			case ag == "times" && i%3 == 0:
				state, code, verdict = "failed", 1, "put away"
			case ag == "times":
				verdict = "taken off"
			case i%11 == 5:
				state, code, verdict = "stopped", 143, "put away"
			}
			project := map[string]string{"tidy": "handbook", "links": "handbook", "times": "timetable", "index": "handbook"}[ag]
			lasted, wait := int64(40+i*17%500), int64(0)
			if ag == "tidy" {
				wait = int64(60 + i*131%2400)
			}
			touched := map[string][]string{"tidy": {"first-day.md", "tickets.md", "weather.md"}, "links": {"LINKS.md"}, "index": {"INDEX.md"}}[ag]
			if touched == nil {
				touched = []string{}
			}
			why := "Ended with the code 0."
			if state == "failed" {
				why = "Ended with the code 1."
			} else if state == "stopped" {
				why = "It was stopped."
			}
			title := titles[ag][i%len(titles[ag])]
			end := begin + lasted + wait
			id, err := db.Insert("lanes", Row{"workspace_id": ws, "machine_id": ms[i%2].I("id"), "agent": ag, "project": project, "title": title, "status": "ended", "state": state, "why": why, "state_at": end, "code": code, "touched": js(touched), "cost": 2000 + i*973%7000, "tokens_in": 900 + i*211%4000, "tokens_out": 130 + i*37%500, "verdict": verdict, "put_away": 1, "user_id": who["editor"], "created_at": begin - 3, "started_at": begin, "ended_at": end})
			if err != nil {
				return err
			}
			for _, m := range []struct {
				text string
				at   int64
			}{{"works", begin}, {"waits", end - wait - 5}, {"works", end - 5}, {state, end}} {
				if wait == 0 && m.at != begin && m.at != end {
					continue
				}
				if err := mark(db, id, 0, "state", m.text, m.at); err != nil {
					return err
				}
			}
			off, stored, at, text := int64(0), 0, begin*1000, ""
			name := ag
			if ag == "times" && state == "ended" {
				name += "repaired"
			}
			for _, p := range tapes[name].parts {
				if state == "stopped" && off > 400 {
					break
				}
				at += 100
				if bytes.Contains(p, []byte("[y/n]")) {
					p = append(append([]byte{}, p...), "y\r\n"...)
				}
				if _, err := db.Changed("INSERT INTO chunks(lane_id,off,at,size,data) VALUES(?,?,?,?,?)", id, off, at, len(p), p); err != nil {
					return err
				}
				off, stored, text = off+int64(len(p)), stored+len(p), text+string(p)
			}
			if _, err := db.Changed("UPDATE lanes SET have=?,stored=?,out_at=? WHERE id=?", off, stored, at, id); err != nil {
				return err
			}
			if _, err := db.Changed("INSERT INTO said(rowid,title,text) VALUES(?,?,?)", id, title, term.Plain([]byte(text))); err != nil {
				return err
			}
		}
		return nil
	})
}

// StartDemo starts the practice machines as programs of their own. They end with the server.
func StartDemo(a *platform.App) (func(), error) {
	dir, err := demoDir(a)
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	_, port, err := net.SplitHostPort(a.Cfg.Addr)
	if err != nil {
		return nil, err
	}
	ends := []func(){}
	for _, m := range demoMachines {
		d := filepath.Join(dir, m.name)
		if _, err := os.Stat(filepath.Join(d, "gantry.key")); err != nil {
			continue // the database was not filled by the demo
		}
		projects, agents := map[string]any{}, map[string]any{}
		for n := range demoRepos {
			projects[n] = map[string]string{"path": "../repositories/" + n, "base": "main"}
		}
		for n, say := range example.Names {
			agents[n] = map[string]any{"say": say, "run": []string{self, "gantry", "example", n}, "env": []string{"EXAMPLE_PACE"}}
		}
		b, err := json.MarshalIndent(map[string]any{"server": "http://127.0.0.1:" + port, "key_file": "gantry.key", "folder": "work", "places": m.places, "answers": true, "hours": 2, "author": map[string]string{"name": "Gantry on " + m.name, "email": "gantry@demo.test"}, "projects": projects, "agents": agents}, "", "  ")
		if err != nil {
			return nil, err
		}
		file := filepath.Join(d, "gantry.json")
		if err := hold.WriteFile(file, b); err != nil {
			return nil, err
		}
		log, err := os.OpenFile(filepath.Join(d, "runner.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		c := exec.Command(self, "gantry", "run", "--file", file, "--stop-agents", "--until-eof")
		c.Dir, c.Stdout, c.Stderr = d, log, log
		in, err := c.StdinPipe()
		if err != nil {
			return nil, err
		}
		if err := c.Start(); err != nil {
			return nil, err
		}
		over := make(chan struct{})
		go func() { _ = c.Wait(); log.Close(); close(over) }()
		ends = append(ends, func() {
			_ = in.Close()
			select {
			case <-over:
			case <-time.After(12 * time.Second):
			}
		})
	}
	return func() {
		for _, f := range ends {
			f()
		}
	}, nil
}
