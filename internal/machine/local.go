package machine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/hold"
	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/tree"
)

// Seen is an agent as the machine itself sees it.
type Seen struct {
	ID                                         int64
	Agent, Project, Title, State, Folder, Home string
	Runs                                       bool
}

// Local lists the agents of this machine without the control room.
func Local(c *Config) ([]Seen, error) {
	es, err := os.ReadDir(filepath.Join(c.Folder, "lanes"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Seen{}
	for _, e := range es {
		id, err := strconv.ParseInt(e.Name(), 10, 64)
		if err != nil {
			continue
		}
		d := filepath.Join(c.Folder, "lanes", e.Name())
		l := lane{}
		if b, err := os.ReadFile(filepath.Join(d, "lane.json")); err == nil {
			_ = json.Unmarshal(b, &l)
		}
		s := Seen{ID: id, Agent: l.Agent, Project: l.Project, Title: l.Title, Home: d, Folder: filepath.Join(d, "tree")}
		st, _ := hold.Look(d)
		switch {
		case hold.Alive(d):
			s.State, s.Runs = "at work", true
		case st != nil && st.Ended:
			s.State = fmt.Sprintf("%s %d", st.How, st.Code)
		default:
			s.State = "lost"
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Check shows what the control room would learn, and finds what would go wrong later.
func (c *Config) Check(cx context.Context, w io.Writer) error {
	if err := gitVersion(); err != nil {
		return err
	}
	bad := []error{}
	h := c.hello()
	fmt.Fprintf(w, "Control room: %s\nPlaces: %d\nThe control room learns these names, never a path or a command:\n", c.Server, c.Places)
	for _, p := range h.Projects {
		fmt.Fprintf(w, "  project %s (branch %s)\n", p.Name, p.Base)
		if _, err := tree.Open(cx, p.Name, c.Projects[p.Name].Path, p.Base, filepath.Join(c.Folder, "git", p.Name), c.Author.Name, c.Author.Email); err != nil {
			bad = append(bad, fmt.Errorf("project %s: %w", p.Name, err))
		}
	}
	for _, a := range h.Agents {
		can := "people may type into it"
		if !a.Answers {
			can = "nobody can type into it"
		}
		fmt.Fprintf(w, "  agent %s: %s (%s)\n", a.Name, a.Say, can)
		p, err := c.program(c.Agents[a.Name].Run[0])
		if err != nil {
			bad = append(bad, fmt.Errorf("agent %s: %w", a.Name, err))
			continue
		}
		fmt.Fprintf(w, "      only here: %s %q\n", p, c.Agents[a.Name].Run[1:])
	}
	if err := c.readKey(); err != nil {
		bad = append(bad, err)
	}
	if len(bad) == 0 {
		fmt.Fprintln(w, "Everything is in order.")
	}
	return errors.Join(bad...)
}
