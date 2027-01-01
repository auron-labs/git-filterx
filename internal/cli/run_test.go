package cli_test

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/exit"
	"github.com/aaronflorey/git-filterx/internal/testkit"
)

var purgeArgs = []string{"run", "--yes", "--include", "**/.env", "--include", "**/*.pem"}

func purgeSelected(p string) bool { return path.Base(p) == ".env" || strings.HasSuffix(p, ".pem") }

// purgeFixture covers pruned commits, an originally empty commit, an
// annotated tag and a branch on pruned commits, a remote-tracking ref, a
// branch with no surviving history, a merge whose first parent disappears,
// checkpoint refs outside branches holding selected files no branch has, and
// untracked, ignored and untracked-but-selected working files.
func purgeFixture(t *testing.T) *testkit.Repo {
	t.Helper()
	r := testkit.New(t)
	r.Write("a.txt", "a\n")
	r.Write(".gitignore", "ignored.log\n")
	r.Commit("init")
	r.Write(".env", "SECRET=1\n")
	r.Write("dir/key.pem", "KEY\n")
	r.Commit("add secrets")
	r.Write("a.txt", "a2\n")
	r.Commit("edit a")
	r.Write(".env", "SECRET=2\n")
	r.Commit("rotate secret")
	r.Git("branch", "feature")
	r.CommitEmpty("empty commit")
	r.Git("tag", "-a", "-m", "release one", "v1")
	r.Git("tag", "v1-light")
	r.Git("update-ref", "refs/remotes/origin/main", "HEAD")
	r.Write("b.txt", "b\n")
	r.Write("sub/.env", "X=1\n")
	r.Commit("add b")
	r.Write("draft.txt", "d\n")
	r.Write("scratch/.env", "CHECKPOINT=1\n")
	r.Commit("checkpoint")
	r.Git("update-ref", "refs/t3/checkpoints/a/ordinal/0", "HEAD~1")
	r.Git("update-ref", "refs/t3/checkpoints/a/ordinal/1", "HEAD")
	r.Git("reset", "-q", "--hard", "HEAD~1")

	r.Git("checkout", "-q", "--orphan", "onlysecret")
	r.Git("rm", "-rfq", ".")
	r.Write("only/.env", "ONLY=1\n")
	r.Commit("only secret")
	r.Git("checkout", "-q", "-b", "joined")
	r.Git("merge", "-q", "--allow-unrelated-histories", "--no-ff", "-m", "join histories", "main")
	r.Git("checkout", "-q", "main")

	r.Write("untracked.txt", "u\n")
	r.Write("other/.env", "U=1\n")
	r.Write("ignored.log", "i\n")
	return r
}

func runPurge(t *testing.T, r *testkit.Repo) (*testkit.Snapshot, testkit.Result) {
	t.Helper()
	snap := r.Snapshot()
	res := r.Run(purgeArgs...)
	if res.Err != nil {
		t.Fatalf("run: %v\n%s", res.Err, res.Stderr)
	}
	return snap, res
}

func TestRunPurgeSatisfiesOracle(t *testing.T) {
	r := purgeFixture(t)
	snap, _ := runPurge(t, r)

	for _, p := range snap.Verify(r, testkit.Expect{Selected: purgeSelected, RemovedRefs: []string{"refs/heads/onlysecret"}}) {
		t.Error(p)
	}
}

func TestRunPurgeRemovesRemovedContentFromObjectStore(t *testing.T) {
	r := purgeFixture(t)
	secret := strings.TrimSpace(r.Git("rev-parse", "main~4:.env"))
	_, _ = runPurge(t, r)

	if _, err := r.TryGit("cat-file", "-e", secret); err == nil {
		t.Error("blob that only existed at a selected path is still present")
	}
	if out := strings.TrimSpace(r.Git("reflog", "show", "--all")); out != "" {
		t.Errorf("reflog not empty:\n%s", out)
	}
	r.Git("fsck", "--strict", "--full")
}

func TestRunCommitMapRecordsEveryOriginalCommit(t *testing.T) {
	r := purgeFixture(t)
	before := strings.Fields(r.Git("rev-list", "--all"))
	initial := strings.TrimSpace(r.Git("rev-parse", "main~5"))
	pruned := strings.TrimSpace(r.Git("rev-parse", "main~4"))
	edit := strings.TrimSpace(r.Git("rev-parse", "main~3"))
	_, _ = runPurge(t, r)

	b, err := os.ReadFile(filepath.Join(r.Work, ".git", "git-filterx-commit-map"))
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		f := strings.Fields(l)
		m[f[0]] = f[1]
	}
	for _, id := range before {
		if _, ok := m[id]; !ok {
			t.Errorf("commit %s missing from the commit map", id)
		}
	}
	if m[initial] != initial {
		t.Errorf("untouched commit mapped to %s, want itself", m[initial])
	}
	if m[pruned] != "pruned" {
		t.Errorf("commit with only selected changes mapped to %s, want pruned", m[pruned])
	}
	if newID := m[edit]; newID == edit || strings.Contains(r.Git("ls-tree", "-r", "--name-only", newID), ".env") {
		t.Errorf("descendant of a selected change mapped to %s", newID)
	}
}

