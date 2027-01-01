package rewrite

import (
	"context"
	"fmt"
	"strings"

	"github.com/aaronflorey/git-filterx/internal/git"
	"github.com/aaronflorey/git-filterx/internal/selection"
)

// Verify proves a finished purge: an analysis over all refs, within rng,
// selects nothing, none of the orphaned blobs (see Report.Orphaned, taken
// before the rewrite) is left in the object store, and git's integrity check
// passes. The blob check is skipped for a partial range, since the history it
// leaves alone may still hold them.
func Verify(ctx context.Context, g *git.Git, sel *selection.Selector, rng, orphaned []string) error {
	report, err := Analyze(ctx, g, sel, rng...)
	if err != nil {
		return fmt.Errorf("analysing the rewritten history: %w", err)
	}
	if len(report.Paths) > 0 {
		return fmt.Errorf("%d selected paths are still in history", len(report.Paths))
	}
	if report.Coauthored > 0 {
		return fmt.Errorf("%d commits still carry a selected co-author trailer", report.Coauthored)
	}
	if report.AuthorsReplaced > 0 {
		return fmt.Errorf("%d commits still have an author identity to replace", report.AuthorsReplaced)
	}

	if len(orphaned) > 0 && len(rng) == 0 {
		out, err := g.RunInput(ctx, strings.NewReader(strings.Join(orphaned, "\n")+"\n"), "cat-file", "--batch-check=%(objectname) %(objecttype)")
		if err != nil {
			return fmt.Errorf("checking removed objects: %w", err)
		}
		left := 0
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if !strings.HasSuffix(line, " missing") {
				left++
			}
		}
		if left > 0 {
			return fmt.Errorf("%d removed blobs are still in the object store", left)
		}
	}

	if _, err := g.Run(ctx, "fsck", "--strict", "--full"); err != nil {
		return fmt.Errorf("integrity check failed: %w", err)
	}
	return nil
}
