// Package testkit holds test-side helpers: an isolated real-git fixture
// builder, an in-process command harness and an independent oracle. It uses
// plain git commands and file comparison only, never the tool's internals.
package testkit

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Repo is a real git repository inside an isolated temp tree with its own
// home, config and state directories and no system or user git config.
type Repo struct {
	T      testing.TB
	Root   string // temp root; nothing outside it may be touched
	Work   string // repository work tree
	Home   string
	Config string
	State  string

	env   []string
	clock int64
}

const baseTime = 1700000000

// New creates an initialised repository on branch main.
func New(t testing.TB) *Repo {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &Repo{
		T: t, Root: root,
		Work:   filepath.Join(root, "work"),
		Home:   filepath.Join(root, "home"),
		Config: filepath.Join(root, "config"),
		State:  filepath.Join(root, "state"),
	}
	for _, d := range []string{r.Work, r.Home, r.Config, r.State} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	r.env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + r.Home,
		"XDG_CONFIG_HOME=" + r.Config,
		"XDG_STATE_HOME=" + r.State,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"FILTER_BRANCH_SQUELCH_WARNING=1",
		"GIT_AUTHOR_NAME=Test Author",
		"GIT_AUTHOR_EMAIL=author@example.com",
		"GIT_COMMITTER_NAME=Test Committer",
		"GIT_COMMITTER_EMAIL=committer@example.com",
		"LC_ALL=C",
		"TZ=UTC",
	}
	// The tool spawns git with the process environment, so the isolation must
	// apply to the process too, not only to the fixture's own git calls.
	for _, kv := range r.env {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	r.Git("init", "-q", "-b", "main")
	return r
}

// Getenv returns a fixture environment variable, for injection into the tool.
func (r *Repo) Getenv(key string) string {
	for _, kv := range r.env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
}

// Guard reports an error when path (after resolving symlinks in its existing
// prefix) lies outside the fixture's temp root.
func (r *Repo) Guard(path string) error {
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(r.Work, path)
	}
	abs = filepath.Clean(abs)
	// Resolve the deepest existing ancestor so symlinks cannot escape.
	existing, rest := abs, ""
	for {
		if resolved, err := filepath.EvalSymlinks(existing); err == nil {
			abs = filepath.Join(resolved, rest)
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return fmt.Errorf("fixture guard: cannot resolve %q", path)
		}
		rest = filepath.Join(filepath.Base(existing), rest)
		existing = parent
	}
	if abs != r.Root && !strings.HasPrefix(abs, r.Root+string(filepath.Separator)) {
		return fmt.Errorf("fixture guard: %q is outside %q", path, r.Root)
	}
	return nil
}

func (r *Repo) mustGuard(path string) string {
	r.T.Helper()
	if err := r.Guard(path); err != nil {
		r.T.Fatal(err)
	}
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(r.Work, path)
}

func (r *Repo) run(dir string, extraEnv []string, args ...string) (string, error) {
	cmd := exec.CommandContext(context.Background(), "git", args...) //nolint:gosec // fixed binary, explicit args
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, r.env...), extraEnv...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, errb.String())
	}
	return out.String(), nil
}

// TryGit runs git in the work tree and returns its error.
func (r *Repo) TryGit(args ...string) (string, error) {
	r.T.Helper()
	r.mustGuard(r.Work)
	return r.run(r.Work, nil, args...)
}

// Git runs git in the work tree and fails the test on error.
func (r *Repo) Git(args ...string) string {
	r.T.Helper()
	out, err := r.TryGit(args...)
	if err != nil {
		r.T.Fatal(err)
	}
	return out
}

// GitIn runs git in another fixture directory (e.g. a bare remote).
func (r *Repo) GitIn(dir string, args ...string) string {
	r.T.Helper()
	out, err := r.run(r.mustGuard(dir), nil, args...)
	if err != nil {
		r.T.Fatal(err)
	}
	return out
}

// Write creates or replaces a regular file in the work tree.
func (r *Repo) Write(path, content string) { r.WriteMode(path, content, 0o644) }

// WriteMode is Write with an explicit permission mode.
func (r *Repo) WriteMode(path, content string, mode os.FileMode) {
	r.T.Helper()
	p := r.mustGuard(path)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		r.T.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		r.T.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		r.T.Fatal(err)
	}
}

// Symlink creates a symlink at path pointing to target.
func (r *Repo) Symlink(path, target string) {
	r.T.Helper()
	p := r.mustGuard(path)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		r.T.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		r.T.Fatal(err)
	}
}

// Remove deletes a file or directory tree from the work tree.
func (r *Repo) Remove(path string) {
	r.T.Helper()
	if err := os.RemoveAll(r.mustGuard(path)); err != nil {
		r.T.Fatal(err)
	}
}

// Commit stages everything and commits with the given message at the next
// fixed timestamp. Messages must be unique: the oracle identifies commits by
// author, committer, dates and message.
func (r *Repo) Commit(msg string) string {
	r.T.Helper()
	r.Git("add", "-A")
	return r.commit(msg, "--allow-empty")
}

// CommitEmpty creates a commit without staging anything.
func (r *Repo) CommitEmpty(msg string) string {
	r.T.Helper()
	return r.commit(msg, "--allow-empty")
}

func (r *Repo) commit(msg string, extra ...string) string {
	r.T.Helper()
	r.clock++
	date := fmt.Sprintf("%d +0000", baseTime+r.clock*60)
	_, err := r.run(r.Work, []string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date},
		append([]string{"commit", "-q", "-m", msg}, extra...)...)
	if err != nil {
		r.T.Fatal(err)
	}
	return strings.TrimSpace(r.Git("rev-parse", "HEAD"))
}

// Merge merges branch with a fixed-date merge commit.
func (r *Repo) Merge(msg string, branches ...string) string {
	r.T.Helper()
	r.clock++
	date := fmt.Sprintf("%d +0000", baseTime+r.clock*60)
	args := append([]string{"merge", "-q", "--no-ff", "-m", msg}, branches...)
	if _, err := r.run(r.Work, []string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date}, args...); err != nil {
		r.T.Fatal(err)
	}
	return strings.TrimSpace(r.Git("rev-parse", "HEAD"))
}

// NewBare creates a bare repository inside the fixture root and returns its path.
func (r *Repo) NewBare(name string) string {
	r.T.Helper()
	dir := filepath.Join(r.Root, name)
	r.mustGuard(dir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		r.T.Fatal(err)
	}
	r.GitIn(dir, "init", "-q", "--bare", "-b", "main")
	return dir
}
