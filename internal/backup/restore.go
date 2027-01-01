package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Restore puts the backup back over the repository at root: the git directory
// is replaced wholesale and the backed-up working files are copied over the
// project. Files that are not in the backup are left alone. It never runs git,
// so a deleted or corrupted git directory does not matter.
//
// The new git directory is fully staged next to the old one and the working
// files are copied before the swap, so a failed copy leaves the previous git
// directory in place.
func Restore(b *Backup, root string, warn func(string)) error {
	if warn == nil {
		warn = func(string) {}
	}
	gitDir := b.Manifest.GitDir
	staged := gitDir + ".git-filterx-new"
	previous := gitDir + ".git-filterx-old"

	if _, err := os.Lstat(previous); err == nil {
		return fmt.Errorf("%s is left over from an earlier restore; check it and remove it before restoring again", previous)
	}
	if err := os.RemoveAll(staged); err != nil {
		return fmt.Errorf("clear %s: %w", staged, err)
	}

	if err := (&copier{warn: warn}).copyTree(b.GitPath(), staged); err != nil {
		_ = os.RemoveAll(staged)
		return fmt.Errorf("stage git directory: %w", err)
	}
	if err := (&copier{warn: warn}).copyTree(b.WorkPath(), root); err != nil {
		_ = os.RemoveAll(staged)
		return fmt.Errorf("copy working files: %w", err)
	}

	hadOld := true
	if err := os.Rename(gitDir, previous); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			_ = os.RemoveAll(staged)
			return fmt.Errorf("move the current git directory aside: %w", err)
		}
		hadOld = false
	}
	if err := os.Rename(staged, gitDir); err != nil {
		if hadOld {
			_ = os.Rename(previous, gitDir)
		}
		_ = os.RemoveAll(staged)
		return fmt.Errorf("install the restored git directory: %w", err)
	}
	if hadOld {
		if err := os.RemoveAll(previous); err != nil {
			warn(fmt.Sprintf("could not remove the replaced git directory %s: %v", filepath.Clean(previous), err))
		}
	}
	return nil
}
