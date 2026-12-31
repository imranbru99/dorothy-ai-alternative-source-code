// Package machine is the runner: the part of Gantry that stands on the computer of a developer.
//
// It opens no port. It asks the control room for orders and starts nothing but the commands in its own file. The words
// of a task reach a command as the content of a file or as one argument, never as something a shell reads.
package machine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
)

// Config is the file gantry.json. Only its owner writes it; the control room sees the names in it and nothing else.
type Config struct {
	Server   string             `json:"server"`             // address of the control room
	KeyFile  string             `json:"key_file"`           // file with the key of this machine
	Folder   string             `json:"folder"`             // where the folders of the agents and their output lie
	Places   int                `json:"places"`             // agents at the same time
	Answers  bool               `json:"answers"`            // may people type from the control room
	Hours    float64            `json:"hours"`              // longest life of an agent, 0 for 24
	Author   Author             `json:"author"`             // of the commits the runner makes
	Insecure bool               `json:"insecure,omitempty"` // allow http to another computer
	Projects map[string]Project `json:"projects"`
	Agents   map[string]Agent   `json:"agents"`

	file string
	key  string
}

// Author of commits.
type Author struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Project is a repository on this machine.
type Project struct {
	Path string `json:"path"`
	Base string `json:"base"`
}

// Agent is a command that may be started.
type Agent struct {
	Say      string            `json:"say"`                // shown in the control room
	Run      []string          `json:"run"`                // the command and its arguments; {task}, {file} and {title} are filled in
	Env      []string          `json:"env,omitempty"`      // names of variables that are passed on
	Set      map[string]string `json:"set,omitempty"`      // variables with a fixed value
	Projects []string          `json:"projects,omitempty"` // empty means all
	Answers  *bool             `json:"answers,omitempty"`  // wins over the general setting
}

// Load reads and checks the file.
func Load(name string) (*Config, error) {
	b, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	c := &Config{}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(c); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if d.More() {
		return nil, fmt.Errorf("%s: there is something after the end", name)
	}
	if c.file, err = filepath.Abs(name); err != nil {
		return nil, err
	}
	return c, c.check()
}

func (c *Config) near(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, rest)
		}
	}
	if !filepath.IsAbs(p) {
		return filepath.Join(filepath.Dir(c.file), p)
	}
	return filepath.Clean(p)
}

var hole = regexp.MustCompile(`\{[a-z_]*\}`)

var varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (c *Config) check() error {
	var bad []error
	no := func(f string, a ...any) { bad = append(bad, fmt.Errorf(f, a...)) }
	u, err := url.Parse(c.Server)
	switch {
	case err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "":
		no("server: give the address of the control room, like https://gantry.example.com")
	case u.Scheme == "http" && !c.Insecure && u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1" && u.Hostname() != "::1":
		no(`server: http sends the key and all output in the open; use https, or set "insecure": true in a network you trust`)
	}
	c.Server = strings.TrimRight(c.Server, "/")
	if c.KeyFile == "" {
		no("key_file: name the file with the key of this machine")
	}
	c.KeyFile = c.near(c.KeyFile)
	if c.Folder == "" {
		c.Folder = "gantry-work"
	}
	c.Folder = c.near(c.Folder)
	if c.Places < 1 || c.Places > 64 {
		no("places: a number from 1 to 64")
	}
	if c.Hours < 0 || c.Hours > 24*14 {
		no("hours: a number from 0 to 336")
	}
	if c.Hours == 0 {
		c.Hours = 24
	}
	if c.Author.Name == "" {
		c.Author = Author{"Gantry", "gantry@localhost"}
	}
	if strings.ContainsAny(c.Author.Name+c.Author.Email, "<>\n\x00") || c.Author.Email == "" {
		no("author: give a name and an address without < and >")
	}
	if len(c.Projects) == 0 || len(c.Projects) > 100 {
		no("projects: name between 1 and 100 repositories")
	}
	for n, p := range c.Projects {
		if !wire.GoodName(n) {
			no("projects: %q: use small letters, digits, - and _", n)
		}
		if p.Base == "" {
			p.Base = "main"
		}
		if !wire.GoodBranch(p.Base) || strings.HasPrefix(p.Base, wire.BranchRoot) {
			no("projects: %s: the branch %q cannot be used", n, p.Base)
		}
		if p.Path == "" {
			no("projects: %s: the path is missing", n)
		}
		p.Path = c.near(p.Path)
		c.Projects[n] = p
	}
	if len(c.Agents) == 0 || len(c.Agents) > 100 {
		no("agents: name between 1 and 100 commands")
	}
	for n, a := range c.Agents {
		if !wire.GoodName(n) {
			no("agents: %q: use small letters, digits, - and _", n)
		}
		if len(a.Run) == 0 || a.Run[0] == "" {
			no("agents: %s: the command is missing", n)
			continue
		}
		if strings.Contains(a.Run[0], "{") {
			no("agents: %s: the program itself cannot come from a task", n)
		}
		for i, w := range a.Run {
			if strings.ContainsRune(w, 0) {
				no("agents: %s: a zero byte in the command", n)
			}
			for _, h := range hole.FindAllString(w, -1) {
				if h != "{task}" && h != "{file}" && h != "{title}" {
					no("agents: %s: %s is unknown; there are {task}, {file} and {title}", n, h)
				} else if h != "{file}" && isShell(a.Run) {
					no("agents: %s: a shell would run the words of a task as commands; read the file $GANTRY_TASK in the script instead of %s", n, h)
				} else if h != w && h != "{file}" && !strings.HasPrefix(w, "-") {
					no("agents: %s: %s has to stand alone or after an option, like --text={task}", n, h)
				}
			}
			_ = i
		}
		for _, e := range a.Env {
			if !varName.MatchString(e) {
				no("agents: %s: env holds names of variables, not values", n)
			}
		}
		for k, v := range a.Set {
			if !varName.MatchString(k) || strings.ContainsRune(v, 0) {
				no("agents: %s: set: %q cannot be used", n, k)
			}
		}
		for _, p := range a.Projects {
			if _, ok := c.Projects[p]; !ok {
				no("agents: %s: there is no project %q", n, p)
			}
		}
		a.Say = wire.Clean(a.Say, 200, false)
		c.Agents[n] = a
	}
	sort.Slice(bad, func(i, j int) bool { return bad[i].Error() < bad[j].Error() })
	return errors.Join(bad...)
}

