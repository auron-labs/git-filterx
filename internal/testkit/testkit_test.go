package testkit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFixtureGuard(t *testing.T) {
	r := New(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(r.Work, "escape")); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"parent traversal": "../../escape.txt",
		"absolute outside": filepath.Join(outside, "x"),
		"symlink escape":   "escape/x",
	} {
		if err := r.Guard(path); err == nil {
			t.Errorf("%s: guard accepted %q", name, path)
		}
	}
	for _, path := range []string{"a/b.txt", filepath.Join(r.Root, "other")} {
		if err := r.Guard(path); err != nil {
			t.Errorf("guard rejected %q: %v", path, err)
		}
	}
}

func selected(p string) bool { return p == "secret.env" || strings.HasPrefix(p, "keys/") }

// historyFixture builds a small history that touches selected paths.
func historyFixture(t *testing.T) *Repo {
	r := New(t)
	r.Write("a.txt", "one\n")
	r.Commit("add a")
	r.Write("secret.env", "TOKEN=1\n")
	r.Write("keys/id", "key\n")
	r.Commit("add secrets")
	r.Write("a.txt", "two\n")
	r.Commit("edit a")
	r.Git("tag", "light")
	r.Git("tag", "-a", "ann", "-m", "annotated")
	r.Git("checkout", "-q", "-b", "side", "HEAD~1")
	r.Write("secret.env", "TOKEN=2\n")
	r.Commit("only secret on side")
	r.Write("b.txt", "bee\n")
	r.Commit("add b")
	r.Git("checkout", "-q", "main")
	r.Merge("merge side", "side")
	r.Write("run.sh", "#!/bin/sh\n")
	r.Remove("run.sh")
	return r
}

// rewrite stands in for the tool, using git filter-branch.
func rewrite(r *Repo) {
	r.Git("filter-branch", "-f", "--prune-empty", "--tag-name-filter", "cat", "--index-filter",
		"git rm -r -q --cached --ignore-unmatch -- secret.env keys", "--", "--all")
	for _, l := range lines(r.Git("for-each-ref", "--format=%(refname)", "refs/original/")) {
		r.Git("update-ref", "-d", l)
	}
	r.Git("reflog", "expire", "--expire=now", "--all")
	r.Git("gc", "-q", "--prune=now")
}

// rewriteWith is rewrite with extra filter-branch arguments and a custom
// index filter, used to produce deliberately wrong results.
func rewriteWith(r *Repo, indexFilter string, extra ...string) {
	args := append([]string{"filter-branch", "-f", "--tag-name-filter", "cat", "--index-filter", indexFilter}, extra...)
	r.Git(append(args, "--", "--all")...)
	for _, l := range lines(r.Git("for-each-ref", "--format=%(refname)", "refs/original/")) {
		r.Git("update-ref", "-d", l)
	}
	r.Git("reflog", "expire", "--expire=now", "--all")
	r.Git("gc", "-q", "--prune=now")
}

const removeSelected = "git rm -r -q --cached --ignore-unmatch -- secret.env keys"

func TestOracleSelfDetectsWrongTree(t *testing.T) {
	r := historyFixture(t)
	snap := r.Snapshot()
	rewriteWith(r, removeSelected+" b.txt", "--prune-empty")
	if p := snap.Verify(r, Expect{Selected: selected}); !containsAny(p, "tree is not the original minus selected paths") {
		t.Errorf("wrong tree not detected: %v", p)
	}
}

func TestOracleSelfDetectsWrongParents(t *testing.T) {
	r := historyFixture(t)
	snap := r.Snapshot()
	rewriteWith(r, removeSelected, "--prune-empty", "--parent-filter", "cat >/dev/null")
	if p := snap.Verify(r, Expect{Selected: selected}); !containsAny(p, "parents") {
		t.Errorf("wrong parents not detected: %v", p)
	}
}

func TestOracleSelfDetectsChangedIDInUntouchedHistory(t *testing.T) {
	r := historyFixture(t)
	snap := r.Snapshot()
	root := strings.TrimSpace(r.Git("rev-list", "--max-parents=0", "HEAD"))
	rewriteWith(r, `if [ "$GIT_COMMIT" = `+root+` ]; then git rm -q --cached a.txt; fi; `+removeSelected)
	if p := snap.Verify(r, Expect{Selected: selected}); !containsAny(p, "id changed") {
		t.Errorf("changed id not detected: %v", p)
	}
}

func TestOracleSelfDetectsPrunedOriginallyEmptyCommit(t *testing.T) {
	r := New(t)
	r.Write("a.txt", "one\n")
	r.Commit("add a")
	r.CommitEmpty("deliberately empty")
	r.Write("secret.env", "TOKEN=1\n")
	r.Commit("add secret")
	snap := r.Snapshot()
	rewriteWith(r, removeSelected, "--prune-empty")
	if p := snap.Verify(r, Expect{Selected: selected}); !containsAny(p, `"deliberately empty" was dropped without becoming empty`) {
		t.Errorf("pruned originally empty commit not detected: %v", p)
	}
}

