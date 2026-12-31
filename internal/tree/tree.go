// Package tree gives every agent its own folder of a repository, compares it, brings it back and puts it away.
//
// Agents can write to the settings of the repository they work in. So Git is always called in a way that runs nothing
// a repository names: no hooks, no filters, no programs for comparing or merging, no signatures, no network. Whatever
// can be done without the settings of the repository is done with a private set of settings.
package tree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/dorothy-ai-alternative-source-code/internal/wire"
)

// Repo is a repository of the developer.
type Repo struct {
	Name string // as in the runner's file
	Path string // the folder the developer uses, or a bare repository
	Base string // branch to begin with and to merge into

	common string // where its data lies
	own    string // private settings
	who    []string
	mu     sync.Mutex
}

// Lane is one folder with its branch.
type Lane struct {
	Dir    string `json:"dir"`
	Branch string `json:"branch"`
	Base   string `json:"base"` // commit it is compared with: where it left the base branch
	Meta   string `json:"meta"` // where Git keeps the data of this folder
	Index  string `json:"index"`
	// the last commit made of the content, so that the same content has the same name
	Tree   string `json:"tree"`
	Parent string `json:"parent"`
	Head   string `json:"head"`
}

// Limits of what is kept from a folder.
const (
	mostUntracked = 300 << 20
	mostTime      = 5 * time.Minute
)

var firm = []string{"-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "-c", "core.attributesFile=" + os.DevNull, "-c", "core.pager=cat", "-c", "core.quotePath=true", "-c", "core.autocrlf=false", "-c", "protocol.allow=never", "-c", "submodule.recurse=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "commit.gpgSign=false", "-c", "merge.verifySignatures=false", "-c", "merge.autoStash=false", "-c", "credential.helper=", "-c", "diff.noprefix=false", "-c", "diff.mnemonicPrefix=false", "-c", "diff.external=", "-c", "advice.detachedHead=false", "-c", "core.sparseCheckout=false", "-c", "checkout.workers=1"}

type result struct {
	out  string
	code int
}

type limited struct {
	b    bytes.Buffer
	most int
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.most - l.b.Len(); room > 0 {
		l.b.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// call runs Git with the given settings folder and work folder.
func (r *Repo) call(cx context.Context, dir string, env []string, in string, most int, args ...string) (result, error) {
	cx, cancel := context.WithTimeout(cx, mostTime)
	defer cancel()
	c := exec.CommandContext(cx, "git", append(append([]string{}, firm...), args...)...)
	c.Dir = dir
	c.Env = append(append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.DevNull, "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_ATTR_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1", "GIT_LITERAL_PATHSPECS=1", "GIT_ALLOW_PROTOCOL=none", "GIT_OPTIONAL_LOCKS=0", "GIT_EDITOR=true"}, r.who...), env...)
	c.Stdin = strings.NewReader(in)
	c.WaitDelay = 5 * time.Second
	out, bad := &limited{most: max(most, 1<<20)}, &limited{most: 4 << 10}
	c.Stdout, c.Stderr = out, bad
	err := c.Run()
	res := result{out: out.b.String()}
	var ex *exec.ExitError
	if errors.As(err, &ex) {
		res.code = ex.ExitCode()
	}
	if err != nil {
		if cx.Err() != nil {
			return res, errors.New("git took too long")
		}
		why := strings.TrimSpace(bad.b.String())
		if why == "" {
			why = err.Error()
		}
		word := ""
		for _, a := range args {
			if !strings.HasPrefix(a, "-") {
				word = a
				break
			}
		}
		return res, fmt.Errorf("git %s: %s", word, why)
	}
	return res, nil
}

