// Package preflight decides whether a repository is in a state git-filter can
// rewrite safely. It only reads the repository.
package preflight

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/aaronflorey/git-filter/internal/git"
)

// Condition is one reason the run must refuse. Message says what is wrong and
// what to do about it; Refs names the offending refs where applicable.
type Condition struct {
	Message string
	Refs    []string
}

func (c Condition) String() string {
	if len(c.Refs) == 0 {
		return c.Message
	}
	return c.Message + ": " + strings.Join(c.Refs, ", ")
}

// Options are the inputs besides the repository itself.
type Options struct {
	// BackupDir is the configured backup directory; empty means not yet known.
	BackupDir string
}

// FromOpenError converts a git.Open failure that is a preflight condition (not
// a working tree, git too old) into that Condition.
func FromOpenError(err error) (Condition, bool) {
	switch {
	case errors.Is(err, git.ErrTooOld):
		return Condition{Message: err.Error() + "; upgrade git"}, true
	case errors.Is(err, git.ErrNotWorktree):
		return Condition{Message: "not inside a non-bare git working tree; run from a non-bare repository or pass -C <repository>"}, true
	}
	return Condition{}, false
}

// Check returns every blocking condition for the opened repository. An empty
// list means the repository may be rewritten.
func Check(ctx context.Context, g *git.Git, opts Options) ([]Condition, error) {
	var out []Condition

	gitDir, err := runLine(ctx, g, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}

	if m, err := ReadMarker(gitDir); err != nil {
		return nil, err
	} else if m != "" {
		out = append(out, Condition{Message: "an earlier run did not finish; put the repository back with `git filter restore` before running again"})
	}

	status, err := g.Run(ctx, "status", "--porcelain=v1", "-z", "--untracked-files=no")
	if err != nil {
		return nil, fmt.Errorf("preflight: %w", err)
	}
	if len(status) > 0 {
		out = append(out, Condition{Message: "tracked files are staged or modified; commit, stash or discard the changes"})
	}

	for _, p := range inProgress {
		if exists(filepath.Join(gitDir, p.path)) && (p.not == "" || !exists(filepath.Join(gitDir, p.not))) {
			out = append(out, Condition{Message: fmt.Sprintf("a %s is in progress; finish or abort it", p.name)})
		}
	}
	if exists(filepath.Join(gitDir, "rebase-apply", "applying")) {
		out = append(out, Condition{Message: "a patch application is in progress; finish it with `git am --continue` or abort with `git am --abort`"})
	}

	head, err := runLine(ctx, g, "rev-parse", "--symbolic-full-name", "HEAD")
	if err != nil {
		return nil, err
	}
	if head == "HEAD" {
		out = append(out, Condition{Message: "HEAD is detached; check out a branch"})
	}

	shallow, err := runLine(ctx, g, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return nil, err
	}
	if shallow == "true" {
		out = append(out, Condition{Message: "the repository is shallow; fetch the full history with `git fetch --unshallow`"})
	}

	cfg, err := g.Run(ctx, "config", "--list")
	if err != nil {
		return nil, fmt.Errorf("preflight: %w", err)
	}
	partial, sparse := false, false
	for _, line := range strings.Split(string(cfg), "\n") {
		k, v, _ := strings.Cut(line, "=")
		switch {
		case k == "extensions.partialclone", strings.HasPrefix(k, "remote.") && strings.HasSuffix(k, ".promisor") && v == "true":
			partial = true
		case k == "core.sparsecheckout" && v == "true":
			sparse = true
		}
	}
	if partial {
		out = append(out, Condition{Message: "the repository is a partial clone; use a full clone"})
	}
	if sparse {
		out = append(out, Condition{Message: "sparse checkout is enabled; disable it with `git sparse-checkout disable`"})
	}

	alt, err := runLine(ctx, g, "rev-parse", "--path-format=absolute", "--git-path", "objects/info/alternates")
	if err != nil {
		return nil, err
	}
	if exists(alt) {
		out = append(out, Condition{Message: "the repository uses alternates; run `git repack -a -d` and remove .git/objects/info/alternates"})
	}

	wt, err := g.Run(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("preflight: %w", err)
	}
	if strings.Count(string(wt), "worktree ") > 1 {
		out = append(out, Condition{Message: "the repository has linked worktrees; remove them with `git worktree remove`"})
	}

	refs, err := checkRefs(ctx, g)
	if err != nil {
		return nil, err
	}
	out = append(out, refs...)

	// The backup is verified with the same check, so a repository git
	// already considers broken (stray files under refs/ left by sync tools,
	// missing objects) would otherwise fail there with a misleading message.
	if report, err := g.Run(ctx, "fsck", "--connectivity-only", "--no-dangling"); err != nil {
		var ge *git.Error
		var exitErr *exec.ExitError
		if !errors.As(err, &ge) || !errors.As(err, &exitErr) {
			return nil, fmt.Errorf("preflight: %w", err)
		}
		out = append(out, Condition{Message: "the repository fails git's integrity check; repair it, then confirm with `git fsck --connectivity-only`:" +
			fsckFindings(ge.Message, report)})
	}

	if opts.BackupDir != "" {
		inside, err := insideRepo(g.Dir, opts.BackupDir)
		if err != nil {
			return nil, err
		}
		if inside {
			out = append(out, Condition{Message: "the backup directory is inside the repository; choose one outside it with --backup-dir"})
		}
	}
	return out, nil
}

