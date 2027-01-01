package rewrite

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/aaronflorey/git-filterx/internal/git"
	"github.com/aaronflorey/git-filterx/internal/selection"
)

const (
	// CommitMapName is the file in the git directory that records, for every
	// original commit, the commit it became or "pruned".
	CommitMapName = "git-filterx-commit-map"

	marksName = "git-filterx-marks"
	// Rewritten history is built under staging refs so that no real ref moves
	// until the whole import has succeeded; one transaction then moves them.
	stageCommits = "refs/git-filterx-staging/commits"
	stageTagFmt  = "git-filterx-staging-%d"
	tagMarkBase  = 1 << 40
	prunedMarker = "pruned"
)

// ErrRefsChanged marks a rewrite failure at or after the point where refs may
// have moved. Any other Rewrite error leaves every ref as it was.
var ErrRefsChanged = errors.New("refs may already have been updated")

// Result summarises a completed rewrite.
type Result struct {
	Unchanged int // commits that kept their ids
	Recreated int // commits rewritten with new ids
	Pruned    int // commits dropped
	Updated   []string
	Deleted   []string // refs with no surviving history
}

type node struct {
	oid string
	// repl is what children attach to: an object id for a commit that exists
	// in the repository, ":<mark>" for one created by this run, or "" when the
	// commit and all its ancestors are gone.
	repl   string
	pruned bool
	// excluded marks a commit outside the exported range; it keeps its id.
	excluded bool
}

type tagOutcome struct {
	keep bool   // tag object is untouched
	mark string // new tag object, when recreated; empty when the tag is dropped
}

type ref struct {
	name, oid, typ, peeled, peeledType, symref string
}

type rewriter struct {
	match   func(path string) bool
	strip   func(msg []byte) ([]byte, bool)    // nil leaves messages alone
	authors func(header []byte) ([]byte, bool) // nil leaves identities alone
	msg     messageTransform                   // nil leaves messages alone; merge commits are exempt
	g       *git.Git
	out     *bufio.Writer

	tips      map[string]string // ref -> mark of its tip, for implicit parents
	nodes     map[string]*node  // export mark -> commit
	byOID     map[string]*node
	order     []*node
	tags      map[string]*tagOutcome // original tag oid
	tagNames  []string               // staging tag names created
	staged    bool
	nextTagID int
	res       Result
}

// Rewrite streams the repository's history through the selection predicate
// and into git fast-import, then moves every ref to its rewritten target in
// one transaction. Refs are untouched unless the whole import succeeds. rng,
// from Range, limits the rewrite to part of the history.
func Rewrite(ctx context.Context, g *git.Git, sel *selection.Selector, rng []string) (*Result, error) {
	w := &rewriter{
		match: sel.Match, strip: sel.StripCoauthors, authors: sel.ReplaceAuthors, g: g,
		tips: map[string]string{}, nodes: map[string]*node{}, byOID: map[string]*node{},
		tags: map[string]*tagOutcome{},
	}
	return w.rewrite(ctx, rng)
}

// rewrite runs one export/import pass with the rewriter as configured and
// moves every ref to its rewritten target in one transaction.
func (w *rewriter) rewrite(ctx context.Context, rng []string) (*Result, error) {
	gitDir, err := w.g.GitDir(ctx)
	if err != nil {
		return nil, fmt.Errorf("locating git directory: %w", err)
	}
	refs, err := listRefs(ctx, w.g)
	if err != nil {
		return nil, err
	}
	marksPath := filepath.Join(gitDir, marksName)
	_ = os.Remove(marksPath)
	defer func() { _ = os.Remove(marksPath) }()

	if err := w.run(ctx, marksPath, rng); err != nil {
		return nil, err
	}
	marks, err := readMarks(marksPath)
	if err != nil {
		w.cleanStaging(ctx)
		return nil, err
	}
	if err := w.moveRefs(ctx, refs, marks); err != nil {
		w.cleanStaging(ctx)
		return nil, fmt.Errorf("%w: %w", ErrRefsChanged, err)
	}
	if err := w.writeCommitMap(gitDir, marks); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRefsChanged, err)
	}
	return &w.res, nil
}

