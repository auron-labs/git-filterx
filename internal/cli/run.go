package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"

	"github.com/aaronflorey/git-filterx/internal/backup"
	"github.com/aaronflorey/git-filterx/internal/config"
	"github.com/aaronflorey/git-filterx/internal/exit"
	"github.com/aaronflorey/git-filterx/internal/git"
	"github.com/aaronflorey/git-filterx/internal/preflight"
	"github.com/aaronflorey/git-filterx/internal/rewrite"
	"github.com/aaronflorey/git-filterx/internal/selection"
)

// purge is the body of `run` once preflight has passed: analyse, confirm,
// back up, rewrite and finalise. Nothing is changed before the backup is
// verified, and a run that selects nothing changes nothing.
func (a *app) purge(cmd *cobra.Command, cfg *config.Config, sel *selection.Selector, g *git.Git, rng []string, backupDir string, yes, keep bool) error {
	ctx := cmd.Context()
	out := a.env.Stdout

	done := a.step("Analysing history")
	report, err := rewrite.Analyze(ctx, g, sel, rng...)
	done()
	if err != nil {
		return failure(fmt.Errorf("analysing history: %w", err))
	}
	writeScanReport(out, sel, report)
	if len(report.Paths) == 0 && report.Coauthored == 0 && report.AuthorsReplaced == 0 {
		return nil
	}

	_, _ = fmt.Fprintln(out, "\nThe refs listed above are rewritten, so their commit hashes change.")
	_, _ = fmt.Fprintln(out, "All reflogs are discarded and unreachable objects are deleted.")
	action := fmt.Sprintf("This rewrites the history of %s in place, after taking a backup.", g.Dir)
	if err := a.confirm(cmd, yes, action, filepath.Base(g.Dir)); err != nil {
		return err
	}

	gitDir, err := g.GitDir(ctx)
	if err != nil {
		return failure(err)
	}
	remove, err := rewrite.SelectedTracked(ctx, g, sel)
	if err != nil {
		return failure(err)
	}
	var exclude []string
	if keep {
		if remove, exclude, err = rewrite.KeptFiles(g.Dir, remove); err != nil {
			return failure(err)
		}
	}
	done = a.step("Backing up the repository")
	b, err := backup.Create(ctx, g, backup.Options{
		Dir:         backupDir,
		SkipDirs:    cfg.SkipDirs,
		ToolVersion: a.version,
		Warn:        func(msg string) { a.logger().Warn(msg) },
	})
	done()
	if err != nil {
		return failure(fmt.Errorf("backup failed, the repository was not changed: %w", err))
	}
	if err := preflight.WriteMarker(gitDir, "backup "+b.Path); err != nil {
		return failure(err)
	}

	restore := fmt.Sprintf("`git filterx restore` puts the backup at %s back", b.Path)
	done = a.step("Rewriting history")
	res, err := rewrite.Rewrite(ctx, g, sel, rng)
	done()
	if err != nil {
		if errors.Is(err, rewrite.ErrRefsChanged) {
			return failure(fmt.Errorf("rewrite failed after refs may have been updated; %s: %w", restore, err))
		}
		// Refs only move when the import completes, so nothing changed and
		// the next run need not be blocked.
		if cerr := preflight.ClearMarker(gitDir); cerr != nil {
			return failure(fmt.Errorf("%w (rewrite failed: %w)", cerr, err))
		}
		return failure(fmt.Errorf("rewrite failed, the repository was not changed: %w", err))
	}
	origin, err := rewrite.MigrateOrigin(ctx, g)
	if err != nil {
		return failure(fmt.Errorf("migrating origin failed; %s: %w", restore, err))
	}
	toDelete := remove
	if keep {
		toDelete = nil
	} else if len(rng) > 0 {
		// HEAD outside the range still tracks its selected files; keep those.
		still, err := rewrite.SelectedTracked(ctx, g, sel)
		if err != nil {
			return failure(fmt.Errorf("listing tracked files failed; %s: %w", restore, err))
		}
		toDelete = slices.DeleteFunc(toDelete, func(p string) bool { return slices.Contains(still, p) })
	}
	done = a.step("Discarding reflogs and unreachable objects")
	err = rewrite.Finalize(ctx, g, toDelete)
	done()
	if err != nil {
		return failure(fmt.Errorf("finalising failed; %s: %w", restore, err))
	}
	done = a.step("Verifying the result")
	err = rewrite.Verify(ctx, g, sel, rng, report.Orphaned)
	done()
	if err != nil {
		return &exit.Error{Code: exit.VerificationFailed, Err: fmt.Errorf("verification failed, the repository was changed; %s: %w", restore, err)}
	}
	if err := rewrite.WriteExclude(ctx, g, exclude); err != nil {
		return failure(fmt.Errorf("recording kept files failed; `git filterx restore` puts the backup at %s back: %w", b.Path, err))
	}
	if cfg.RestoreOrigin {
		if err := rewrite.RestoreOrigin(ctx, g, origin); err != nil {
			return failure(fmt.Errorf("%w; the backup is at %s", err, b.Path))
		}
	}
	if err := preflight.ClearMarker(gitDir); err != nil {
		return failure(err)
	}

	writeFinalReport(out, len(report.Paths), report.Coauthored, report.AuthorsReplaced, res, b.Path)
	return nil
}
