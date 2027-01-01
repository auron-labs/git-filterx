package rewrite

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/aaronflorey/git-filterx/internal/git"
)

// ExportArgs are the fixed git fast-export options the engine relies on: blobs
// are referenced by id rather than streamed, and rename/copy detection is off
// so the stream only carries modify and delete operations. Commits a range
// leaves out are referenced by id rather than dropped as parents.
func ExportArgs(v git.Version) []string {
	args := []string{
		"fast-export", "--all", "--no-data", "--no-renames", "--show-original-ids",
		"--use-done-feature", "--reencode=no",
		"--signed-tags=strip", "--tag-of-filtered-object=rewrite",
		"--reference-excluded-parents",
	}
	if v.AtLeast(git.Version{Major: 2, Minor: 50}) {
		args = append(args, "--signed-commits=strip")
	}
	return args
}

// PathStat describes one selected path.
type PathStat struct {
	Path    string
	Commits int   // commits that add, modify or delete the path
	Size    int64 // total size of the distinct blobs the path has held
}

// Duplicate records that a selected path's content also exists elsewhere.
type Duplicate struct {
	Path  string // selected path
	Other string // unselected path holding the same content
}

// Report is the outcome of analysing a repository.
type Report struct {
	Paths           []PathStat
	Coauthored      int      // commits whose message carries a selected Co-authored-by trailer
	AuthorsReplaced int      // commits whose author or committer identity a replacement rule changes
	Refs            []string // refs whose history would change
	Duplicates      []Duplicate
	// Orphaned lists blobs that only selected paths ever held; they must be
	// gone from the object store once the history is rewritten.
	Orphaned []string
}

// Matcher selects paths, Co-authored-by trailers and author identities;
// *selection.Selector is one.
type Matcher interface {
	Match(path string) bool
	StripCoauthors(msg []byte) ([]byte, bool)
	ReplaceAuthors(header []byte) ([]byte, bool)
}

// Analyze streams the repository's history through the selection predicate
// without changing anything. extra is appended to the export arguments, such
// as "--reflog" to include commits only the reflogs reach, or a Range.
func Analyze(ctx context.Context, g *git.Git, sel Matcher, extra ...string) (*Report, error) {
	proc, err := g.Start(ctx, append(ExportArgs(g.Version), extra...)...)
	if err != nil {
		return nil, fmt.Errorf("starting export: %w", err)
	}
	a := newAnalysis(g, sel)
	p := NewParser(proc.Stdout)
	p.KeepRaw = true // analysis needs the author/committer header lines
	if err := a.consume(ctx, p); err != nil {
		if errors.Is(err, ErrTruncated) {
			if werr := proc.Wait(); werr != nil {
				return nil, fmt.Errorf("export failed: %w", werr)
			}
		}
		proc.Abort()
		return nil, err
	}
	if err := proc.Wait(); err != nil {
		return nil, fmt.Errorf("export failed: %w", err)
	}
	return a.report(ctx, g)
}

type pathInfo struct {
	commits int
	blobs   map[string]struct{}
}

type analysis struct {
	g   *git.Git
	sel Matcher

	affected        map[string]bool   // commit mark -> touches or descends from a selected change
	tips            map[string]string // ref -> mark of its tip commit
	selected        map[string]*pathInfo
	coauthored      int
	authorsReplaced int
	// seen maps blob ids held by unselected paths to one such path.
	seen   map[string]string
	intern map[string]string
}

func newAnalysis(g *git.Git, sel Matcher) *analysis {
	return &analysis{
		g:        g,
		sel:      sel,
		affected: map[string]bool{},
		tips:     map[string]string{},
		selected: map[string]*pathInfo{},
		seen:     map[string]string{},
		intern:   map[string]string{},
	}
}

// resolve checks a commit reference: a mark this stream defined, or the id of
// a commit outside the exported range.
func (a *analysis) resolve(ref string) (string, error) {
	if _, ok := a.affected[ref]; !ok && isMark(ref) {
		return "", fmt.Errorf("unsupported construct in export stream: reference to unknown commit %q", ref)
	}
	return ref, nil
}

func (a *analysis) consume(ctx context.Context, p *Parser) error {
	for {
		ev, err := p.Next()
		if err != nil {
			return err
		}
		switch e := ev.(type) {
		case Done:
			return nil
		case *Commit:
			if err := a.commit(ctx, e); err != nil {
				return err
			}
		case *Reset:
			if e.From == "" {
				delete(a.tips, e.Ref)
				continue
			}
			mark, err := a.resolve(e.From)
			if err != nil {
				return err
			}
			a.tips[e.Ref] = mark
		case *Tag:
			mark, err := a.resolve(e.From)
			if err != nil {
				return err
			}
			a.tips["refs/tags/"+e.Name] = mark
		}
	}
}

