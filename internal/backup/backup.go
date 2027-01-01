// Package backup stores, lists and restores full copies of a repository: the
// whole git directory plus the working tree, so a run can be undone exactly.
package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aaronflorey/git-filterx/internal/git"
)

const (
	manifestName = "manifest.json"
	gitSub       = "git"
	workSub      = "work"
	idLayout     = "20060102T150405.000000Z"
)

// ErrIncomplete is returned for a backup directory that has no valid manifest.
var ErrIncomplete = errors.New("backup is incomplete: no manifest")

// Manifest describes a complete backup. It is written last, so its presence
// marks the backup as complete.
type Manifest struct {
	ToolVersion string            `json:"tool_version"`
	Source      string            `json:"source"`
	GitDir      string            `json:"git_dir"`
	CreatedAt   time.Time         `json:"created_at"`
	Head        string            `json:"head"`
	Refs        map[string]string `json:"refs"`
	SkippedDirs []string          `json:"skipped_dirs"`
}

// Backup is a complete backup on disk.
type Backup struct {
	ID       string
	Path     string
	Manifest Manifest
}

// GitPath is the copy of the git directory.
func (b *Backup) GitPath() string { return filepath.Join(b.Path, gitSub) }

// WorkPath is the copy of the working tree.
func (b *Backup) WorkPath() string { return filepath.Join(b.Path, workSub) }

// DefaultDir is the backup location used when none is configured: a
// git-filterx directory under the user's state directory.
func DefaultDir(getenv func(string) string) (string, error) {
	state := getenv("XDG_STATE_HOME")
	if state == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("locate user state directory: %w", err)
		}
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "git-filterx", "backups"), nil
}

// RepoDir returns the directory holding one repository's backups. It is named
// after the repository directory plus a hash of its real path, so same-named
// repositories do not share a group.
func RepoDir(backupDir, root string) string {
	root = realPath(root)
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(backupDir, filepath.Base(root)+"-"+hex.EncodeToString(sum[:4]))
}

func realPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// FindRoot returns the working-tree root containing dir without asking git, so
// it works when the git directory is damaged or gone. When no enclosing
// directory has a .git entry, dir itself is the root.
func FindRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", dir, err)
	}
	abs = realPath(abs)
	for p := abs; ; {
		if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil {
			return p, nil
		}
		parent := filepath.Dir(p)
		if parent == p {
			return abs, nil
		}
		p = parent
	}
}

// Options configure Create.
type Options struct {
	// Dir is the backup directory; backups go in a per-repository group below it.
	Dir string
	// SkipDirs are directory names left out of the working-tree copy when they
	// contain no tracked files at any depth.
	SkipDirs    []string
	ToolVersion string
	// Warn receives non-fatal notices such as skipped unsupported file types.
	Warn func(string)
}

// Create writes a verified backup of the repository. On any failure the
// partial backup is removed and the repository has not been touched.
func Create(ctx context.Context, g *git.Git, opts Options) (b *Backup, err error) {
	if opts.Warn == nil {
		opts.Warn = func(string) {}
	}
	root := realPath(g.Dir)
	gitDirOut, err := g.Run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, fmt.Errorf("locate git directory: %w", err)
	}
	gitDir := strings.TrimSpace(string(gitDirOut))

	created := time.Now().UTC()
	id := created.Format(idLayout)
	groupDir := RepoDir(opts.Dir, root)
	if err := os.MkdirAll(groupDir, 0o700); err != nil {
		return nil, fmt.Errorf("create backup directory: %w", err)
	}
	path := filepath.Join(groupDir, id)
	if err := os.Mkdir(path, 0o700); err != nil {
		return nil, fmt.Errorf("create backup directory: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(path)
		}
	}()

	tracked, err := trackedDirs(ctx, g)
	if err != nil {
		return nil, err
	}
	skipNames := map[string]bool{}
	for _, n := range opts.SkipDirs {
		skipNames[n] = true
	}
	var skipped []string

	gc := &copier{warn: opts.Warn}
	if err := gc.copyTree(gitDir, filepath.Join(path, gitSub)); err != nil {
		return nil, fmt.Errorf("back up git directory: %w", err)
	}
	wc := &copier{
		warn: opts.Warn,
		skip: func(rel string, d fs.DirEntry) bool {
			p := filepath.Join(root, rel)
			if p == gitDir {
				return true
			}
			if d.IsDir() && skipNames[d.Name()] && !tracked[filepath.ToSlash(rel)] {
				skipped = append(skipped, filepath.ToSlash(rel))
				return true
			}
			return false
		},
	}
	if err := wc.copyTree(root, filepath.Join(path, workSub)); err != nil {
		return nil, fmt.Errorf("back up working tree: %w", err)
	}

	refs, err := refSnapshot(ctx, g)
	if err != nil {
		return nil, err
	}
	head, err := headState(ctx, g)
	if err != nil {
		return nil, err
	}
	b = &Backup{ID: id, Path: path, Manifest: Manifest{
		ToolVersion: opts.ToolVersion,
		Source:      root,
		GitDir:      gitDir,
		CreatedAt:   created,
		Head:        head,
		Refs:        refs,
		SkippedDirs: skipped,
	}}
	if err := verify(ctx, g, b); err != nil {
		return nil, fmt.Errorf("backup verification failed: %w", err)
	}
	if err := writeManifest(b); err != nil {
		return nil, err
	}
	return b, nil
}

