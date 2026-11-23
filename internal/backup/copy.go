package backup

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// copier copies a directory tree preserving permission bits and modification
// times. Regular files and directories are copied, symlinks are recreated as
// links, and anything else (sockets, devices, pipes) is skipped with a warning.
type copier struct {
	// skip reports whether the entry at rel (slash-free OS path relative to the
	// source root) is left out. Skipped directories are not entered.
	skip func(rel string, d fs.DirEntry) bool
	warn func(string)
	dirs []dirMode
}

type dirMode struct {
	path string
	mode fs.FileMode
}

func (c *copier) copyTree(src, dst string) error {
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", dst, err)
	}
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return fmt.Errorf("locate %s: %w", p, err)
		}
		if rel == "." {
			return nil
		}
		if c.skip != nil && c.skip(rel, d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("stat %s: %w", p, err)
		}
		target := filepath.Join(dst, rel)
		switch mode := info.Mode(); {
		case mode.IsDir():
			return c.mkdir(target, mode.Perm())
		case mode.IsRegular():
			return copyFile(p, target, info)
		case mode&fs.ModeSymlink != 0:
			return copyLink(p, target)
		default:
			c.warn(fmt.Sprintf("skipped %s: unsupported file type %s", p, mode.Type()))
			return nil
		}
	})
	if err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	// Directory permissions are applied last, children first, so a read-only
	// directory does not block copying what is inside it.
	slices.Reverse(c.dirs)
	for _, d := range c.dirs {
		if err := os.Chmod(d.path, d.mode); err != nil {
			return fmt.Errorf("set permissions on %s: %w", d.path, err)
		}
	}
	return nil
}

func (c *copier) mkdir(target string, perm fs.FileMode) error {
	if err := os.Mkdir(target, 0o700); err != nil {
		fi, serr := os.Lstat(target)
		if !errors.Is(err, fs.ErrExist) || serr != nil || !fi.IsDir() {
			return fmt.Errorf("create %s: %w", target, err)
		}
	}
	c.dirs = append(c.dirs, dirMode{target, perm})
	return nil
}

func copyFile(src, dst string, info fs.FileInfo) (err error) {
	in, err := os.Open(src) //nolint:gosec // source is inside the tree being backed up or restored
	if err != nil {
		return fmt.Errorf("open %s: %w", src, err)
	}
	defer func() { _ = in.Close() }()
	if err := removeFile(dst); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // destination chosen by the store
	if err != nil {
		return fmt.Errorf("create %s: %w", dst, err)
	}
	defer func() {
		if cerr := out.Close(); err == nil && cerr != nil {
			err = cerr
		}
	}()
	if _, err := io.Copy(out, in); err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	if err := out.Chmod(info.Mode().Perm()); err != nil {
		return fmt.Errorf("set permissions on %s: %w", dst, err)
	}
	if err := os.Chtimes(dst, info.ModTime(), info.ModTime()); err != nil {
		return fmt.Errorf("set times on %s: %w", dst, err)
	}
	return nil
}

func copyLink(src, dst string) error {
	target, err := os.Readlink(src)
	if err != nil {
		return fmt.Errorf("read link %s: %w", src, err)
	}
	if err := removeFile(dst); err != nil {
		return err
	}
	if err := os.Symlink(target, dst); err != nil {
		return fmt.Errorf("create link %s: %w", dst, err)
	}
	return nil
}

// removeFile clears a non-directory at path so it can be replaced, which also
// works when the existing file is read-only.
func removeFile(path string) error {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	if fi.IsDir() {
		return fmt.Errorf("%s is a directory where a file is expected", path)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}
