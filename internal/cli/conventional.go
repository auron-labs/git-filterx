package cli

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/aaronflorey/git-filterx/internal/backup"
	"github.com/aaronflorey/git-filterx/internal/config"
	"github.com/aaronflorey/git-filterx/internal/conventional"
	"github.com/aaronflorey/git-filterx/internal/git"
	"github.com/aaronflorey/git-filterx/internal/preflight"
	"github.com/aaronflorey/git-filterx/internal/rewrite"
)

func (a *app) conventionalCmd() *cobra.Command {
	var rf rangeFlags
	var dryRun, yes bool
	cmd := &cobra.Command{
		Use:   "conventional",
		Short: "Rewrite commit messages that are not conventional commits",
		Long: `conventional rewrites the subject of every commit that is not already a
conventional commit, preserving the body and footers exactly. Merge-commit
messages are left alone, though their hashes still change when an ancestor is
rewritten. The type is guessed from the subject the only way the subject
allows:

  - one to three words before a colon become the scope as a slug, so
    "Docker: add x y z" becomes "feat(docker): add x y z" and "Language
    packs: fix x" becomes "fix(language-packs): fix x";
  - a prefix that opens with a verb is part of the sentence, so "Remove dead
    code: x" becomes "feat: remove dead code: x" and "Add: x" becomes
    "feat: add x";
  - the earliest keyword decides the type: "fix" and its forms are a fix;
    add, create, remove, change, replace, new, implement, improve, allow,
    enable and support are a feat; refactor, rename and simplify are a
    refactor; revert is a revert; ci and "github actions" are ci; readme and
    doc/docs are docs; test and the other conventional type words map to
    themselves;
  - with no keyword the type is chore.

A near-conventional subject such as "feat:x", "feat (core): x" or "Bugfix: x"
keeps its type and scope. --dry-run lists the rewrites without changing
anything; a real run backs up first, like "run", and needs --yes without a
terminal.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			g, err := git.Open(cmd.Context(), a.dir, a.logger())
			if err != nil {
				if c, ok := preflight.FromOpenError(err); ok {
					return refusal([]preflight.Condition{c})
				}
				return failure(err)
			}
			rng, err := rf.resolve(cmd, g)
			if err != nil {
				return err
			}
			return a.conventional(cmd, cfg, g, rng, dryRun, yes)
		},
	}
	addRangeFlags(cmd, &rf)
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "list the message rewrites without changing anything")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	cmd.Flags().String("backup-dir", "", "directory to store the backup in")
	cmd.Flags().Bool("restore-origin", false, "put the origin remote back after the run")
	return cmd
}

// conventional is the body of the conventional command once the repository
// and its range are known.
func (a *app) conventional(cmd *cobra.Command, cfg *config.Config, g *git.Git, rng []string, dryRun, yes bool) error {
	ctx := cmd.Context()
	out := a.env.Stdout

	done := a.step("Analysing history")
	changes, err := rewrite.AnalyzeMessages(ctx, g, conventional.Rewrite, rng...)
	done()
	if err != nil {
		return failure(fmt.Errorf("analysing history: %w", err))
	}
	writeMessageChanges(out, changes, dryRun)
	if len(changes) == 0 {
		return nil
	}
	if dryRun {
		backupDir, err := a.backupDir(cfg)
		if err != nil {
			return failure(err)
		}
		conds, err := preflight.Check(ctx, g, preflight.Options{BackupDir: backupDir})
		if err != nil {
			return failure(err)
		}
		writePreflightWarnings(out, conds)
		return nil
	}

	backupDir, err := a.backupDir(cfg)
	if err != nil {
		return failure(err)
	}
	conds, err := preflight.Check(ctx, g, preflight.Options{BackupDir: backupDir})
	if err != nil {
		return failure(err)
	}
	if len(conds) > 0 {
		return refusal(conds)
	}
	action := fmt.Sprintf("This rewrites the messages of %s in %s, after taking a backup.", plural(len(changes), "commit"), g.Dir)
	if err := a.confirm(cmd, yes, action, filepath.Base(g.Dir)); err != nil {
		return err
	}

	gitDir, err := g.GitDir(ctx)
	if err != nil {
		return failure(err)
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
	res, err := rewrite.Messages(ctx, g, conventional.Rewrite, rng)
	done()
	if err != nil {
		if errors.Is(err, rewrite.ErrRefsChanged) {
			return failure(fmt.Errorf("rewrite failed after refs may have been updated; %s: %w", restore, err))
		}
		if cerr := preflight.ClearMarker(gitDir); cerr != nil {
			return failure(fmt.Errorf("%w (rewrite failed: %w)", cerr, err))
		}
		return failure(fmt.Errorf("rewrite failed, the repository was not changed: %w", err))
	}
	origin, err := rewrite.MigrateOrigin(ctx, g)
	if err != nil {
		return failure(fmt.Errorf("migrating origin failed; %s: %w", restore, err))
	}
	done = a.step("Discarding reflogs and unreachable objects")
	if err := rewrite.Finalize(ctx, g, nil); err != nil {
		done()
		return failure(fmt.Errorf("finalising failed; %s: %w", restore, err))
	}
	done()
	done = a.step("Verifying the result")
	err = rewrite.VerifyMessages(ctx, g, conventional.Rewrite, rng)
	done()
	if err != nil {
		return failure(fmt.Errorf("verification failed, the repository was changed; %s: %w", restore, err))
	}
	if cfg.RestoreOrigin {
		if err := rewrite.RestoreOrigin(ctx, g, origin); err != nil {
			return failure(fmt.Errorf("%w; the backup is at %s", err, b.Path))
		}
	}
	if err := preflight.ClearMarker(gitDir); err != nil {
		return failure(err)
	}
	writeFinalMessageReport(out, changes, res, b.Path)
	return nil
}

func writeMessageChanges(w io.Writer, changes []rewrite.MessageChange, dryRun bool) {
	if len(changes) == 0 {
		_, _ = fmt.Fprintln(w, "Nothing to rewrite: every commit message is already conventional.")
		return
	}
	if dryRun {
		_, _ = fmt.Fprintf(w, "Would rewrite %s:\n", plural(len(changes), "commit"))
	} else {
		_, _ = fmt.Fprintf(w, "Commits whose messages would be rewritten (%d):\n", len(changes))
	}
	for _, c := range changes {
		_, _ = fmt.Fprintf(w, "  %s  %s\n      -> %s\n", shortOID(c.OID), c.Old, c.New)
	}
	if dryRun {
		_, _ = fmt.Fprintln(w, "\nDry run: nothing was changed. Re-run without --dry-run to rewrite these messages.")
	}
}

func shortOID(oid string) string {
	if len(oid) > 12 {
		return oid[:12]
	}
	return oid
}

func writeFinalMessageReport(w io.Writer, changes []rewrite.MessageChange, res *rewrite.Result, backupPath string) {
	_, _ = fmt.Fprintf(w, "\nRewrote messages of %s: %s rewritten, %s updated.\n",
		plural(len(changes), "commit"), plural(res.Recreated, "commit"), plural(len(res.Updated), "ref"))
	_, _ = fmt.Fprintf(w, "\nBackup: %s\n", backupPath)
	_, _ = fmt.Fprintln(w, "It contains the pre-rewrite history until you delete it.")
	_, _ = fmt.Fprintln(w, "\nNext steps:")
	_, _ = fmt.Fprintln(w, "  1. Re-add the remote if this repository had one (git remote add origin <url>).")
	_, _ = fmt.Fprintln(w, "  2. Force-push every branch and tag. A normal push is rejected because history changed.")
	_, _ = fmt.Fprintln(w, "  3. Re-clone every other copy of this repository.")
	_, _ = fmt.Fprintln(w, "  4. Delete the backup once you no longer need it.")
}