// isShell finds the usual ways to hand words to a shell or to a language that runs them.
func isShell(run []string) bool {
	if len(run) == 0 {
		return false
	}
	shells := map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "env": true, "ssh": true, "su": true, "sudo": true, "eval": true, "xargs": true, "busybox": true, "osascript": true}
	if shells[filepath.Base(run[0])] {
		return true
	}
	for _, w := range run[1:] {
		if w == "-c" || w == "-e" || w == "--eval" || w == "/c" {
			return true
		}
	}
	return false
}

func (c *Config) answers(a Agent) bool {
	if a.Answers != nil {
		return *a.Answers
	}
	return c.Answers
}

// may reports why an agent cannot be used on a project, or nothing.
func (c *Config) may(agent, project string) error {
	a, ok := c.Agents[agent]
	if !ok {
		return fmt.Errorf("the file of this machine has no agent %q", agent)
	}
	if _, ok := c.Projects[project]; !ok {
		return fmt.Errorf("the file of this machine has no project %q", project)
	}
	if len(a.Projects) == 0 {
		return nil
	}
	for _, p := range a.Projects {
		if p == project {
			return nil
		}
	}
	return fmt.Errorf("the file of this machine does not allow %q on %q", agent, project)
}

// command puts a task into the words of a command. The words of the task always stay one argument.
func (a Agent) command(title, text, file string) []string {
	out := make([]string, len(a.Run))
	for i, w := range a.Run {
		out[i] = hole.ReplaceAllStringFunc(w, func(h string) string {
			v := ""
			switch h {
			case "{file}":
				return file
			case "{title}":
				v = title
			case "{task}":
				v = text
			default:
				return h
			}
			v = strings.ReplaceAll(v, "\x00", "")
			if h == w && strings.HasPrefix(v, "-") { // not to be taken for an option
				v = " " + v
			}
			return v
		})
	}
	return out
}

// always passed on, so that a program finds its way
var plainEnv = []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "TMPDIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"}

var secretName = regexp.MustCompile(`(?i)key|token|secret|pass|credential|auth`)

// env is what the command gets to see, and the values in it that have to be hidden.
func (a Agent) env() (env, hide []string) {
	for _, k := range plainEnv {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	for _, k := range a.Env {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
			if len(v) >= 6 && len(v) <= 4000 && !strings.ContainsAny(v, "\n\r") && (secretName.MatchString(k) || len(v) >= 16) {
				hide = append(hide, v)
			}
		}
	}
	for k, v := range a.Set {
		env = append(env, k+"="+v)
		if secretName.MatchString(k) && len(v) >= 6 {
			hide = append(hide, v)
		}
	}
	return append(env, "TERM=xterm-256color", "COLORTERM=truecolor"), hide
}

func (c *Config) readKey() error {
	st, err := os.Stat(c.KeyFile)
	if err != nil {
		return fmt.Errorf("the key: %w", err)
	}
	if st.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("other people on this machine can read %s; run: chmod 600 '%s'", c.KeyFile, c.KeyFile)
	}
	b, err := os.ReadFile(c.KeyFile)
	if err != nil {
		return err
	}
	c.key = strings.TrimSpace(string(b))
	if !strings.HasPrefix(c.key, wire.KeyPrefix) || len(c.key) > 100 || strings.ContainsAny(c.key, " \n\r\t") {
		return fmt.Errorf("%s does not hold the key of a machine", c.KeyFile)
	}
	return nil
}

func gitVersion() error {
	cx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	b, err := exec.CommandContext(cx, "git", "version").Output()
	if err != nil {
		return errors.New("git was not found")
	}
	var a, m int
	if _, err := fmt.Sscanf(strings.TrimPrefix(string(b), "git version "), "%d.%d", &a, &m); err != nil || a < 2 || a == 2 && m < 40 {
		return fmt.Errorf("git 2.40 or newer is needed, this is %s", strings.TrimSpace(string(b)))
	}
	return nil
}

// program finds the program of a command. A name with a slash is seen from the folder of the file, never from the
// folder of an agent, where a foreign program of that name may lie.
func (c *Config) program(name string) (string, error) {
	if strings.Contains(name, "/") {
		name = c.near(name)
	}
	p, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("the program of this agent was not found: %w", err)
	}
	return filepath.Abs(p)
}