func (w *rewriter) run(ctx context.Context, marksPath string, rng []string) error {
	exp, err := w.g.Start(ctx, append(ExportArgs(w.g.Version), rng...)...)
	if err != nil {
		return fmt.Errorf("starting export: %w", err)
	}
	imp, err := w.g.StartInput(ctx, "fast-import", "--quiet", "--done", "--export-marks="+marksPath)
	if err != nil {
		exp.Abort()
		return fmt.Errorf("starting import: %w", err)
	}
	w.out = bufio.NewWriterSize(imp.Stdin, 64<<10)

	if err := w.stream(ctx, exp.Stdout); err != nil {
		// Closing the input without "done" makes fast-import exit without
		// moving any ref.
		_ = imp.Stdin.Close()
		importErr := imp.Wait()
		if errors.Is(err, ErrTruncated) {
			if werr := exp.Wait(); werr != nil {
				return fmt.Errorf("export failed: %w", werr)
			}
		} else {
			exp.Abort()
		}
		if errors.Is(err, syscall.EPIPE) || errors.Is(err, io.ErrClosedPipe) {
			return fmt.Errorf("import failed: %w", importErr)
		}
		return err
	}
	if err := imp.Stdin.Close(); err != nil {
		exp.Abort()
		return fmt.Errorf("import failed: %w", err)
	}
	if err := imp.Wait(); err != nil {
		exp.Abort()
		return fmt.Errorf("import failed: %w", err)
	}
	if err := exp.Wait(); err != nil {
		return fmt.Errorf("export failed: %w", err)
	}
	return nil
}

func (w *rewriter) stream(ctx context.Context, in io.Reader) error {
	p := NewParser(in)
	p.KeepRaw = true
	for {
		ev, err := p.Next()
		if err != nil {
			return err
		}
		switch e := ev.(type) {
		case Done:
			_, _ = w.out.WriteString("done\n")
			return w.flush()
		case *Commit:
			err = w.commit(ctx, e)
		case *Reset:
			err = w.reset(e)
		case *Tag:
			err = w.tag(e)
		}
		if err != nil {
			return err
		}
	}
}

func (w *rewriter) lookup(mark string) (*node, error) {
	if n, ok := w.nodes[mark]; ok {
		return n, nil
	}
	if !isMark(mark) {
		n := &node{oid: mark, repl: mark, excluded: true}
		w.nodes[mark] = n
		w.byOID[mark] = n
		return n, nil
	}
	return nil, fmt.Errorf("unsupported construct in export stream: reference to unknown commit %q", mark)
}

func (w *rewriter) reset(r *Reset) error {
	if r.From == "" {
		delete(w.tips, r.Ref)
		return nil
	}
	if _, err := w.lookup(r.From); err != nil {
		return err
	}
	w.tips[r.Ref] = r.From
	return nil
}

