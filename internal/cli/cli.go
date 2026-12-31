// Package cli is the command line of the runner.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/example"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/hold"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/machine"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
)

const help = `gantry connects this computer to a Gantry control room and starts the agents its own file names.

  gantry init <address>    write a file gantry.json to begin with
  gantry check             read the file and show what the control room would learn
  gantry run               connect and work until Ctrl-C; agents go on afterwards
  gantry run --stop-agents the same, but agents end with the runner
  gantry status            agents on this computer, without asking the control room
  gantry stop <n>|all      stop agents on this computer, without asking the control room
  gantry example <name>    a practice agent without a language model: tidy, links, times, index, patient
  gantry version
  gantry help

  --file <name>            another file than gantry.json, for every command
`

// Main runs a command. Self is how this program is called for the keeper of a terminal.
func Main(args, self []string, out io.Writer) int {
	say := func(f string, a ...any) { fmt.Fprintf(out, f+"\n", a...) }
	file, with, eof, rest := "gantry.json", false, false, []string{}
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--file" && i+1 < len(args):
			i++
			file = args[i]
		case strings.HasPrefix(a, "--file="):
			file = strings.TrimPrefix(a, "--file=")
		case a == "--stop-agents":
			with = true
		case a == "--until-eof": // for the demo: end when the program that started this one is gone
			eof = true
		default:
			rest = append(rest, a)
		}
	}
	cmd, n := "", len(rest)
	if n > 0 {
		cmd = rest[0]
	}
	fail := func(err error) int { say("gantry: %v", err); return 1 }
	switch {
	case cmd == "hold" && n == 2: // the keeper; people do not call this
		if err := hold.Keep(rest[1]); err != nil {
			return 1
		}
		return 0
	case cmd == "example" && n == 2:
		pace := 100 * time.Millisecond
		if d, err := time.ParseDuration(os.Getenv("EXAMPLE_PACE")); err == nil {
			pace = d
		}
		task := ""
		if b, err := os.ReadFile(os.Getenv("GANTRY_TASK")); err == nil {
			task, _, _ = strings.Cut(strings.TrimPrefix(string(b), "# "), "\n")
		}
		return example.Run(rest[1], ".", task, os.Stdin, out, pace)
	case cmd == "init" && n == 2:
		if err := begin(file, rest[1]); err != nil {
			return fail(err)
		}
		say("%s is written. Next:", file)
		say("  1. Name your repositories and the commands of your agents in it.")
		say("  2. Add a machine in the control room and put its key into the file gantry.key, readable only by you.")
		say("  3. gantry check, then gantry run")
		return 0
	case cmd == "check" && n == 1:
		c, err := machine.Load(file)
		if err != nil {
			return fail(err)
		}
		if err := c.Check(context.Background(), out); err != nil {
			return fail(err)
		}
		return 0
	case cmd == "run" && n == 1:
		c, err := machine.Load(file)
		if err != nil {
			return fail(err)
		}
		cx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		if eof {
			go func() { _, _ = io.Copy(io.Discard, os.Stdin); cancel() }()
		}
		err = machine.Run(cx, c, machine.Options{Keeper: self, With: with, Say: func(s string) { say("%s %s", time.Now().Format("15:04:05"), s) }})
		if err != nil {
			return fail(err)
		}
		return 0
	case cmd == "status" && n == 1, cmd == "stop" && n == 2:
		c, err := machine.Load(file)
		if err != nil {
			return fail(err)
		}
		all, err := machine.Local(c)
		if err != nil {
			return fail(err)
		}
		if cmd == "status" {
			if len(all) == 0 {
				say("There are no agents on this computer.")
			}
			for _, l := range all {
				say("%6d  %-10s %-14s %-14s %s", l.ID, l.State, l.Agent, l.Project, wire.Clean(l.Title, 60, false))
				say("        %s", l.Folder)
			}
			return 0
		}
		hit := 0
		for _, l := range all {
			if l.Runs && (rest[1] == "all" || rest[1] == fmt.Sprint(l.ID)) {
				if err := hold.Tell(l.Home, hold.Message{Stop: true}); err != nil && !errors.Is(err, hold.ErrGone) {
					return fail(err)
				}
				hit++
			}
		}
		say("%d agents were asked to stop. What does not end by itself is ended after 5 seconds.", hit)
		if hit == 0 {
			return 1
		}
		return 0
	case cmd == "version" && n == 1:
		say("%s", machine.Version)
		return 0
	case (cmd == "" || cmd == "help" || cmd == "-h" || cmd == "--help") && n < 2:
		fmt.Fprint(out, help)
		return 0
	}
	say("gantry: %q is not understood.\n", strings.Join(rest, " "))
	fmt.Fprint(out, help)
	return 2
}

func begin(file, address string) error {
	names := []string{}
	for n := range example.Names {
		names = append(names, n)
	}
	sort.Strings(names)
	agents := map[string]any{}
	for _, n := range names[:2] {
		agents["example-"+n] = map[string]any{"say": example.Names[n], "run": []string{"gantry", "example", n}}
	}
	agents["my-agent"] = map[string]any{"say": "Put the command of your terminal coding agent here", "run": []string{"my-agent", "--prompt={task}"}, "env": []string{"MY_AGENT_KEY"}}
	b, err := json.MarshalIndent(map[string]any{
		"server": address, "key_file": "gantry.key", "folder": "gantry-work", "places": 3, "answers": false, "hours": 12,
		"author":   map[string]string{"name": "Gantry", "email": "gantry@localhost"},
		"projects": map[string]any{"my-project": map[string]string{"path": "~/code/my-project", "base": "main"}},
		"agents":   agents,
	}, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Clean(file), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Close())
}