func (a *analysis) commit(ctx context.Context, c *Commit) error {
	var parents []string
	if c.From != "" {
		parents = append(parents, c.From)
	} else if tip, ok := a.tips[c.Ref]; ok {
		parents = append(parents, tip)
	}
	parents = append(parents, c.Merges...)

	affected := false
	for _, p := range parents {
		mark, err := a.resolve(p)
		if err != nil {
			return err
		}
		affected = affected || a.affected[mark]
	}

	if _, stripped := a.sel.StripCoauthors(c.Message); stripped {
		affected = true
		a.coauthored++
	}
	if header, replaced := a.sel.ReplaceAuthors(c.Header); replaced {
		// A rule that matches its own replacement would rewrite on every
		// run and could never verify; refuse it while nothing has changed.
		if _, again := a.sel.ReplaceAuthors(header); again {
			return errors.New("replace_authors replacements are not idempotent: applying them again still changes an author or committer identity; anchor find so it does not match its replacement")
		}
		affected = true
		a.authorsReplaced++
	}

	touched := map[string]bool{}
	touch := func(path string) *pathInfo {
		affected = true
		touched[path] = true
		info := a.selected[path]
		if info == nil {
			info = &pathInfo{blobs: map[string]struct{}{}}
			a.selected[a.internPath(path)] = info
		}
		return info
	}
	// Over a parent outside the range that holds selected paths, what counts
	// is what the commit's own tree still holds: deleting an inherited path
	// already leaves the commit clean. The inherited content itself stays in
	// the history left alone.
	var dirtyBase bool
	if len(parents) > 0 && !isMark(parents[0]) {
		var left []string
		var err error
		if dirtyBase, left, err = boundary(ctx, a.g, a.sel.Match, parents[0], c.Changes); err != nil {
			return err
		}
		for _, p := range left {
			touch(p)
		}
	}
	for _, ch := range c.Changes {
		if a.sel.Match(ch.Path) && (!dirtyBase || ch.Op != 'D') {
			info := touch(ch.Path)
			if ch.Op == 'M' && ch.Mode != "160000" {
				info.blobs[ch.Blob] = struct{}{}
			}
			continue
		}
		if ch.Op == 'M' && ch.Mode != "160000" {
			if _, ok := a.seen[ch.Blob]; !ok {
				a.seen[ch.Blob] = a.internPath(ch.Path)
			}
		}
	}
	for path := range touched {
		a.selected[path].commits++
	}

	a.affected[c.Mark] = affected
	a.tips[c.Ref] = c.Mark
	return nil
}

// isMark tells a mark defined in the stream from the id of an excluded commit.
func isMark(ref string) bool { return strings.HasPrefix(ref, ":") }

func (a *analysis) internPath(p string) string {
	if s, ok := a.intern[p]; ok {
		return s
	}
	a.intern[p] = p
	return p
}

func (a *analysis) report(ctx context.Context, g *git.Git) (*Report, error) {
	r := &Report{Coauthored: a.coauthored, AuthorsReplaced: a.authorsReplaced}
	for ref, mark := range a.tips {
		if a.affected[mark] {
			r.Refs = append(r.Refs, ref)
		}
	}
	sort.Strings(r.Refs)

	paths := make([]string, 0, len(a.selected))
	for p := range a.selected {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	sizes, err := blobSizes(ctx, g, a.selected)
	if err != nil {
		return nil, err
	}
	orphaned := map[string]struct{}{}
	for _, p := range paths {
		info := a.selected[p]
		st := PathStat{Path: p, Commits: info.commits}
		dup := ""
		for blob := range info.blobs {
			st.Size += sizes[blob]
			// Empty content surviving elsewhere (placeholder files) reveals nothing.
			if other, ok := a.seen[blob]; ok && sizes[blob] > 0 && (dup == "" || other < dup) {
				dup = other
			}
		}
		r.Paths = append(r.Paths, st)
		for blob := range info.blobs {
			if _, shared := a.seen[blob]; !shared {
				orphaned[blob] = struct{}{}
			}
		}
		if dup != "" {
			r.Duplicates = append(r.Duplicates, Duplicate{Path: p, Other: dup})
		}
	}
	for blob := range orphaned {
		r.Orphaned = append(r.Orphaned, blob)
	}
	sort.Strings(r.Orphaned)
	return r, nil
}

// blobSizes asks git for the size of every distinct selected blob.
func blobSizes(ctx context.Context, g *git.Git, selected map[string]*pathInfo) (map[string]int64, error) {
	ids := map[string]struct{}{}
	for _, info := range selected {
		for b := range info.blobs {
			ids[b] = struct{}{}
		}
	}
	sizes := make(map[string]int64, len(ids))
	if len(ids) == 0 {
		return sizes, nil
	}
	pr, pw := io.Pipe()
	go func() {
		w := bufio.NewWriter(pw)
		for id := range ids {
			_, _ = w.WriteString(id + "\n")
		}
		pw.CloseWithError(w.Flush())
	}()
	out, err := g.RunInput(ctx, pr, "cat-file", "--batch-check=%(objectname) %(objectsize)")
	_ = pr.Close()
	if err != nil {
		return nil, fmt.Errorf("reading blob sizes: %w", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			return nil, fmt.Errorf("unexpected cat-file output %q", line)
		}
		n, err := strconv.ParseInt(f[1], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("unexpected cat-file output %q", line)
		}
		sizes[f[0]] = n
	}
	return sizes, nil
}
