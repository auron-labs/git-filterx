package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/testkit"
)

// conventionalFixture: one already-conventional root commit, then messages
// the heuristics rewrite, and an annotated tag on the tip.
func conventionalFixture(t *testing.T) (r *testkit.Repo, initial string) {
	t.Helper()
	r = testkit.New(t)
	r.Write("a.txt", "a\n")
	initial = r.Commit("feat: initial commit")
	r.Write("b.txt", "b\n")
	r.Commit("Docker: add x y z")
	r.Write("c.txt", "c\n")
	r.Commit("fix the bug\n\nwith a body\n")
	r.Write("d.txt", "d\n")
	r.Commit("update the github actions workflow")
	r.Git("tag", "-a", "-m", "release one", "v1")
	return r, initial
}

func TestConventionalDryRunChangesNothing(t *testing.T) {
	r, _ := conventionalFixture(t)
	snap := r.Snapshot()

	res := r.Run("conventional", "--dry-run")
	if res.Err != nil {
		t.Fatalf("dry run: %v\n%s", res.Err, res.Stderr)
	}
	for _, want := range []string{
		"feat(docker): add x y z",
		"fix: fix the bug",
		"ci: update the github actions workflow",
		"Dry run: nothing was changed",
	} {
		if !strings.Contains(res.Stdout, want) {
			t.Errorf("dry-run output missing %q:\n%s", want, res.Stdout)
		}
	}
	if strings.Contains(res.Stdout, "feat: initial commit\n      ->") {
		t.Errorf("already-conventional commit listed for rewrite:\n%s", res.Stdout)
	}
	after := r.Snapshot()
	for name, oid := range snap.Refs {
		if after.Refs[name] != oid {
			t.Errorf("dry run moved ref %s", name)
		}
	}
	if _, err := os.Stat(filepath.Join(r.State, "git-filterx")); err == nil {
		t.Error("dry run created a backup")
	}
}

func TestConventionalRewrite(t *testing.T) {
	r, initial := conventionalFixture(t)
	tipBefore := strings.TrimSpace(r.Git("rev-parse", "main"))

	res := r.Run("conventional", "--yes")
	if res.Err != nil {
		t.Fatalf("conventional: %v\n%s\n%s", res.Err, res.Stderr, res.Stdout)
	}
	wantSubjects := "ci: update the github actions workflow\nfix: fix the bug\nfeat(docker): add x y z\nfeat: initial commit\n"
	if got := r.Git("log", "--format=%s", "main"); got != wantSubjects {
		t.Errorf("subjects:\n%s\nwant:\n%s", got, wantSubjects)
	}
	if got := strings.TrimSpace(r.Git("rev-parse", "main~3")); got != initial {
		t.Error("already-conventional root commit was recreated")
	}
	if got := strings.TrimSpace(r.Git("rev-parse", "main")); got == tipBefore {
		t.Error("tip was not rewritten")
	}
	if body := r.Git("log", "-1", "--format=%b", "main~1"); !strings.Contains(body, "with a body") {
		t.Errorf("body lost: %q", body)
	}
	if got, want := strings.TrimSpace(r.Git("rev-parse", "v1^{commit}")), strings.TrimSpace(r.Git("rev-parse", "main")); got != want {
		t.Errorf("annotated tag peels to %s, want rewritten tip %s", got, want)
	}
	if st := r.Git("status", "--porcelain=v1"); st != "" {
		t.Errorf("working tree changed:\n%s", st)
	}
	if content := r.Git("show", "main:d.txt"); content != "d\n" {
		t.Errorf("tree changed: %q", content)
	}

	again := r.Run("conventional", "--dry-run")
	if again.Err != nil || !strings.Contains(again.Stdout, "Nothing to rewrite") {
		t.Errorf("second run should find nothing: %v\n%s", again.Err, again.Stdout)
	}
}

func TestConventionalSinceLeavesOlderMessagesAlone(t *testing.T) {
	r := testkit.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("bad subject one")
	r.Write("b.txt", "b\n")
	boundary := r.Commit("feat: boundary")
	r.Write("c.txt", "c\n")
	r.Commit("Docker: add thing")

	res := r.Run("conventional", "--yes", "--since", boundary)
	if res.Err != nil {
		t.Fatalf("conventional: %v\n%s\n%s", res.Err, res.Stderr, res.Stdout)
	}
	if got := strings.TrimSpace(r.Git("rev-parse", "main~1")); got != boundary {
		t.Errorf("boundary commit rewritten: main~1 is %s, want %s", got, boundary)
	}
	wantSubjects := "feat(docker): add thing\nfeat: boundary\nbad subject one\n"
	if got := r.Git("log", "--format=%s", "main"); got != wantSubjects {
		t.Errorf("subjects:\n%s\nwant:\n%s", got, wantSubjects)
	}
}

func TestConventionalKeepsMergeMessages(t *testing.T) {
	r := testkit.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("Docker: add a")
	r.Git("checkout", "-q", "-b", "feature")
	r.Write("feature.txt", "f\n")
	r.Commit("add the feature file")
	r.Git("checkout", "-q", "main")
	r.Write("b.txt", "b\n")
	r.Commit("fix main thing")
	mergeMsg := "Merge branch 'feature' brought in manually"
	r.Merge(mergeMsg, "feature")

	res := r.Run("conventional", "--yes")
	if res.Err != nil {
		t.Fatalf("conventional: %v\n%s\n%s", res.Err, res.Stderr, res.Stdout)
	}
	wantSubjects := mergeMsg + "\nfix: fix main thing\nfeat: add the feature file\nfeat(docker): add a\n"
	if got := r.Git("log", "--format=%s", "main"); got != wantSubjects {
		t.Errorf("subjects:\n%s\nwant:\n%s", got, wantSubjects)
	}
	parents := strings.Fields(r.Git("rev-list", "--parents", "-1", "main"))
	if len(parents) != 3 {
		t.Errorf("merge parents = %v, want two parents kept", parents[1:])
	}
}