func (w *rewriter) commit(ctx context.Context, c *Commit) error {
	if c.OID == "" {
		return errors.New("unsupported construct in export stream: commit without original-oid")
	}
	var parents []*node
	var marks []string
	if c.From != "" {
		marks = append(marks, c.From)
	} else if tip, ok := w.tips[c.Ref]; ok {
		marks = append(marks, tip)
	}
	marks = append(marks, c.Merges...)
	for _, m := range marks {
		n, err := w.lookup(m)
		if err != nil {
			return err
		}
		parents = append(parents, n)
	}
	w.tips[c.Ref] = c.Mark

	var kept []Change
	for _, ch := range c.Changes {
		if !w.match(ch.Path) {
			kept = append(kept, ch)
		}
	}
	affected := len(kept) < len(c.Changes)
	// A first parent outside the range that holds selected paths passes them
	// on, so a commit still holding any is written with its whole filtered
	// tree, and is never pruned onto that parent.
	var dirtyBase bool
	if len(parents) > 0 && parents[0].excluded {
		if w.g == nil {
			return errors.New("unsupported construct in export stream: commit whose parent is outside the range")
		}
		var left []string
		var err error
		if dirtyBase, left, err = boundary(ctx, w.g, w.match, parents[0].oid, c.Changes); err != nil {
			return err
		}
		if dirtyBase {
			affected = len(left) > 0
		}
	}
	if w.strip != nil {
		var stripped bool
		if c.Message, stripped = w.strip(c.Message); stripped {
			affected = true
		}
	}
	if w.authors != nil {
		var replaced bool
		if c.Header, replaced = w.authors(c.Header); replaced {
			affected = true
		}
	}
	if w.msg != nil && len(parents) <= 1 {
		var rewritten bool
		if c.Message, rewritten = w.msg(c.Message); rewritten {
			affected = true
		}
	}
	for _, p := range parents {
		affected = affected || p.repl != p.oid
	}
	n := &node{oid: c.OID}
	w.nodes[c.Mark] = n
	w.byOID[c.OID] = n
	w.order = append(w.order, n)
	if !affected {
		n.repl = c.OID
		w.res.Unchanged++
		return nil
	}

	// New parents: pruned ancestors replaced by their survivors, duplicates
	// collapsed, parents with no surviving history dropped.
	var np []string
	seen := map[string]bool{}
	for _, p := range parents {
		if p.repl != "" && !seen[p.repl] {
			seen[p.repl] = true
			np = append(np, p.repl)
		}
	}
	// The commit's changes are relative to its first parent. When that parent
	// is gone entirely the full filtered tree has to be written instead.
	fullTree := dirtyBase || len(parents) > 0 && parents[0].repl == ""
	merge := len(parents) > 1
	var prune bool
	if merge {
		prune = len(np) <= 1 && len(kept) == 0 && !fullTree
	} else {
		prune = len(c.Changes) > 0 && len(kept) == 0 && !dirtyBase
	}
	if prune {
		n.pruned = true
		if len(np) > 0 {
			n.repl = np[0]
		}
		w.res.Pruned++
		return nil
	}

	n.repl = c.Mark
	w.res.Recreated++
	return w.emitCommit(ctx, c, np, kept, fullTree)
}

func (w *rewriter) emitCommit(ctx context.Context, c *Commit, parents []string, kept []Change, fullTree bool) error {
	b := w.out
	if len(parents) == 0 && w.staged {
		_, _ = b.WriteString("reset " + stageCommits + "\n\n")
	}
	w.staged = true
	_, _ = fmt.Fprintf(b, "commit %s\nmark %s\n", stageCommits, c.Mark)
	_, _ = b.Write(c.Header)
	_, _ = b.Write(dataBlock(c.Message))
	for i, p := range parents {
		kw := "merge"
		if i == 0 {
			kw = "from"
		}
		_, _ = fmt.Fprintf(b, "%s %s\n", kw, p)
	}
	if fullTree {
		entries, err := w.filteredTree(ctx, c.OID)
		if err != nil {
			return err
		}
		_, _ = b.WriteString("deleteall\n")
		for _, e := range entries {
			_, _ = fmt.Fprintf(b, "M %s %s %s\n", e.mode, e.oid, quotePath(e.path))
		}
	} else {
		for _, ch := range kept {
			_, _ = b.WriteString(ch.Line + "\n")
		}
	}
	_, _ = b.WriteString("\n")
	return nil
}

// flush sends buffered output to the import; write errors are sticky, so
// unchecked writes before it still surface here.
func (w *rewriter) flush() error {
	if err := w.out.Flush(); err != nil {
		return fmt.Errorf("writing to import: %w", err)
	}
	return nil
}

type treeEntry struct{ mode, oid, path string }

func (w *rewriter) filteredTree(ctx context.Context, commit string) ([]treeEntry, error) {
	if w.g == nil {
		return nil, errors.New("unsupported construct in export stream: commit whose parent has no surviving history")
	}
	all, err := lsTree(ctx, w.g, commit)
	if err != nil {
		return nil, err
	}
	var entries []treeEntry
	for _, e := range all {
		if !w.match(e.path) {
			entries = append(entries, e)
		}
	}
	return entries, nil
}

