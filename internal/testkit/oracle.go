package testkit

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type treeEntry struct{ Mode, Type, OID string }

type commitInfo struct {
	ID       string
	Parents  []string
	Identity string // author, committer and message; stable across rewriting
	Tree     map[string]treeEntry
}

type fileInfo struct {
	Mode    os.FileMode
	Data    string // content, or link target for symlinks
	ModTime int64
}

// Snapshot is a pre-run record of a repository, taken with plain git and
// file reads.
type Snapshot struct {
	Refs    map[string]string // ref name -> object id
	RefType map[string]string // ref name -> object type
	Peeled  map[string]string // annotated tag ref -> tagged object id
	Head    string
	Commits map[string]*commitInfo
	// BlobPaths records every path each blob was ever stored at.
	BlobPaths map[string]map[string]bool
	Files     map[string]fileInfo
	// Tracked is the set of paths in the HEAD tree; only these are deleted
	// from the working tree. Untracked and ignored files are never touched.
	Tracked map[string]bool
}

// Snapshot records the repository state.
func (r *Repo) Snapshot() *Snapshot {
	r.T.Helper()
	s := &Snapshot{
		Refs: map[string]string{}, RefType: map[string]string{}, Peeled: map[string]string{},
		Commits: map[string]*commitInfo{}, BlobPaths: map[string]map[string]bool{},
	}
	for _, l := range lines(r.Git("for-each-ref", "--format=%(refname) %(objectname) %(objecttype) %(*objectname)")) {
		f := strings.Fields(l)
		s.Refs[f[0]], s.RefType[f[0]] = f[1], f[2]
		if len(f) > 3 {
			s.Peeled[f[0]] = f[3]
		}
	}
	if out, err := r.TryGit("rev-parse", "HEAD"); err == nil {
		s.Head = strings.TrimSpace(out)
	}
	if out, err := r.TryGit("rev-list", "--all", "--parents"); err == nil {
		for _, l := range lines(out) {
			f := strings.Fields(l)
			c := &commitInfo{ID: f[0], Parents: f[1:], Identity: r.identity(f[0]), Tree: r.tree(f[0])}
			s.Commits[c.ID] = c
			for p, e := range c.Tree {
				if e.Type != "blob" {
					continue
				}
				if s.BlobPaths[e.OID] == nil {
					s.BlobPaths[e.OID] = map[string]bool{}
				}
				s.BlobPaths[e.OID][p] = true
			}
		}
	}
	s.Tracked = map[string]bool{}
	if c, ok := s.Commits[s.Head]; ok {
		for p := range c.Tree {
			s.Tracked[p] = true
		}
	}
	s.Files = r.workFiles(true)
	return s
}