func TestOracleSelfDetectsMisdirectedRefs(t *testing.T) {
	r := historyFixture(t)
	// An annotated tag on a commit that becomes empty and is pruned.
	r.Git("tag", "-a", "on-pruned", "-m", "on pruned", "HEAD~1^")
	snap := r.Snapshot()
	rewrite(r)
	if p := snap.Verify(r, Expect{Selected: selected}); len(p) != 0 {
		t.Fatalf("correct retargeting rejected:\n%s", strings.Join(p, "\n"))
	}
	head := strings.TrimSpace(r.Git("rev-parse", "HEAD"))
	r.Git("update-ref", "refs/tags/light", head)
	r.Git("tag", "-f", "-a", "-m", "on pruned", "on-pruned", head)
	p := snap.Verify(r, Expect{Selected: selected})
	if !containsAny(p, "ref refs/tags/light points at") {
		t.Errorf("misdirected lightweight tag not detected: %v", p)
	}
	if !containsAny(p, "ref refs/tags/on-pruned points at") {
		t.Errorf("misdirected annotated tag on pruned commit not detected: %v", p)
	}
}

func TestOracleSelfIgnoresUntrackedSelectedFile(t *testing.T) {
	r := historyFixture(t)
	r.Write("keys/local", "never committed\n")
	snap := r.Snapshot()
	rewrite(r)
	if p := snap.Verify(r, Expect{Selected: selected}); len(p) != 0 {
		t.Fatalf("untracked selected file wrongly expected gone:\n%s", strings.Join(p, "\n"))
	}
	r.Remove("keys/local")
	if p := snap.Verify(r, Expect{Selected: selected}); !containsAny(p, `working file "keys/local" is missing`) {
		t.Errorf("deleted untracked file not detected: %v", p)
	}
}

func TestOracleSelfAcceptsCorrectRewrite(t *testing.T) {
	r := historyFixture(t)
	snap := r.Snapshot()
	rewrite(r)
	if p := snap.Verify(r, Expect{Selected: selected}); len(p) != 0 {
		t.Fatalf("oracle rejected a correct rewrite:\n%s", strings.Join(p, "\n"))
	}
}

func TestOracleSelfDetectsUnfilteredHistory(t *testing.T) {
	r := historyFixture(t)
	snap := r.Snapshot()
	p := snap.Verify(r, Expect{Selected: selected})
	want := []string{"selected path", "removed blob", "selected file"}
	for _, w := range want {
		if !containsAny(p, w) {
			t.Errorf("no problem mentioning %q in %v", w, p)
		}
	}
}

func TestOracleSelfDetectsRefAndWorkingFileDamage(t *testing.T) {
	r := historyFixture(t)
	snap := r.Snapshot()
	rewrite(r)
	r.Git("tag", "-d", "light")
	r.Write("a.txt", "tampered\n")
	p := snap.Verify(r, Expect{Selected: selected})
	if !containsAny(p, "ref refs/tags/light disappeared") {
		t.Errorf("missing ref not detected: %v", p)
	}
	if !containsAny(p, `working file "a.txt" changed`) {
		t.Errorf("changed working file not detected: %v", p)
	}
}

func TestOracleSelfDetectsLeftoverReflogAndUnreachable(t *testing.T) {
	r := historyFixture(t)
	snap := r.Snapshot()
	r.Git("filter-branch", "-f", "--prune-empty", "--tag-name-filter", "cat", "--index-filter",
		"git rm -r -q --cached --ignore-unmatch -- secret.env keys", "--", "--all")
	p := snap.Verify(r, Expect{Selected: selected})
	if !containsAny(p, "reflog not empty") {
		t.Errorf("reflog not detected: %v", p)
	}
	if !containsAny(p, "unreachable object remains") && !containsAny(p, "still in the object database") {
		t.Errorf("leftover objects not detected: %v", p)
	}
}

func TestOracleSelfKeepSemantics(t *testing.T) {
	r := historyFixture(t)
	snap := r.Snapshot()
	rewrite(r)
	// The stand-in deletes selected files; with Keep they must still exist.
	p := snap.Verify(r, Expect{Selected: selected, Keep: true})
	if !containsAny(p, `working file "secret.env" is missing`) {
		t.Errorf("kept file removal not detected: %v", p)
	}
}

func TestOracleSelfRestoreRoundTrip(t *testing.T) {
	r := historyFixture(t)
	snap := r.Snapshot()
	backup := filepath.Join(r.Root, "backup")
	cp(t, r.Work, backup)
	rewrite(r)
	if p := snap.VerifyRestored(r); len(p) == 0 {
		t.Fatal("rewritten repository reported as restored")
	}
	if err := os.RemoveAll(r.Work); err != nil {
		t.Fatal(err)
	}
	cp(t, backup, r.Work)
	if p := snap.VerifyRestored(r); len(p) != 0 {
		t.Fatalf("restored repository rejected:\n%s", strings.Join(p, "\n"))
	}
}

func TestHarnessRunsCommandTree(t *testing.T) {
	r := New(t)
	res := r.Run("--version")
	if res.Err != nil || !strings.Contains(res.Stdout, "test") {
		t.Fatalf("version: %+v", res)
	}
}

func cp(t *testing.T, from, to string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "cp", "-Rp", from, to) //nolint:gosec // fixture paths
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cp: %v: %s", err, out)
	}
}

func containsAny(ps []string, sub string) bool {
	for _, p := range ps {
		if strings.Contains(p, sub) {
			return true
		}
	}
	return false
}