var inProgress = []struct{ name, path, not string }{
	{"merge", "MERGE_HEAD", ""},
	{"rebase", "rebase-merge", ""},
	{"rebase", "rebase-apply", "rebase-apply/applying"},
	{"cherry-pick", "CHERRY_PICK_HEAD", ""},
	{"revert", "REVERT_HEAD", ""},
	{"bisect", "BISECT_LOG", ""},
}

func checkRefs(ctx context.Context, g *git.Git) ([]Condition, error) {
	raw, err := g.Run(ctx, "for-each-ref", "--format=%(refname)%00%(objecttype)%00%(*objecttype)")
	if err != nil {
		return nil, fmt.Errorf("preflight: %w", err)
	}
	var stash bool
	var unsupported, bad []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\x00")
		if len(f) != 3 {
			return nil, fmt.Errorf("unexpected for-each-ref output %q", line)
		}
		name, typ, peeled := f[0], f[1], f[2]
		// Every other ref, including tool refs such as editor checkpoints, is
		// rewritten like a branch. These are refused because rewriting them
		// is lossy: stash entries live in the reflog that finalising
		// discards, and notes and replace refs are keyed by the commit and
		// object ids that change.
		switch {
		case name == "refs/stash":
			stash = true
			continue
		case strings.HasPrefix(name, "refs/notes/"), strings.HasPrefix(name, "refs/replace/"):
			unsupported = append(unsupported, name)
			continue
		}
		if typ != "commit" && (typ != "tag" || peeled != "commit") {
			bad = append(bad, name)
		}
	}
	var out []Condition
	if stash {
		out = append(out, Condition{Message: "stashed changes exist and would be lost when reflogs are discarded; apply or drop them (`git stash list`)"})
	}
	if len(unsupported) > 0 {
		out = append(out, Condition{
			Message: "notes or replace refs exist, which cannot be rewritten; delete them with `git update-ref -d <ref>`",
			Refs:    unsupported,
		})
	}
	if len(bad) > 0 {
		out = append(out, Condition{
			Message: "refs do not resolve to a commit; delete them with `git update-ref -d <ref>`",
			Refs:    bad,
		})
	}
	return out, nil
}

// fsckFindings formats git fsck's errors (stderr) and findings (stdout) as
// indented lines beneath a condition, capped so a badly damaged repository
// does not flood the output.
func fsckFindings(stderr string, stdout []byte) string {
	var lines []string
	for _, l := range strings.Split(stderr+"\n"+string(stdout), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	const limit = 5
	if len(lines) > limit {
		lines = append(lines[:limit], fmt.Sprintf("... and %d more", len(lines)-limit))
	}
	return "\n    " + strings.Join(lines, "\n    ")
}

// insideRepo reports whether dir is the repository root or beneath it.
func insideRepo(root, dir string) (bool, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return false, fmt.Errorf("backup directory: %w", err)
	}
	rel, err := filepath.Rel(resolve(root), resolve(abs))
	if err != nil {
		return false, nil //nolint:nilerr // different roots cannot be nested
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))), nil
}

// resolve follows symlinks through the deepest existing ancestor, so a backup
// directory that does not exist yet is still compared by its real location.
func resolve(p string) string {
	p = filepath.Clean(p)
	var tail []string
	for {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				r = filepath.Join(r, tail[i])
			}
			return r
		}
		parent := filepath.Dir(p)
		if parent == p {
			return p
		}
		tail = append(tail, filepath.Base(p))
		p = parent
	}
}

func runLine(ctx context.Context, g *git.Git, args ...string) (string, error) {
	out, err := g.Run(ctx, args...)
	return strings.TrimSpace(string(out)), err
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}