// boundary inspects a commit whose first parent is outside the exported range.
// dirty reports whether that parent holds selected paths; left lists those the
// commit's own tree still holds after its changes.
func boundary(ctx context.Context, g *git.Git, match func(string) bool, parent string, changes []Change) (dirty bool, left []string, err error) {
	entries, err := lsTree(ctx, g, parent)
	if err != nil {
		return false, nil, err
	}
	held := map[string]bool{}
	for _, e := range entries {
		if match(e.path) {
			held[e.path] = true
		}
	}
	if len(held) == 0 {
		return false, nil, nil
	}
	for _, ch := range changes {
		if match(ch.Path) {
			held[ch.Path] = ch.Op != 'D'
		}
	}
	for p, ok := range held {
		if ok {
			left = append(left, p)
		}
	}
	return true, left, nil
}

// lsTree lists every file in a commit's tree.
func lsTree(ctx context.Context, g *git.Git, commit string) ([]treeEntry, error) {
	out, err := g.Run(ctx, "ls-tree", "-r", "-z", "--full-tree", commit)
	if err != nil {
		return nil, fmt.Errorf("reading tree of %s: %w", commit, err)
	}
	var entries []treeEntry
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		meta, path, ok := strings.Cut(string(rec), "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 {
			return nil, fmt.Errorf("unexpected ls-tree output %q", rec)
		}
		entries = append(entries, treeEntry{f[0], f[2], path})
	}
	return entries, nil
}

