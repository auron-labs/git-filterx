package rewrite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/aaronflorey/git-filterx/internal/git"
)

const (
	excludeBegin = "# BEGIN git-filterx kept files (managed by git-filterx, do not edit)"
	excludeEnd   = "# END git-filterx kept files"
)

// KeptFiles filters the selected tracked files down to those present in the
// working tree, and returns their exclude-file entries alongside.
func KeptFiles(root string, tracked []string) (files, entries []string, err error) {
	for _, p := range tracked {
		fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p)))
		if errors.Is(err, os.ErrNotExist) || (err == nil && fi.IsDir()) {
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("checking %s: %w", p, err)
		}
		if strings.ContainsAny(p, "\n\r") {
			return nil, nil, fmt.Errorf("cannot keep %q: gitignore cannot express a path with a line break", p)
		}
		files = append(files, p)
		entries = append(entries, escapeExclude(p))
	}
	return files, entries, nil
}

// escapeExclude makes an exact, root-anchored gitignore pattern for a path.
func escapeExclude(p string) string {
	var b strings.Builder
	b.WriteByte('/')
	for _, r := range p {
		if strings.ContainsRune(`\*?[] `, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// WriteExclude merges entries into the tool-owned block of the repository's
// local exclude file, leaving every line outside the block untouched.
func WriteExclude(ctx context.Context, g *git.Git, entries []string) error {
	if len(entries) == 0 {
		return nil
	}
	out, err := g.Run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
	if err != nil {
		return fmt.Errorf("locating exclude file: %w", err)
	}
	path := strings.TrimSpace(string(out))

	data, err := os.ReadFile(path) //nolint:gosec // path comes from git
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	var before, after []string
	set := map[string]bool{}
	for _, e := range entries {
		set[e] = true
	}
	if len(data) > 0 {
		lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		in, done := false, false
		for _, l := range lines {
			switch {
			case !in && !done && l == excludeBegin:
				in = true
			case in && l == excludeEnd:
				in, done = false, true
			case in:
				if l != "" {
					set[l] = true
				}
			case done:
				after = append(after, l)
			default:
				before = append(before, l)
			}
		}
		if in {
			return fmt.Errorf("%s has a git-filterx block with no end marker", path)
		}
	}
	merged := make([]string, 0, len(set))
	for e := range set {
		merged = append(merged, e)
	}
	sort.Strings(merged)

	lines := append([]string{}, before...)
	lines = append(lines, excludeBegin)
	lines = append(lines, merged...)
	lines = append(lines, excludeEnd)
	lines = append(lines, after...)

	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil { //nolint:gosec // exclude file is conventionally world-readable
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}
