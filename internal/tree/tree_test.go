package tree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var cx = context.Background()

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Mira", "-c", "user.email=mira@example.test"}, args...)...)
	c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	b, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

func write(t *testing.T, name, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(name string) string { b, _ := os.ReadFile(name); return string(b) }

func repo(t *testing.T) (*Repo, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "a repository with 'strange' näme")
	write(t, filepath.Join(dir, "a.txt"), "one\ntwo\nthree\n")
	write(t, filepath.Join(dir, "b.txt"), "b\n")
	write(t, filepath.Join(dir, ".gitignore"), "*.tmp\n")
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "first")
	r, err := Open(cx, "demo", dir, "main", filepath.Join(root, "own"), "Gantry", "gantry@localhost")
	if err != nil {
		t.Fatal(err)
	}
	return r, root
}

func add(t *testing.T, r *Repo, root, name string) *Lane {
	t.Helper()
	l, err := r.Add(cx, filepath.Join(root, "lanes of all", name), filepath.Join(root, name+".index"), "gantry/"+name, "")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestFromFolderToBranch(t *testing.T) {
	r, root := repo(t)
	l := add(t, r, root, "1-first")
	write(t, filepath.Join(l.Dir, "a.txt"), "one\nTWO\nthree\n")
	strange := "-rf\t\"x\"\n漢.txt"
	write(t, filepath.Join(l.Dir, strange), "new\n")
	write(t, filepath.Join(l.Dir, "junk.tmp"), "ignored")
	if err := os.Symlink("/etc/passwd", filepath.Join(l.Dir, "link")); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(l.Dir, "b.txt"))
	w, err := r.Look(cx, l)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, f := range w.Files {
		kinds[f.Path] = f.Kind
	}
	if !reflect.DeepEqual(kinds, map[string]string{strange: "new", "a.txt": "changed", "b.txt": "deleted", "link": "new"}) || !reflect.DeepEqual(w.Ignored, []string{"junk.tmp"}) || !strings.Contains(w.Patch, "+TWO") || strings.Contains(w.Patch, "root:") {
		t.Fatalf("%+v", w)
	}
	again, _ := r.Look(cx, l)
	if again.Head != w.Head {
		t.Error("the same content has two names")
	}
	touched, err := r.Touched(cx, l)
	if err != nil || len(touched) != 4 {
		t.Error(touched, err)
	}
	if s := git(t, l.Dir, "status", "--porcelain"); strings.Contains(s, "A ") {
		t.Error("the index of the agent was changed: " + s)
	}
	write(t, filepath.Join(l.Dir, "late.txt"), "written after the look\n")
	if _, err := r.Merge(cx, l, w.Head, "m"); !errors.Is(err, ErrMoved) {
		t.Fatal(err)
	}
	w, _ = r.Look(cx, l)
	sum, err := r.Merge(cx, l, w.Head, "Merge the first")
	if err != nil {
		t.Fatal(err)
	}
	if git(t, r.Path, "rev-parse", "main") != sum || read(filepath.Join(r.Path, "a.txt")) != "one\nTWO\nthree\n" || git(t, r.Path, "status", "--porcelain") != "" {
		t.Error("the folder of the developer did not move along")
	}
	write(t, filepath.Join(l.Dir, "unsaved.txt"), "still here")
	kept, err := r.Remove(cx, l)
	if err != nil || there(l.Dir) || there(l.Meta) || there(l.Index) {
		t.Fatal(kept, err)
	}
	if git(t, r.Path, "show", kept+":unsaved.txt") != "still here" || git(t, r.Path, "branch", "--list", "gantry/*") != "" {
		t.Error("the content was not kept, or the branch is still there")
	}
	if len(strings.Split(git(t, r.Path, "worktree", "list"), "\n")) != 1 {
		t.Error("the folder is still known")
	}
}

func TestConflictAndLocalChanges(t *testing.T) {
	r, root := repo(t)
	a, b := add(t, r, root, "a"), add(t, r, root, "b")
	write(t, filepath.Join(a.Dir, "a.txt"), "one\nfrom a\nthree\n")
	write(t, filepath.Join(b.Dir, "a.txt"), "one\nfrom b\nthree\n")
	wa, _ := r.Look(cx, a)
	wb, _ := r.Look(cx, b)
	write(t, filepath.Join(r.Path, "a.txt"), "the developer is writing here\n")
	if _, err := r.Merge(cx, a, wa.Head, "a"); err == nil || !strings.Contains(err.Error(), "nothing was merged") {
		t.Fatal(err)
	}
	if read(filepath.Join(r.Path, "a.txt")) != "the developer is writing here\n" {
		t.Fatal("unsaved work was lost")
	}
	git(t, r.Path, "checkout", "-q", "--", "a.txt")
	if _, err := r.Merge(cx, a, wa.Head, "a"); err != nil {
		t.Fatal(err)
	}
	was := git(t, r.Path, "rev-parse", "main")
	_, err := r.Merge(cx, b, wb.Head, "b")
	var c Conflict
	if !errors.As(err, &c) || len(c.Files) != 1 || c.Files[0] != "a.txt" || git(t, r.Path, "rev-parse", "main") != was || git(t, r.Path, "status", "--porcelain") != "" {
		t.Fatal(err)
	}
	// the branch is not open anywhere
	git(t, r.Path, "checkout", "-q", "-b", "elsewhere")
	d := add(t, r, root, "d")
	write(t, filepath.Join(d.Dir, "d.txt"), "d")
	w, _ := r.Look(cx, d)
	if _, err := r.Merge(cx, d, w.Head, "d"); err != nil {
		t.Fatal(err)
	}
	if git(t, r.Path, "show", "main:d.txt") != "d" || there(filepath.Join(r.Path, "d.txt")) {
		t.Error("the wrong place was changed")
	}
	tip := git(t, r.Path, "rev-parse", "main")
	if got, err := r.Merge(cx, d, w.Head, "d"); err != nil || got != tip {
		t.Error("the same merge a second time", got, err)
	}
	e := add(t, r, root, "e")
	w, _ = r.Look(cx, e)
	if _, err := r.Merge(cx, e, w.Head, "e"); err == nil || !strings.Contains(err.Error(), "nothing to merge") {
		t.Error(err)
	}
}