// quotePath C-quotes a path when fast-import would not read it back raw.
func quotePath(p string) string {
	plain := true
	for i := range len(p) {
		if c := p[i]; c < 0x20 || c == 0x7f || c == '"' || c == '\\' {
			plain = false
			break
		}
	}
	if plain {
		return p
	}
	var b strings.Builder
	b.WriteByte('"')
	for i := range len(p) {
		switch c := p[i]; {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '\n':
			b.WriteString(`\n`)
		case c < 0x20 || c == 0x7f:
			fmt.Fprintf(&b, `\%03o`, c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func (w *rewriter) tag(t *Tag) error {
	if t.OID == "" {
		return errors.New("unsupported construct in export stream: tag without original-oid")
	}
	target, err := w.lookup(t.From)
	if err != nil {
		return err
	}
	switch target.repl {
	case target.oid:
		w.tags[t.OID] = &tagOutcome{keep: true}
	case "":
		w.tags[t.OID] = &tagOutcome{}
	default:
		// Signed tags were stripped by the export; a re-created tag is unsigned.
		w.nextTagID++
		name := fmt.Sprintf(stageTagFmt, w.nextTagID)
		mark := fmt.Sprintf(":%d", tagMarkBase+w.nextTagID)
		w.tagNames = append(w.tagNames, name)
		w.tags[t.OID] = &tagOutcome{mark: mark}
		_, _ = fmt.Fprintf(w.out, "tag %s\nmark %s\nfrom %s\n", name, mark, target.repl)
		_, _ = w.out.Write(t.Header)
	}
	return w.flush()
}

func listRefs(ctx context.Context, g *git.Git) ([]ref, error) {
	out, err := g.Run(ctx, "for-each-ref", "--format=%(refname)%00%(objectname)%00%(objecttype)%00%(*objectname)%00%(*objecttype)%00%(symref)")
	if err != nil {
		return nil, fmt.Errorf("listing refs: %w", err)
	}
	var refs []ref
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if l == "" {
			continue
		}
		f := strings.Split(l, "\x00")
		if len(f) != 6 {
			return nil, fmt.Errorf("unexpected for-each-ref output %q", l)
		}
		refs = append(refs, ref{f[0], f[1], f[2], f[3], f[4], f[5]})
	}
	return refs, nil
}

func readMarks(path string) (map[string]string, error) {
	b, err := os.ReadFile(path) //nolint:gosec // file this run created inside the git directory
	if err != nil {
		return nil, fmt.Errorf("reading import marks: %w", err)
	}
	marks := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if l == "" {
			continue
		}
		mark, oid, ok := strings.Cut(l, " ")
		if !ok {
			return nil, fmt.Errorf("unexpected import marks line %q", l)
		}
		marks[mark] = oid
	}
	return marks, nil
}

// resolve turns a node's replacement into an object id; "" means none.
func resolve(repl string, marks map[string]string) (string, error) {
	if !strings.HasPrefix(repl, ":") {
		return repl, nil
	}
	oid, ok := marks[repl]
	if !ok {
		return "", fmt.Errorf("import did not report mark %s", repl)
	}
	return oid, nil
}

// moveRefs points every ref at its rewritten target in one transaction and
// removes the staging refs.
func (w *rewriter) moveRefs(ctx context.Context, refs []ref, marks map[string]string) error {
	var tx strings.Builder
	tx.WriteString("start\n")
	for _, r := range refs {
		if r.symref != "" {
			continue // follows its target
		}
		target, err := w.target(r, marks)
		if err != nil {
			return err
		}
		switch target {
		case r.oid:
		case "":
			fmt.Fprintf(&tx, "delete %s %s\n", r.name, r.oid)
			w.res.Deleted = append(w.res.Deleted, r.name)
		default:
			fmt.Fprintf(&tx, "update %s %s %s\n", r.name, target, r.oid)
			w.res.Updated = append(w.res.Updated, r.name)
		}
	}
	for _, name := range w.stagingRefs() {
		fmt.Fprintf(&tx, "delete %s\n", name)
	}
	tx.WriteString("prepare\ncommit\n")
	if _, err := w.g.RunInput(ctx, strings.NewReader(tx.String()), "update-ref", "--stdin"); err != nil {
		return fmt.Errorf("updating refs: %w", err)
	}
	return nil
}

func (w *rewriter) stagingRefs() []string {
	var names []string
	if w.staged {
		names = append(names, stageCommits)
	}
	for _, n := range w.tagNames {
		names = append(names, "refs/tags/"+n)
	}
	return names
}

// cleanStaging removes the staging refs after a failure, best effort.
func (w *rewriter) cleanStaging(ctx context.Context) {
	for _, name := range w.stagingRefs() {
		_, _ = w.g.Run(context.WithoutCancel(ctx), "update-ref", "-d", name)
	}
}

// target returns the object id a ref should point at, or "" to delete it.
func (w *rewriter) target(r ref, marks map[string]string) (string, error) {
	switch r.typ {
	case "commit":
		n, ok := w.byOID[r.oid]
		if !ok {
			return "", fmt.Errorf("ref %s points at commit %s which the export did not contain", r.name, r.oid)
		}
		return resolve(n.repl, marks)
	case "tag":
		t, ok := w.tags[r.oid]
		if !ok || r.peeledType != "commit" {
			return "", fmt.Errorf("ref %s is a tag of something other than a commit, which is not supported", r.name)
		}
		switch {
		case t.keep:
			return r.oid, nil
		case t.mark == "":
			return "", nil
		}
		return resolve(t.mark, marks)
	}
	return "", fmt.Errorf("ref %s points at a %s, which is not supported", r.name, r.typ)
}

func (w *rewriter) writeCommitMap(gitDir string, marks map[string]string) error {
	var b strings.Builder
	for _, n := range w.order {
		to := prunedMarker
		if !n.pruned {
			var err error
			if to, err = resolve(n.repl, marks); err != nil {
				return err
			}
		}
		fmt.Fprintf(&b, "%s %s\n", n.oid, to)
	}
	path := filepath.Join(gitDir, CommitMapName)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return fmt.Errorf("saving commit map: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("saving commit map: %w", err)
	}
	return nil
}

// Filter is the pure stream seam of the engine: it rewrites an export stream
// into an import stream, dropping every change to a path match selects. Output
// is written only when the whole stream is valid; on any error nothing is
// written. Commits whose first parent has no surviving history need the
// repository's tree and are rejected here.
func Filter(in io.Reader, out io.Writer, match func(path string) bool) error {
	var buf bytes.Buffer
	w := &rewriter{
		match: match,
		out:   bufio.NewWriter(&buf),
		tips:  map[string]string{}, nodes: map[string]*node{}, byOID: map[string]*node{},
		tags: map[string]*tagOutcome{},
	}
	if err := w.stream(context.Background(), in); err != nil {
		return err
	}
	if _, err := out.Write(buf.Bytes()); err != nil {
		return fmt.Errorf("writing filtered stream: %w", err)
	}
	return nil
}
