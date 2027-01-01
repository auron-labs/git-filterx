package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/aaronflorey/git-filterx/internal/backup"
	"github.com/aaronflorey/git-filterx/internal/config"
	"github.com/aaronflorey/git-filterx/internal/exit"
)

// backupDir is the configured backup directory, or the built-in location.
func (a *app) backupDir(cfg *config.Config) (string, error) {
	if cfg.BackupDir != "" {
		return cfg.BackupDir, nil
	}
	dir, err := backup.DefaultDir(a.env.Getenv)
	if err != nil {
		return "", fmt.Errorf("backup directory: %w", err)
	}
	return dir, nil
}

func (a *app) restoreCmd() *cobra.Command {
	var yes, list bool
	cmd := &cobra.Command{
		Use:   "restore [backup]",
		Short: "Put a backup back",
		Long: `Restore the most recent complete backup of this repository, or the named one
(a backup name from --list, or a path to a backup directory). The git directory
is replaced wholesale and backed-up working files are copied over the project;
files that are not in the backup are left alone.

The backup still contains the files that were removed. Delete it when you no
longer need it.`,
		Args: usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			root, err := backup.FindRoot(a.dir)
			if err != nil {
				return failure(err)
			}
			dir, err := a.backupDir(cfg)
			if err != nil {
				return failure(err)
			}
			repoDir := backup.RepoDir(dir, root)

			if list {
				return a.listBackups(repoDir)
			}
			b, err := selectBackup(repoDir, root, args)
			if err != nil {
				return err
			}
			action := fmt.Sprintf("Restore %s: this replaces the git directory of %s and copies the backed-up files over it.", b.ID, root)
			if err := a.confirm(cmd, yes, action, filepath.Base(root)); err != nil {
				return err
			}
			if err := backup.Restore(b, root, func(msg string) { a.logger().Warn(msg) }); err != nil {
				return failure(err)
			}
			_, _ = fmt.Fprintf(a.env.Stdout, "Restored %s from %s.\n", root, b.Path)
			_, _ = fmt.Fprintln(a.env.Stdout, "The backup still contains the removed files; delete it when you no longer need it.")
			return nil
		},
	}
	cmd.Flags().String("backup-dir", "", "directory the backup is stored in")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	cmd.Flags().BoolVar(&list, "list", false, "list available backups instead of restoring")
	return cmd
}

func (a *app) listBackups(repoDir string) error {
	backups, err := backup.List(repoDir)
	if err != nil {
		return failure(err)
	}
	if len(backups) == 0 {
		_, _ = fmt.Fprintln(a.env.Stdout, "No backups for this repository.")
		return nil
	}
	for _, b := range backups {
		_, _ = fmt.Fprintf(a.env.Stdout, "%s  %s  %s\n", b.ID, plural(len(b.Manifest.Refs), "ref"), b.Path)
	}
	return nil
}

// selectBackup picks the named backup (a name in this repository's group or a
// path), or the latest complete one, and refuses one taken from elsewhere.
func selectBackup(repoDir, root string, args []string) (*backup.Backup, error) {
	var b *backup.Backup
	switch {
	case len(args) == 0:
		backups, err := backup.List(repoDir)
		if err != nil {
			return nil, failure(err)
		}
		if len(backups) == 0 {
			return nil, failure(fmt.Errorf("no complete backup found for %s in %s", root, repoDir))
		}
		b = backups[0]
	default:
		path := args[0]
		if !strings.ContainsRune(path, filepath.Separator) {
			path = filepath.Join(repoDir, path)
		}
		var err error
		if b, err = backup.Load(path); err != nil {
			if errors.Is(err, backup.ErrIncomplete) {
				return nil, failure(fmt.Errorf("backup %q not found or incomplete: %w", args[0], err))
			}
			return nil, failure(err)
		}
	}
	if !b.OwnedBy(root) {
		return nil, &exit.Error{Code: exit.Preflight, Err: fmt.Errorf("backup %s was taken from %s, not from this repository (%s); nothing was changed", b.ID, b.Manifest.Source, root)}
	}
	return b, nil
}
