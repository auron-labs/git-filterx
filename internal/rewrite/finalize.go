package rewrite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/aaronflorey/git-filterx/internal/git"
	"github.com/aaronflorey/git-filterx/internal/selection"
)

// SelectedTracked lists the selected files tracked at HEAD. It must be taken
// before the rewrite: afterwards the old HEAD tree is gone.
func SelectedTracked(ctx context.Context, g *git.Git, sel *selection.Selector) ([]string, error) {
	if _, err := g.Run(ctx, "rev-parse", "--verify", "-q", "HEAD^{commit}"); err != nil {
		return nil, nil //nolint:nilerr // no commit at HEAD means nothing is tracked
	}
	out, err := g.Run(ctx, "ls-tree", "-r", "-z", "--name-only", "--full-tree", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("listing tracked files: %w", err)
	}
	var paths []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" && sel.Match(p) {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// Finalize makes the rewrite permanent: the index is reset to the new HEAD
// without touching working files, all reflogs are emptied, unreachable objects
// are pruned immediately, and the given files (selected and tracked at the old
// HEAD) are deleted along with the directories that empties. No other working
// file is read or written.
func Finalize(ctx context.Context, g *git.Git, remove []string) error {
	if _, err := g.Run(ctx, "rev-parse", "--verify", "-q", "HEAD^{commit}"); err != nil {
		if _, err := g.Run(ctx, "read-tree", "--empty"); err != nil {
			return fmt.Errorf("resetting index: %w", err)
		}
	} else {
		if _, err := g.Run(ctx, "read-tree", "HEAD"); err != nil {
			return fmt.Errorf("resetting index: %w", err)
		}
		// Restores stat data dropped by read-tree; exit 1 only means a file
		// needs updating, which is not a failure here.
		if _, err := g.Run(ctx, "update-index", "-q", "--refresh"); err != nil {
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
				return fmt.Errorf("refreshing index: %w", err)
			}
		}
	}
	if _, err := g.Run(ctx, "reflog", "expire", "--expire=now", "--expire-unreachable=now", "--all"); err != nil {
		return fmt.Errorf("expiring reflogs: %w", err)
	}
	if _, err := g.Run(ctx, "gc", "--quiet", "--prune=now"); err != nil {
		return fmt.Errorf("pruning unreachable objects: %w", err)
	}
	return deleteFiles(g.Dir, remove)
}

// deleteFiles removes the listed files below root, then each directory that
// became empty, stopping at the first one that still has content.
func deleteFiles(root string, paths []string) error {
	dirs := map[string]bool{}
	for _, p := range paths {
		full := filepath.Join(root, filepath.FromSlash(p))
		fi, err := os.Lstat(full)
		if errors.Is(err, os.ErrNotExist) || (err == nil && fi.IsDir()) {
			continue
		}
		if err != nil {
			return fmt.Errorf("removing %s: %w", p, err)
		}
		if err := os.Remove(full); err != nil {
			return fmt.Errorf("removing %s: %w", p, err)
		}
		dirs[filepath.Dir(full)] = true
	}
	deepest := make([]string, 0, len(dirs))
	for d := range dirs {
		deepest = append(deepest, d)
	}
	sort.Slice(deepest, func(i, j int) bool { return len(deepest[i]) > len(deepest[j]) })
	for _, d := range deepest {
		for ; d != root && strings.HasPrefix(d, root+string(filepath.Separator)); d = filepath.Dir(d) {
			if os.Remove(d) != nil {
				break
			}
		}
	}
	return nil
}