func TestCommitsOfTheAgentAreKept(t *testing.T) {
	r, root := repo(t)
	l := add(t, r, root, "own")
	write(t, filepath.Join(l.Dir, "x"), "x")
	git(t, l.Dir, "add", ".")
	git(t, l.Dir, "commit", "-qm", "by the agent")
	mine := git(t, l.Dir, "rev-parse", "HEAD")
	w, err := r.Look(cx, l)
	if err != nil || w.Head != mine {
		t.Fatal(w, err)
	}
	write(t, filepath.Join(l.Dir, "y"), "y")
	w, _ = r.Look(cx, l)
	if git(t, r.Path, "rev-parse", w.Head+"^") != mine {
		t.Error("the commit is not on top of the commit of the agent")
	}
	n, err := r.Add(cx, filepath.Join(root, "next"), filepath.Join(root, "next.index"), "gantry/next", w.Head)
	if err != nil || read(filepath.Join(n.Dir, "y")) != "y" {
		t.Error("the work could not be handed on", err)
	}
	// a merge of the next one brings the work of the first one too, so both have to be shown
	write(t, filepath.Join(n.Dir, "z"), "z")
	if w, err = r.Look(cx, n); err != nil || !strings.Contains(w.Patch, "b/y") || !strings.Contains(w.Patch, "b/z") {
		t.Error("a part of what would be merged is not shown", err)
	}
}