// trackedDirs returns every directory (slash-separated, relative to the root)
// that contains a tracked file at any depth.
func trackedDirs(ctx context.Context, g *git.Git) (map[string]bool, error) {
	out, err := g.Run(ctx, "ls-files", "-z", "--full-name")
	if err != nil {
		return nil, fmt.Errorf("list tracked files: %w", err)
	}
	dirs := map[string]bool{}
	for _, f := range strings.Split(string(out), "\x00") {
		for d := parentOf(f); d != ""; d = parentOf(d) {
			if dirs[d] {
				break
			}
			dirs[d] = true
		}
	}
	return dirs, nil
}

// parentOf returns the slash-separated parent of p, or "" at the root.
func parentOf(p string) string {
	i := strings.LastIndexByte(p, '/')
	if i < 0 {
		return ""
	}
	return p[:i]
}

func refSnapshot(ctx context.Context, g *git.Git, gitArgs ...string) (map[string]string, error) {
	args := append(slices.Clone(gitArgs), "for-each-ref", "--format=%(refname)%00%(objectname)")
	out, err := g.Run(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("read refs: %w", err)
	}
	refs := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if line == "" {
			continue
		}
		name, oid, ok := strings.Cut(line, "\x00")
		if !ok {
			return nil, fmt.Errorf("unexpected for-each-ref output %q", line)
		}
		refs[name] = oid
	}
	return refs, nil
}

// headState is the branch HEAD points at, or its commit when detached; an
// unborn branch still reports its name.
func headState(ctx context.Context, g *git.Git, gitArgs ...string) (string, error) {
	out, err := g.Run(ctx, append(slices.Clone(gitArgs), "symbolic-ref", "-q", "HEAD")...)
	if err == nil {
		return strings.TrimSpace(string(out)), nil
	}
	out, err = g.Run(ctx, append(slices.Clone(gitArgs), "rev-parse", "HEAD")...)
	if err != nil {
		return "", fmt.Errorf("read HEAD: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// verify checks that the backed-up git directory holds exactly the source's
// refs and HEAD and that everything reachable from them is present.
func verify(ctx context.Context, g *git.Git, b *Backup) error {
	gitArg := "--git-dir=" + b.GitPath()
	got, err := refSnapshot(ctx, g, gitArg)
	if err != nil {
		return err
	}
	src, err := refSnapshot(ctx, g)
	if err != nil {
		return err
	}
	if !maps.Equal(got, src) || !maps.Equal(got, b.Manifest.Refs) {
		return errors.New("the backup's refs differ from the repository's (did the repository change during the backup?)")
	}
	head, err := headState(ctx, g, gitArg)
	if err != nil {
		return err
	}
	if head != b.Manifest.Head {
		return fmt.Errorf("the backup's HEAD is %s, the repository's is %s", head, b.Manifest.Head)
	}
	if _, err := g.Run(ctx, gitArg, "fsck", "--connectivity-only", "--no-dangling"); err != nil {
		return fmt.Errorf("connectivity check: %w", err)
	}
	return nil
}

func writeManifest(b *Backup) error {
	data, err := json.MarshalIndent(b.Manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("encode backup manifest: %w", err)
	}
	if err := os.WriteFile(filepath.Join(b.Path, manifestName), append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("write backup manifest: %w", err)
	}
	return nil
}

// Load reads the backup at path. A directory without a readable manifest is
// reported as ErrIncomplete.
func Load(path string) (*Backup, error) {
	data, err := os.ReadFile(filepath.Join(path, manifestName)) //nolint:gosec // path chosen by the caller
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%s: %w", path, ErrIncomplete)
		}
		return nil, fmt.Errorf("read backup manifest: %w", err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s: %w: %w", path, ErrIncomplete, err)
	}
	return &Backup{ID: filepath.Base(path), Path: path, Manifest: m}, nil
}

// List returns the complete backups in a repository group, newest first.
// Directories without a manifest are ignored.
func List(repoDir string) ([]*Backup, error) {
	entries, err := os.ReadDir(repoDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list backups: %w", err)
	}
	var out []*Backup
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if b, err := Load(filepath.Join(repoDir, e.Name())); err == nil {
			out = append(out, b)
		}
	}
	slices.SortFunc(out, func(a, b *Backup) int { return strings.Compare(b.ID, a.ID) })
	return out, nil
}

// OwnedBy reports whether the backup was taken from the repository at root.
func (b *Backup) OwnedBy(root string) bool {
	return realPath(b.Manifest.Source) == realPath(root)
}