func lines(s string) []string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// identity strips tree, parent and signature headers from a raw commit.
func (r *Repo) identity(id string) string {
	raw := r.Git("cat-file", "commit", id)
	head, msg, _ := strings.Cut(raw, "\n\n")
	var keep []string
	for _, l := range strings.Split(head, "\n") {
		if strings.HasPrefix(l, "author ") || strings.HasPrefix(l, "committer ") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n") + "\n\n" + msg
}

func (r *Repo) tree(id string) map[string]treeEntry {
	out := r.Git("ls-tree", "-r", "-z", "--full-tree", id)
	t := map[string]treeEntry{}
	for _, rec := range strings.Split(out, "\x00") {
		if rec == "" {
			continue
		}
		meta, path, _ := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		t[path] = treeEntry{f[0], f[1], f[2]}
	}
	return t
}

func (r *Repo) workFiles(withTimes bool) map[string]fileInfo {
	files := map[string]fileInfo{}
	err := filepath.WalkDir(r.Work, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		rel, _ := filepath.Rel(r.Work, p)
		if rel == ".git" {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		info := fileInfo{Mode: fi.Mode()}
		if withTimes {
			info.ModTime = fi.ModTime().UnixNano()
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			t, err := os.Readlink(p)
			if err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
			info.Data = t
		} else {
			b, err := os.ReadFile(p) //nolint:gosec // fixture path
			if err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
			info.Data = string(b)
		}
		files[filepath.ToSlash(rel)] = info
		return nil
	})
	if err != nil {
		r.T.Fatal(err)
	}
	return files
}

// Expect describes what a run should have done.
type Expect struct {
	// Selected reports whether a file path is selected for removal.
	Selected func(path string) bool
	// RemovedRefs lists refs that may legitimately disappear (for instance a
	// branch whose every commit was selected-only).
	RemovedRefs []string
	// Keep means selected files stay in the working tree.
	Keep bool
}

// Verify checks the repository against the snapshot taken before a run and
// returns every violated property.
func (s *Snapshot) Verify(r *Repo, x Expect) []string {
	r.T.Helper()
	var p []string
	add := func(f string, a ...any) { p = append(p, fmt.Sprintf(f, a...)) }
	after := r.Snapshot()

	// Commit map: survivors keep identity and gain the filtered tree; pruned
	// commits must be justified; parents map to nearest surviving ancestors.
	byIdent := map[string]string{}
	for id, c := range after.Commits {
		if _, dup := byIdent[c.Identity]; dup {
			add("ambiguous commit identity (fixtures need unique messages): %q", firstLine(c.Identity))
		}
		byIdent[c.Identity] = id
	}
	filtered := func(c *commitInfo) map[string]treeEntry {
		t := map[string]treeEntry{}
		for path, e := range c.Tree {
			if !x.Selected(path) {
				t[path] = e
			}
		}
		return t
	}
	survives := func(id string) bool { _, ok := byIdent[s.Commits[id].Identity]; return ok }
	var nearest func(id string) (string, bool)
	nearest = func(id string) (string, bool) {
		if survives(id) {
			return id, true
		}
		c := s.Commits[id]
		if len(c.Parents) == 0 {
			return "", false
		}
		return nearest(c.Parents[0])
	}
	for id, c := range s.Commits {
		newID, ok := byIdent[c.Identity]
		name := firstLine(c.Identity[strings.Index(c.Identity, "\n\n")+2:])
		if !ok {
			ft := filtered(c)
			justified := false
			if len(c.Parents) == 0 {
				justified = len(ft) == 0
			} else {
				for _, par := range c.Parents {
					if treesEqual(ft, filtered(s.Commits[par])) {
						justified = true
					}
				}
				if len(c.Parents) == 1 && treesEqual(c.Tree, s.Commits[c.Parents[0]].Tree) {
					justified = false // originally empty commits must be kept
				}
			}
			if !justified {
				add("commit %q was dropped without becoming empty", name)
			}
			continue
		}
		nc := after.Commits[newID]
		if !treesEqual(nc.Tree, filtered(c)) {
			add("commit %q tree is not the original minus selected paths", name)
		}
		want := map[string]bool{}
		for _, par := range c.Parents {
			if n, ok := nearest(par); ok {
				want[byIdent[s.Commits[n].Identity]] = true
			}
		}
		got := map[string]bool{}
		for _, par := range nc.Parents {
			got[par] = true
		}
		if !sameSet(want, got) {
			add("commit %q parents %v, want %v", name, keys(got), keys(want))
		}
		// Preserved ids: untouched history keeps its hashes (and signatures).
		if s.untouched(id, x.Selected) && newID != id {
			add("commit %q has no affected history but its id changed", name)
		}
	}

	// Refs.
	removed := map[string]bool{}
	for _, n := range x.RemovedRefs {
		removed[n] = true
	}
	for name, oid := range s.Refs {
		newOID, ok := after.Refs[name]
		if !ok {
			if !removed[name] {
				add("ref %s disappeared", name)
			}
			continue
		}
		if after.RefType[name] != s.RefType[name] {
			add("ref %s changed type %s -> %s", name, s.RefType[name], after.RefType[name])
		}
		if s.RefType[name] == "tag" && r.Git("for-each-ref", "--format=%(contents)", name) == "" {
			add("annotated tag %s lost its message", name)
		}
		if _, isCommit := s.Commits[oid]; !isCommit && s.RefType[name] != "tag" {
			continue
		}
		tgt := oid
		if s.RefType[name] == "tag" {
			tgt = s.Peeled[name]
			if _, isCommit := s.Commits[tgt]; !isCommit {
				continue
			}
		}
		if n, ok := nearest(tgt); ok {
			want := byIdent[s.Commits[n].Identity]
			if got := strings.TrimSpace(r.Git("rev-parse", newOID+"^{commit}")); got != want {
				add("ref %s points at %s, want %s", name, got, want)
			}
		} else if !removed[name] {
			add("ref %s targets a fully removed history but was not declared removable", name)
		}
	}
	for name := range after.Refs {
		if _, ok := s.Refs[name]; !ok {
			add("unexpected new ref %s", name)
		}
	}

	// No selected path reachable; selected-only blobs physically absent.
	for id, c := range after.Commits {
		for path := range c.Tree {
			if x.Selected(path) {
				add("selected path %q reachable in commit %s", path, id)
			}
		}
	}
	for oid, paths := range s.BlobPaths {
		all := true
		for path := range paths {
			if !x.Selected(path) {
				all = false
			}
		}
		if all {
			if _, err := r.TryGit("cat-file", "-e", oid); err == nil {
				add("removed blob %s still in the object database", oid)
			}
		}
	}

	// Working tree.
	for path, f := range s.Files {
		cur, exists := after.Files[path]
		switch {
		case x.Selected(path) && s.Tracked[path] && !x.Keep:
			if exists {
				add("selected file %q still in the working tree", path)
			}
		case !exists:
			add("working file %q is missing", path)
		case cur.Data != f.Data || cur.Mode != f.Mode:
			add("working file %q changed", path)
		case cur.ModTime != f.ModTime:
			add("working file %q mtime changed", path)
		}
	}
	for path := range after.Files {
		if _, ok := s.Files[path]; !ok {
			add("unexpected new working file %q", path)
		}
	}

	p = append(p, r.cleanliness()...)
	sort.Strings(p)
	return p
}

// VerifyRestored checks that the repository matches the snapshot exactly:
// refs, HEAD, commits and working file contents.
func (s *Snapshot) VerifyRestored(r *Repo) []string {
	r.T.Helper()
	var p []string
	after := r.Snapshot()
	if !sameMap(s.Refs, after.Refs) {
		p = append(p, fmt.Sprintf("refs differ: before %v after %v", s.Refs, after.Refs))
	}
	if s.Head != after.Head {
		p = append(p, fmt.Sprintf("HEAD %s, want %s", after.Head, s.Head))
	}
	for id := range s.Commits {
		if _, ok := after.Commits[id]; !ok {
			p = append(p, "commit missing after restore: "+id)
		}
	}
	for path, f := range s.Files {
		cur, ok := after.Files[path]
		if !ok || cur.Data != f.Data || cur.Mode != f.Mode {
			p = append(p, fmt.Sprintf("working file %q not restored", path))
		}
	}
	for path := range after.Files {
		if _, ok := s.Files[path]; !ok {
			p = append(p, fmt.Sprintf("unexpected working file %q after restore", path))
		}
	}
	if out, err := r.TryGit("fsck", "--strict", "--full", "--no-reflogs"); err != nil {
		p = append(p, "fsck failed: "+out+err.Error())
	}
	return p
}

// cleanliness checks empty reflogs, no unreachable objects and strict fsck.
func (r *Repo) cleanliness() []string {
	var p []string
	for _, args := range [][]string{{"reflog", "show", "--all"}, {"reflog", "show", "HEAD"}} {
		if out, err := r.TryGit(args...); err == nil && strings.TrimSpace(out) != "" {
			p = append(p, "reflog not empty: "+firstLine(out))
		}
	}
	_ = filepath.WalkDir(filepath.Join(r.Work, ".git", "logs"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(path); len(bytes.TrimSpace(b)) > 0 { //nolint:gosec // fixture path
				p = append(p, "non-empty reflog file "+path)
			}
		}
		return nil
	})
	out, err := r.TryGit("fsck", "--strict", "--full", "--unreachable", "--no-reflogs")
	if err != nil {
		p = append(p, "fsck --strict failed: "+err.Error())
	}
	for _, l := range lines(out) {
		if strings.HasPrefix(l, "unreachable") {
			p = append(p, "unreachable object remains: "+l)
		}
	}
	return p
}

func (s *Snapshot) untouched(id string, sel func(string) bool) bool {
	c := s.Commits[id]
	for path := range c.Tree {
		if sel(path) {
			return false
		}
	}
	for _, par := range c.Parents {
		if !s.untouched(par, sel) {
			return false
		}
	}
	return true
}

func treesEqual(a, b map[string]treeEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func sameSet(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

func sameMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func keys(m map[string]bool) []string {
	k := make([]string, 0, len(m))
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return l
}