// inside runs Git with the settings of the repository itself, after everything in them that names a program was taken out.
func (r *Repo) inside(cx context.Context, dir string, args ...string) (result, error) {
	o, err := r.call(cx, r.common, nil, "", 4<<20, "--git-dir="+r.common, "config", "--includes", "--name-only", "-z", "--list")
	if err != nil {
		return o, err
	}
	env, n := []string{}, 0
	set := func(k, v string) {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", n, k), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n, v))
		n++
	}
	seen := map[string]bool{}
	for _, k := range strings.Split(o.out, "\x00") {
		first, _, _ := strings.Cut(k, ".")
		last := k[strings.LastIndexByte(k, '.')+1:]
		if seen[k] || first == k {
			continue
		}
		seen[k] = true
		switch strings.ToLower(first) + "." + strings.ToLower(last) {
		case "filter.clean", "filter.smudge", "filter.process", "diff.command", "diff.textconv", "merge.driver", "hook.command", "hook.event", "remote.uploadpack", "remote.receivepack", "remote.vcs":
			set(k, "")
		case "filter.required", "remote.promisor", "hook.enabled":
			set(k, "false")
		}
	}
	set("extensions.worktreeConfig", "false")
	env = append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(n))
	return r.call(cx, dir, env, "", 0, args...)
}

const ownSettings = "[core]\n\trepositoryformatversion = 0\n\tbare = true\n"

// private runs Git with settings of our own on the data of the repository.
func (r *Repo) private(cx context.Context, env []string, in string, most int, args ...string) (result, error) {
	if b, err := os.ReadFile(filepath.Join(r.own, "config")); err != nil || string(b) != ownSettings {
		if err := os.WriteFile(filepath.Join(r.own, "config"), []byte(ownSettings), 0o600); err != nil {
			return result{}, err
		}
	}
	env = append(env, "GIT_OBJECT_DIRECTORY="+filepath.Join(r.common, "objects"))
	if s := filepath.Join(r.common, "shallow"); there(s) {
		env = append(env, "GIT_SHALLOW_FILE="+s)
	}
	return r.call(cx, r.own, env, in, most, append([]string{"--git-dir=" + r.own}, args...)...)
}

func there(p string) bool { _, err := os.Lstat(p); return err == nil }