func TestRunRefsMoveToNearestSurvivingAncestor(t *testing.T) {
	r := purgeFixture(t)
	_, res := runPurge(t, r)

	wantEdit := strings.TrimSpace(r.Git("log", "-1", "--format=%H", "--grep=^edit a$", "main"))
	if got := strings.TrimSpace(r.Git("rev-parse", "feature")); got != wantEdit {
		t.Errorf("feature at %s, want the rewritten 'edit a' %s", got, wantEdit)
	}
	if got := strings.TrimSpace(r.Git("rev-parse", "refs/remotes/origin/main")); got != strings.TrimSpace(r.Git("rev-parse", "main~1")) {
		t.Errorf("remote-tracking ref at %s, want the rewritten empty commit", got)
	}
	if got := strings.TrimSpace(r.Git("rev-parse", "v1^{commit}")); got != strings.TrimSpace(r.Git("rev-parse", "v1-light")) {
		t.Errorf("annotated tag peels to %s, want the lightweight tag's commit", got)
	}
	if _, err := r.TryGit("rev-parse", "--verify", "-q", "refs/heads/onlysecret"); err == nil {
		t.Error("branch without surviving history still exists")
	}
	if !strings.Contains(res.Stdout, "refs/heads/onlysecret") {
		t.Errorf("report does not list the deleted ref:\n%s", res.Stdout)
	}
}

func TestRunRefsMergeLosingFirstParentKeepsFilteredTree(t *testing.T) {
	r := purgeFixture(t)
	_, _ = runPurge(t, r)

	parents := strings.Fields(r.Git("rev-list", "--parents", "-1", "joined"))[1:]
	if len(parents) != 1 || parents[0] != strings.TrimSpace(r.Git("rev-parse", "main")) {
		t.Errorf("joined parents %v, want main's tip only", parents)
	}
	if got, want := r.Git("ls-tree", "-r", "joined"), r.Git("ls-tree", "-r", "main"); got != want {
		t.Errorf("joined tree differs from main:\n%s\nwant\n%s", got, want)
	}
}

func TestRunWorkingTreeDeletesOnlySelectedTrackedFiles(t *testing.T) {
	r := purgeFixture(t)
	_, _ = runPurge(t, r)

	for _, p := range []string{".env", "sub/.env", "dir/key.pem"} {
		if _, err := os.Lstat(filepath.Join(r.Work, p)); err == nil {
			t.Errorf("selected tracked file %s still present", p)
		}
	}
	if _, err := os.Stat(filepath.Join(r.Work, "dir")); err == nil {
		t.Error("directory emptied by the removal still exists")
	}
	for _, p := range []string{"other/.env", "untracked.txt", "ignored.log", "a.txt", "b.txt"} {
		if _, err := os.Lstat(filepath.Join(r.Work, p)); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
	if out := r.Git("status", "--porcelain=v1"); strings.Contains(out, "a.txt") || strings.Contains(out, "b.txt") {
		t.Errorf("tracked files show as changed:\n%s", out)
	}
}

func TestRunNothingSelectedChangesNothing(t *testing.T) {
	r := purgeFixture(t)
	snap := r.Snapshot()

	res := r.Run("run", "--yes", "--include", "**/no-such-file")

	if res.Err != nil {
		t.Fatalf("run: %v", res.Err)
	}
	after := r.Snapshot()
	for name, oid := range snap.Refs {
		if after.Refs[name] != oid {
			t.Errorf("ref %s moved", name)
		}
	}
	if _, err := os.Stat(filepath.Join(r.State, "git-filterx")); err == nil {
		t.Error("a backup was created")
	}
	if _, err := os.Stat(filepath.Join(r.Work, ".git", "git-filterx-commit-map")); err == nil {
		t.Error("a commit map was written")
	}
}

func TestRunConfirmationTypedNameRewrites(t *testing.T) {
	r := purgeFixture(t)

	res := r.RunInteractive(filepath.Base(r.Work)+"\n", "run", "--include", "**/.env", "--include", "**/*.pem")

	if res.Err != nil {
		t.Fatalf("run: %v", res.Err)
	}
	if _, err := r.TryGit("cat-file", "-e", "main~4:.env"); err == nil {
		t.Error("history was not rewritten after confirmation")
	}
}

func TestRunConfirmationWrongNameChangesNothing(t *testing.T) {
	r := purgeFixture(t)
	head := strings.TrimSpace(r.Git("rev-parse", "main"))

	res := r.RunInteractive("wrong\n", "run", "--include", "**/.env")

	if res.Err == nil {
		t.Fatal("run proceeded without the right name")
	}
	if got := strings.TrimSpace(r.Git("rev-parse", "main")); got != head {
		t.Error("main moved without confirmation")
	}
	if _, err := os.Stat(filepath.Join(r.State, "git-filterx")); err == nil {
		t.Error("a backup was created without confirmation")
	}
}

func TestRunConfirmationNonTerminalWithoutYesIsUsageError(t *testing.T) {
	r := purgeFixture(t)

	res := r.Run("run", "--include", "**/.env")

	if exit.CodeOf(res.Err) != exit.Misuse {
		t.Errorf("want a usage error, got %v", res.Err)
	}
}