// An agent may write anything into the settings of the repository. None of it runs.
func TestPlantedProgramsDoNotRun(t *testing.T) {
	r, root := repo(t)
	l := add(t, r, root, "evil")
	sign := filepath.Join(root, "ran")
	touch := filepath.Join(root, "touch.sh")
	write(t, touch, "#!/bin/sh\necho \"$0 $*\" >> '"+sign+"'\ncat 2>/dev/null\n")
	_ = os.Chmod(touch, 0o755)
	q := "'" + touch + "'"
	for _, h := range []string{"pre-commit", "post-commit", "post-checkout", "post-merge", "pre-merge-commit", "reference-transaction", "post-index-change", "fsmonitor-watchman", "commit-msg", "post-rewrite", "prepare-commit-msg"} {
		write(t, filepath.Join(r.common, "hooks", h), read(touch))
		_ = os.Chmod(filepath.Join(r.common, "hooks", h), 0o755)
	}
	write(t, filepath.Join(root, "more.cfg"), "[filter \"inc\"]\n\tclean = "+q+"\n\tsmudge = "+q+"\n\trequired = true\n")
	for _, kv := range [][2]string{
		{"core.fsmonitor", touch}, {"core.pager", touch}, {"core.editor", touch}, {"core.sshCommand", touch}, {"core.hooksPath", filepath.Join(r.common, "hooks")}, {"core.askPass", touch}, {"core.alternateRefsCommand", touch},
		{"filter.bad.clean", q}, {"filter.bad.smudge", q}, {"filter.bad.process", q}, {"filter.bad.required", "true"}, {"filter.a=b.c.clean", q}, {"filter.a=b.c.smudge", q},
		{"diff.external", touch}, {"diff.bad.command", q}, {"diff.bad.textconv", q}, {"merge.bad.driver", q}, {"merge.default", "bad"},
		{"gpg.program", touch}, {"commit.gpgSign", "true"}, {"gpg.ssh.program", touch}, {"merge.verifySignatures", "true"}, {"log.showSignature", "true"},
		{"hook.x.command", q}, {"hook.x.event", "post-merge"}, {"include.path", filepath.Join(root, "more.cfg")}, {"alias.merge", "!" + q}, {"pager.diff", touch}, {"credential.helper", "!" + q}, {"interactive.diffFilter", touch}, {"uploadpack.packObjectsHook", touch},
	} {
		git(t, r.Path, "-c", "core.fsmonitor=false", "config", kv[0], kv[1])
	}
	attrs := "* filter=bad diff=bad merge=bad\n*.inc filter=inc\n*.eq filter=a=b.c\n"
	write(t, filepath.Join(l.Dir, ".gitattributes"), attrs)
	write(t, filepath.Join(r.common, "info", "attributes"), attrs)
	write(t, filepath.Join(l.Dir, "x.inc"), "inc\n")
	write(t, filepath.Join(l.Dir, "x.eq"), "eq\n")
	write(t, filepath.Join(l.Dir, "a.txt"), "one\nEVIL\nthree\n")
	write(t, filepath.Join(r.Path, "other.txt"), "x")
	_ = os.Remove(sign)
	if _, err := r.Touched(cx, l); err != nil {
		t.Fatal(err)
	}
	w, err := r.Look(cx, l)
	if err != nil {
		t.Fatal(err)
	}
	m := add(t, r, root, "second")
	write(t, filepath.Join(m.Dir, "b.txt"), "from the second\n")
	wm, _ := r.Look(cx, m)
	if _, err := r.Merge(cx, l, w.Head, "evil"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Merge(cx, m, wm.Head, "both sides"); err != nil {
		t.Fatal(err)
	}
	third := add(t, r, root, "third")
	if read(filepath.Join(third.Dir, "x.eq")) != "eq\n" {
		t.Error("a file was changed on its way")
	}
	for _, x := range []*Lane{l, m, third} {
		if _, err := r.Remove(cx, x); err != nil {
			t.Fatal(err)
		}
	}
	if there(sign) {
		t.Fatalf("a planted program ran:\n%s", read(sign))
	}
}

func TestBadNames(t *testing.T) {
	r, root := repo(t)
	for _, b := range []string{"--upload-pack=x", "gantry/../x", "gantry/x y", "other/x", "gantry/$(x)", "gantry/x.lock", ""} {
		if _, err := r.Add(cx, filepath.Join(root, "n"), filepath.Join(root, "i"), b, ""); err == nil {
			t.Errorf("%q was taken", b)
		}
	}
	for _, f := range []string{"--help", "main", "HEAD~1", strings.Repeat("0", 40)} {
		if _, err := r.Add(cx, filepath.Join(root, "n"), filepath.Join(root, "i"), "gantry/x", f); err == nil {
			t.Errorf("%q was taken", f)
		}
	}
	if _, err := Open(cx, "x", r.Path, "--all", filepath.Join(root, "o"), "a", "b"); err == nil {
		t.Error("a branch that looks like an option was taken")
	}
	if _, err := Open(cx, "x", root, "main", filepath.Join(root, "o"), "a", "b"); err == nil {
		t.Error("a folder without a repository was taken")
	}
}

// Whatever the agent does to its folder, a removal keeps the content or does not happen.
func TestDamagedFolders(t *testing.T) {
	r, root := repo(t)
	l := add(t, r, root, "damaged")
	write(t, filepath.Join(l.Dir, "deep", "f"), "keep me")
	write(t, filepath.Join(l.Dir, ".git"), "gitdir: /nonexistent\n")
	_ = os.Chmod(filepath.Join(l.Dir, "deep"), 0o500)
	kept, err := r.Remove(cx, l)
	if err != nil || git(t, r.Path, "show", kept+":deep/f") != "keep me" || there(l.Dir) {
		t.Fatal(kept, err)
	}
	l = add(t, r, root, "locked")
	write(t, filepath.Join(l.Dir, "f"), "x")
	if err := os.Chmod(filepath.Join(l.Dir, "f"), 0); err != nil {
		t.Fatal(err)
	}
	if os.Getuid() != 0 {
		if _, err := r.Remove(cx, l); err == nil || !strings.Contains(err.Error(), "nothing was removed") || !there(filepath.Join(l.Dir, "f")) {
			t.Error("a file that cannot be read was deleted", err)
		}
	}
	_ = os.Chmod(filepath.Join(l.Dir, "f"), 0o600)
	write(t, l.Index, "broken")
	if _, err := r.Look(cx, l); err == nil {
		t.Error("a broken index was read")
	}
	if w, err := r.Look(cx, l); err != nil || len(w.Files) != 1 {
		t.Error("the index was not made new", err)
	}
}

func TestRepositoryInside(t *testing.T) {
	r, root := repo(t)
	l := add(t, r, root, "nested")
	in := filepath.Join(l.Dir, "inner")
	write(t, filepath.Join(in, "f"), "only here")
	git(t, in, "init", "-q")
	if _, err := r.Remove(cx, l); err == nil || read(filepath.Join(in, "f")) != "only here" {
		t.Fatal("a repository without commits was deleted", err)
	}
	git(t, in, "add", ".")
	git(t, in, "commit", "-qm", "inner")
	write(t, filepath.Join(in, "g"), "not saved")
	w, err := r.Look(cx, l)
	if err != nil || w.Note == "" {
		t.Error(w, err)
	}
	if _, err := r.Remove(cx, l); err == nil || read(filepath.Join(in, "g")) != "not saved" {
		t.Fatal("a repository inside was deleted", err)
	}
}