// Open looks at a repository. The folder own keeps the private settings.
func Open(cx context.Context, name, path, base, own, who, mail string) (*Repo, error) {
	if !wire.GoodBranch(base) {
		return nil, fmt.Errorf("the branch %q cannot be used", base)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	r := &Repo{Name: name, Path: real, Base: base, own: own, who: []string{"GIT_AUTHOR_NAME=" + who, "GIT_AUTHOR_EMAIL=" + mail, "GIT_COMMITTER_NAME=" + who, "GIT_COMMITTER_EMAIL=" + mail}}
	o, err := r.call(cx, real, nil, "", 0, "-C", real, "rev-parse", "--path-format=absolute", "--git-common-dir", "--show-object-format")
	if err != nil {
		return nil, fmt.Errorf("%s is not a Git repository that can be used: %w", path, err)
	}
	common, format, _ := strings.Cut(strings.TrimSuffix(o.out, "\n"), "\n")
	if format != "sha1" {
		return nil, fmt.Errorf("the repository %s uses the format %s; only sha1 is supported", name, format)
	}
	r.common = common
	for _, d := range []string{"refs", "objects"} {
		if err := os.MkdirAll(filepath.Join(own, d), 0o700); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(filepath.Join(own, "HEAD"), []byte("ref: refs/heads/none\n"), 0o600); err != nil {
		return nil, err
	}
	if _, err := r.tip(cx); err != nil {
		return nil, fmt.Errorf("the branch %s of %s: %w", base, name, err)
	}
	return r, nil
}

func (r *Repo) ref(cx context.Context, name string) (string, error) {
	o, err := r.inside(cx, r.common, "--git-dir="+r.common, "rev-parse", "--verify", "--end-of-options", name+"^{commit}")
	s := strings.TrimSpace(o.out)
	if err == nil && !wire.GoodSum(s) {
		err = errors.New("it does not name a commit")
	}
	return s, err
}

func (r *Repo) tip(cx context.Context) (string, error) { return r.ref(cx, "refs/heads/"+r.Base) }

func (r *Repo) set(cx context.Context, ref, to, from string) error {
	args := []string{"--git-dir=" + r.common, "update-ref", "-m", "gantry", ref, to}
	if from != "" {
		args = append(args, from)
	}
	_, err := r.inside(cx, r.common, args...)
	return err
}

// Add makes a folder with a new branch. From is the commit to begin with; empty means the newest of the base.
func (r *Repo) Add(cx context.Context, dir, index, branch, from string) (*Lane, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !wire.GoodBranch(branch) || !strings.HasPrefix(branch, wire.BranchRoot) {
		return nil, fmt.Errorf("the branch %q cannot be used", branch)
	}
	if from == "" {
		tip, err := r.tip(cx)
		if err != nil {
			return nil, err
		}
		from = tip
	} else if !wire.GoodSum(from) {
		return nil, errors.New("the commit to begin with is not a full name")
	} else if _, err := r.ref(cx, from); err != nil {
		return nil, fmt.Errorf("the commit to begin with is not in this repository: %w", err)
	}
	base := from // a person has to see everything that a merge would bring, also what an earlier agent did
	tip, err := r.tip(cx)
	if err != nil {
		return nil, err
	}
	if from != tip {
		o, err := r.private(cx, nil, "", 0, "merge-base", tip, from)
		if base = strings.TrimSpace(o.out); err != nil || !wire.GoodSum(base) {
			return nil, fmt.Errorf("the commit to begin with has nothing in common with %s", r.Base)
		}
	}
	if there(dir) {
		return nil, errors.New("the folder is there already")
	}
	if _, err := r.inside(cx, r.common, "--git-dir="+r.common, "worktree", "add", "-q", "--no-track", "-b", branch, "--", dir, from); err != nil {
		return nil, err
	}
	// read before any foreign program has run in the folder
	b, err := os.ReadFile(filepath.Join(dir, ".git"))
	if err != nil {
		return nil, err
	}
	meta := strings.TrimSpace(strings.TrimPrefix(string(b), "gitdir: "))
	if filepath.Dir(meta) != filepath.Join(r.common, "worktrees") {
		return nil, errors.New("Git has put the data of the folder in an unknown place")
	}
	return &Lane{Dir: dir, Branch: branch, Base: base, Meta: meta, Index: index}, nil
}

func (r *Repo) work(cx context.Context, l *Lane, args ...string) (result, error) {
	return r.private(cx, []string{"GIT_INDEX_FILE=" + l.Index, "GIT_WORK_TREE=" + l.Dir}, "", 32<<20, append([]string{"-C", l.Dir, "-c", "core.bare=false", "-c", "core.excludesFile=" + filepath.Join(r.common, "info", "exclude")}, args...)...)
}

// take reads the folder into our own index and returns the name of its content.
func (r *Repo) take(cx context.Context, l *Lane) (string, error) {
	if st, err := os.Lstat(l.Dir); err != nil || !st.IsDir() {
		return "", errors.New("the folder of the agent is gone")
	}
	if !there(l.Index) {
		if _, err := r.work(cx, l, "read-tree", l.Base); err != nil {
			return "", err
		}
	}
	o, err := r.work(cx, l, "ls-files", "-o", "--exclude-standard", "-z")
	if err != nil {
		_ = os.Remove(l.Index) // perhaps broken; the next look makes a new one
		return "", err
	}
	var size int64
	for _, f := range strings.Split(o.out, "\x00") {
		if st, err := os.Lstat(filepath.Join(l.Dir, f)); f != "" && err == nil && st.Mode().IsRegular() {
			size += st.Size()
		}
	}
	if size > mostUntracked {
		return "", fmt.Errorf("the agent has made %d MB of new files, more than is kept in Git here (%d MB); look at the folder on the machine", size>>20, int64(mostUntracked)>>20)
	}
	if _, err := r.work(cx, l, "add", "-A", "--", "."); err != nil {
		_ = os.Remove(l.Index)
		_ = os.Remove(l.Index + ".lock")
		return "", err
	}
	o, err = r.work(cx, l, "write-tree")
	return strings.TrimSpace(o.out), err
}

// files lists what differs from the beginning.
func (r *Repo) files(cx context.Context, base, now string) ([]wire.File, error) {
	args := func(x string) []string {
		return []string{"diff-tree", "-r", "--no-renames", "--no-ext-diff", "--no-textconv", x, "-z", base, now, "--"}
	}
	a, err := r.private(cx, nil, "", 8<<20, args("--name-status")...)
	if err != nil {
		return nil, err
	}
	b, err := r.private(cx, nil, "", 8<<20, args("--numstat")...)
	if err != nil {
		return nil, err
	}
	at, out := map[string]int{}, []wire.File{}
	p := strings.Split(a.out, "\x00")
	for i := 0; i+1 < len(p); i += 2 {
		kind := "changed"
		switch p[i] {
		case "A":
			kind = "new"
		case "D":
			kind = "deleted"
		}
		at[p[i+1]] = len(out)
		out = append(out, wire.File{Path: p[i+1], Kind: kind})
	}
	for _, l := range strings.Split(b.out, "\x00") {
		if f := strings.SplitN(l, "\t", 3); len(f) == 3 {
			if i, ok := at[f[2]]; ok {
				out[i].Add, _ = strconv.Atoi(f[0])
				out[i].Del, _ = strconv.Atoi(f[1])
			}
		}
	}
	return out, nil
}

// Touched lists the files that differ from the beginning.
func (r *Repo) Touched(cx context.Context, l *Lane) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now, err := r.take(cx, l)
	if err != nil {
		return nil, err
	}
	fs, err := r.files(cx, l.Base, now)
	out := []string{}
	for _, f := range fs {
		if len(out) == wire.MostFiles {
			break
		}
		out = append(out, strings.ToValidUTF8(f.Path, "�"))
	}
	return out, err
}

// keep makes a commit of the content of the folder and holds it under a name of ours.
func (r *Repo) keep(cx context.Context, l *Lane) (string, error) {
	now, err := r.take(cx, l)
	if err != nil {
		return "", err
	}
	parent := l.Base
	// where the agent itself has got to, if it made commits
	if b, err := os.ReadFile(filepath.Join(l.Meta, "HEAD")); err == nil {
		h := strings.TrimSpace(string(b))
		if ref, ok := strings.CutPrefix(h, "ref: "); ok && strings.HasPrefix(ref, "refs/heads/") {
			h = ref
		} else if !wire.GoodSum(h) {
			h = ""
		}
		if h != "" {
			if c, err := r.ref(cx, h); err == nil {
				parent = c
			}
		}
	}
	if l.Head != "" && l.Tree == now && l.Parent == parent {
		return l.Head, nil
	}
	head := parent
	o, err := r.private(cx, nil, "", 0, "rev-parse", "--verify", parent+"^{tree}")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(o.out) != now {
		if o, err = r.private(cx, nil, "Work of "+l.Branch+"\n", 0, "commit-tree", now, "-p", parent, "-F", "-"); err != nil {
			return "", err
		}
		head = strings.TrimSpace(o.out)
	}
	if err := r.set(cx, "refs/gantry/seen/"+strings.TrimPrefix(l.Branch, wire.BranchRoot), head, ""); err != nil {
		return "", err
	}
	l.Tree, l.Parent, l.Head = now, parent, head
	return head, nil
}

// Look compares the folder with its beginning.
func (r *Repo) Look(cx context.Context, l *Lane) (*wire.Work, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	head, err := r.keep(cx, l)
	if err != nil {
		return nil, err
	}
	w := &wire.Work{Base: l.Base, Head: head}
	if w.Files, err = r.files(cx, l.Base, head); err != nil {
		return nil, err
	}
	o, err := r.private(cx, nil, "", wire.MostPatch+1, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-color", "--submodule=short", "--unified=3", "--inter-hunk-context=0", "--src-prefix=a/", "--dst-prefix=b/", l.Base, head, "--")
	if err != nil {
		return nil, err
	}
	if w.Patch = o.out; len(w.Patch) > wire.MostPatch {
		w.Cut = true
		w.Patch = w.Patch[:strings.LastIndexByte(w.Patch[:wire.MostPatch], '\n')+1]
	}
	w.Patch = strings.ToValidUTF8(w.Patch, "�")
	if in, err := r.nested(cx, l); err == nil && in != "" {
		w.Note = fmt.Sprintf("%q holds a repository of its own; its files are not part of this comparison. ", in)
	}
	if len(w.Files) > wire.MostFiles {
		w.Note += fmt.Sprintf("%d files were changed; the first %d are listed", len(w.Files), wire.MostFiles)
		w.Files = w.Files[:wire.MostFiles]
	}
	for i := range w.Files {
		w.Files[i].Path = strings.ToValidUTF8(w.Files[i].Path, "�")
	}
	if o, err = r.work(cx, l, "ls-files", "-o", "-i", "--exclude-standard", "--directory", "-z"); err == nil {
		for _, f := range strings.Split(strings.TrimSuffix(o.out, "\x00"), "\x00") {
			if f != "" && len(w.Ignored) < 20 {
				w.Ignored = append(w.Ignored, strings.ToValidUTF8(f, "�"))
			}
		}
	}
	return w, nil
}

// Conflict lists files that cannot be put together without a person.
type Conflict struct{ Files []string }

func (c Conflict) Error() string {
	return "both sides have changed the same places in " + strings.Join(c.Files, ", ") + "; nothing was changed"
}

// ErrMoved means that the folder is not what was looked at any more.
var ErrMoved = errors.New("the folder has changed since it was looked at; compare it once more, nothing was merged")

// Merge brings the content that a person has seen into the base branch.
func (r *Repo) Merge(cx context.Context, l *Lane, seen, message string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	head, err := r.keep(cx, l)
	if err != nil {
		return "", err
	}
	if !wire.GoodSum(seen) || head != seen {
		return "", ErrMoved
	}
	tip, err := r.tip(cx)
	if err != nil {
		return "", err
	}
	if head == l.Base {
		return "", errors.New("there is nothing to merge: the agent has changed nothing")
	}
	if _, err := r.private(cx, nil, "", 0, "merge-base", "--is-ancestor", head, tip); err == nil {
		return tip, nil // done before, perhaps by the same order just before a power cut
	}
	o, err := r.private(cx, nil, "", 4<<20, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", tip, head)
	parts := strings.Split(strings.TrimSuffix(o.out, "\x00"), "\x00")
	if o.code == 1 && len(parts) > 1 {
		files := []string{}
		for _, f := range parts[1:] {
			if f != "" && len(files) < 20 {
				files = append(files, strings.ToValidUTF8(f, "�"))
			}
		}
		sort.Strings(files)
		return "", Conflict{Files: files}
	}
	if err != nil {
		return "", err
	}
	if !wire.GoodSum(parts[0]) {
		return "", errors.New("Git gave no result")
	}
	was, err := r.private(cx, nil, "", 0, "rev-parse", "--verify", tip+"^{tree}")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(was.out) == parts[0] {
		return "", errors.New("there is nothing to merge: the branch has all of it already")
	}
	if o, err = r.private(cx, nil, message+"\n", 0, "commit-tree", parts[0], "-p", tip, "-p", head, "-F", "-"); err != nil {
		return "", err
	}
	next := strings.TrimSpace(o.out)
	folder, meta, err := r.folder(cx)
	if err != nil {
		return "", err
	}
	if folder == "" {
		return next, r.set(cx, "refs/heads/"+r.Base, next, tip)
	}
	// the branch is open in a folder: its files move along, and Git refuses when that would overwrite something there
	if _, err := r.inside(cx, folder, "-C", folder, "--git-dir="+meta, "--work-tree="+folder, "merge", "-q", "--ff-only", "--no-autostash", "--no-stat", "--no-verify-signatures", next); err != nil {
		return "", fmt.Errorf("nothing was merged, because the folder where %s is open has changes of its own in the way: %w", r.Base, err)
	}
	if got, err := r.tip(cx); err != nil || got != next {
		return "", errors.New("the branch was moved by somebody else at the same moment; look at the repository")
	}
	return next, nil
}

// folder finds where the base branch is open.
func (r *Repo) folder(cx context.Context) (dir, meta string, err error) {
	o, err := r.inside(cx, r.common, "--git-dir="+r.common, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return "", "", err
	}
	for _, block := range strings.Split(o.out, "\x00\x00") {
		path, bare, here := "", false, false
		for _, l := range strings.Split(block, "\x00") {
			if v, ok := strings.CutPrefix(l, "worktree "); ok {
				path = v
			}
			bare = bare || l == "bare"
			here = here || l == "branch refs/heads/"+r.Base
		}
		if !here || bare || path == "" {
			continue
		}
		// a repository in which core.worktree was planted would name another folder; only what Git finds from the folder counts
		m, err := r.call(cx, path, nil, "", 0, "-C", path, "rev-parse", "--path-format=absolute", "--absolute-git-dir", "--git-common-dir", "--show-toplevel")
		f := strings.Split(strings.TrimSuffix(m.out, "\n"), "\n")
		if err != nil || len(f) != 3 || f[1] != r.common || f[2] != path {
			return "", "", fmt.Errorf("%s is open in a folder that cannot be read; nothing was merged", r.Base)
		}
		return path, f[0], nil
	}
	return "", "", nil
}

// nested finds a repository inside of the folder that has files in it. Git would keep only its name.
func (r *Repo) nested(cx context.Context, l *Lane) (string, error) {
	o, err := r.work(cx, l, "ls-files", "-s", "-z")
	if err != nil {
		return "", err
	}
	for _, e := range strings.Split(o.out, "\x00") {
		if _, path, ok := strings.Cut(e, "\t"); ok && strings.HasPrefix(e, "160000 ") {
			if es, _ := os.ReadDir(filepath.Join(l.Dir, path)); len(es) > 0 {
				return path, nil
			}
		}
	}
	return "", nil
}

// Remove puts everything of the folder into a commit that stays, and only then deletes the folder and its branch.
func (r *Repo) Remove(cx context.Context, l *Lane) (kept string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	name := strings.TrimPrefix(l.Branch, wire.BranchRoot)
	if there(l.Dir) {
		head, err := r.keep(cx, l)
		if err != nil {
			return "", fmt.Errorf("nothing was removed: %w", err)
		}
		if in, err := r.nested(cx, l); err != nil || in != "" {
			return "", errors.Join(err, fmt.Errorf("nothing was removed: %q holds a repository of its own, which Git does not keep with the rest; look at the folder on the machine", in))
		}
		kept = "refs/gantry/kept/" + name
		if err := r.set(cx, kept, head, ""); err != nil {
			return "", fmt.Errorf("nothing was removed: %w", err)
		}
		if got, err := r.ref(cx, kept); err != nil || got != head {
			return "", errors.New("nothing was removed: the commit could not be kept")
		}
	}
	if err := clear(l.Dir); err != nil {
		return kept, err
	}
	// the data of this folder only; other folders of the developer may just be out of reach
	if b, err := os.ReadFile(filepath.Join(l.Meta, "gitdir")); err == nil && filepath.Dir(l.Meta) == filepath.Join(r.common, "worktrees") && strings.TrimSpace(string(b)) == filepath.Join(l.Dir, ".git") {
		_ = os.RemoveAll(l.Meta)
	}
	_ = os.Remove(l.Index)
	for _, ref := range []string{"refs/heads/" + l.Branch, "refs/gantry/seen/" + name} {
		_, _ = r.inside(cx, r.common, "--git-dir="+r.common, "update-ref", "-d", ref)
	}
	return kept, nil
}

// clear deletes a folder without following links, also when a program has made parts of it read-only.
func clear(dir string) error {
	if os.RemoveAll(dir) == nil {
		return nil
	}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}
