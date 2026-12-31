// Package hold keeps a program running in a terminal of its own.
//
// Each program has a small keeper process. The keeper owns the terminal, writes down the output, passes on what is
// typed and ends the program with everything it has started. It does not depend on the runner, so the runner can be
// stopped, updated or fall over while the programs go on.
//
// The keeper and the runner meet in a folder:
//
//	spec.json   what to start; written once
//	state.json  how it is going
//	out/        the output in parts, the oldest ones are deleted
//	ctl         a pipe for what is typed, the size and the stop
//	alive       locked as long as the keeper lives
package hold

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Spec is what to start.
type Spec struct {
	Args []string `json:"args"`
	Dir  string   `json:"dir"`
	Env  []string `json:"env"`
	Cols int      `json:"cols"`
	Rows int      `json:"rows"`
	// Most is the time in seconds after which the program is stopped.
	Most int64 `json:"most"`
}

// State is how it is going.
type State struct {
	Keeper int    `json:"keeper"`
	Pid    int    `json:"pid"`
	Began  string `json:"began"` // start of the program as the system counts it, against a number that is used again
	Ended  bool   `json:"ended"`
	Code   int    `json:"code"`
	How    string `json:"how"` // ended, stopped
	Left   int    `json:"left"`
	Lost   int64  `json:"lost"` // bytes of output that found no place on the disk
	Note   string `json:"note"`
}

// Message goes through the pipe to the keeper.
type Message struct {
	Type []byte `json:"type,omitempty"`
	Cols int    `json:"cols,omitempty"`
	Rows int    `json:"rows,omitempty"`
	Stop bool   `json:"stop,omitempty"`
}

// ErrGone means that no keeper is listening.
var ErrGone = errors.New("the program is not running any more")

const (
	partSize = 4 << 20
	parts    = 4
)

func save(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return WriteFile(name, b)
}

// WriteFile replaces a file in one step.
func WriteFile(name string, b []byte) error {
	t, err := os.CreateTemp(filepath.Dir(name), ".new-*")
	if err != nil {
		return err
	}
	_, err = t.Write(b)
	if err = errors.Join(err, t.Close()); err == nil {
		err = os.Rename(t.Name(), name)
	}
	if err != nil {
		_ = os.Remove(t.Name())
	}
	return err
}

// Look reads the state. Without a state file it returns nil.
func Look(dir string) (*State, error) {
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s State
	return &s, json.Unmarshal(b, &s)
}

// Log writes output into parts and forgets the oldest ones.
type Log struct {
	dir  string
	f    *os.File
	size int64 // of the present part
	off  int64
	lost int64 // since the last write that worked
	all  int64
}

func partName(off int64) string { return fmt.Sprintf("%016d", off) }

func (l *Log) put(b []byte) error {
	if l.f == nil || l.size >= partSize {
		f, err := os.OpenFile(filepath.Join(l.dir, partName(l.off)), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		if l.f != nil {
			_ = l.f.Close()
		}
		l.f, l.size = f, 0
		if have, _ := list(l.dir); len(have) > parts {
			for _, o := range have[:len(have)-parts] {
				_ = os.Remove(filepath.Join(l.dir, partName(o)))
			}
		}
	}
	n, err := l.f.WriteAt(b, l.size)
	if err != nil {
		_ = l.f.Truncate(l.size) // half a piece would shift everything after it
		return err
	}
	l.size += int64(n)
	l.off += int64(n)
	return nil
}

// OpenLog goes on with a log at the place off. What stands after it is cut away.
func OpenLog(dir string, off int64) (*Log, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	have, err := list(dir)
	if err != nil {
		return nil, err
	}
	l := &Log{dir: dir, off: off}
	for i := len(have) - 1; i >= 0; i-- {
		name := filepath.Join(dir, partName(have[i]))
		if have[i] >= off && off > 0 || have[i] > off {
			if err := os.Remove(name); err != nil {
				return nil, err
			}
			continue
		}
		f, err := os.OpenFile(name, os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		l.f, l.size = f, off-have[i]
		return l, f.Truncate(l.size)
	}
	return l, nil
}

// Off is the place after the last byte.
func (l *Log) Off() int64 { return l.off }

// Close closes the last part.
func (l *Log) Close() {
	if l.f != nil {
		_ = l.f.Close()
	}
}

// Put adds bytes or returns an error and adds nothing.
func (l *Log) Put(b []byte) error { return l.put(b) }

func (l *Log) write(b []byte) {
	if l.lost > 0 {
		if l.put(fmt.Appendf(nil, "\x18\x1b[0m\r\n[%d bytes of output are missing here: they could not be written to the disk]\r\n", l.lost)) != nil {
			l.lost, l.all = l.lost+int64(len(b)), l.all+int64(len(b))
			return
		}
		l.lost = 0
	}
	if l.put(b) != nil {
		l.lost, l.all = l.lost+int64(len(b)), l.all+int64(len(b))
	}
}

func list(dir string) ([]int64, error) {
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := []int64{}
	for _, e := range es {
		if n, err := strconv.ParseInt(strings.TrimLeft(e.Name(), "0")+"", 10, 64); err == nil {
			out = append(out, n)
		} else if strings.Trim(e.Name(), "0") == "" {
			out = append(out, 0)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

// Read returns up to most bytes of the output from a place on. When that place is already forgotten, it begins later
// and says how many bytes were skipped.
func Read(dir string, off int64, most int) (b []byte, skipped int64, err error) {
	dir = filepath.Join(dir, "out")
	have, err := list(dir)
	if errors.Is(err, os.ErrNotExist) || err == nil && len(have) == 0 {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	if off < have[0] {
		skipped, off = have[0]-off, have[0]
	}
	i := sort.Search(len(have), func(i int) bool { return have[i] > off }) - 1
	for ; i < len(have) && len(b) < most; i++ {
		f, err := os.Open(filepath.Join(dir, partName(have[i])))
		if err != nil {
			return b, skipped, err
		}
		p := make([]byte, most-len(b))
		n, _ := f.ReadAt(p, off-have[i])
		_ = f.Close()
		b, off = append(b, p[:n]...), off+int64(n)
		if i+1 < len(have) && off < have[i+1] && n < len(p) {
			break
		}
	}
	return b, skipped, nil
}

// Size is the place after the last byte.
func Size(dir string) int64 {
	dir = filepath.Join(dir, "out")
	have, _ := list(dir)
	if len(have) == 0 {
		return 0
	}
	last := have[len(have)-1]
	st, err := os.Stat(filepath.Join(dir, partName(last)))
	if err != nil {
		return last
	}
	return last + st.Size()
}
