package cli_test

import (
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/testkit"
)

// rangeRepo has .env committed before boundary, changed in the commit after
// it, and then changed again by a commit touching nothing else.
func rangeRepo(t *testing.T) (r *testkit.Repo, boundary string) {
	t.Helper()
	r = testkit.New(t)
	r.Write("a.txt", "a\n")
	r.Write(".env", "OLD=1\n")
	r.Commit("init")
	r.Write("b.txt", "b\n")
	boundary = r.Commit("add b")
	r.Write("c.txt", "c\n")
	r.Write(".env", "NEW=1\n")
	r.Commit("add c")
	r.Write(".env", "NEWER=1\n")
	r.Commit("only env")
	r.Write("d.txt", "d\n")
	r.Commit("add d")
	return r, boundary
}

func TestRunSinceLeavesOlderHistoryAlone(t *testing.T) {
	r, boundary := rangeRepo(t)

	if res := r.Run("run", "--yes", "--include", ".env", "--since", boundary); res.Err != nil {
		t.Fatalf("run: %v\n%s\n%s", res.Err, res.Stdout, res.Stderr)
	}

	if got := strings.TrimSpace(r.Git("rev-parse", "main~2")); got != boundary {
		t.Errorf("boundary commit rewritten: main~2 is %s, want %s", got, boundary)
	}
	if got := r.Git("log", "--format=%s", boundary+"..main"); got != "add d\nadd c\n" {
		t.Errorf("commits after boundary:\n%s", got)
	}
	// The only change to .env left after the boundary is its removal.
	if got := r.Git("log", "--format=%s", boundary+"..main", "--", ".env"); got != "add c\n" {
		t.Errorf("commits changing .env after the boundary:\n%s", got)
	}
	if out := r.Git("ls-tree", "-r", "--name-only", "main"); strings.Contains(out, ".env") {
		t.Errorf(".env still in main:\n%s", out)
	}
	if out := r.Git("show", boundary+":.env"); out != "OLD=1\n" {
		t.Errorf(".env before the boundary changed: %q", out)
	}
	if again := r.Run("scan", "--include", ".env", "--since", boundary); again.Err != nil || !strings.Contains(again.Stdout, "Nothing matched") {
		t.Errorf("rescan should find nothing: %v\n%s", again.Err, again.Stdout)
	}
}

func TestRunLocalLeavesPushedHistoryAlone(t *testing.T) {
	r, boundary := rangeRepo(t)
	remote := r.NewBare("origin.git")
	r.Git("remote", "add", "upstream", remote)
	r.Git("push", "-q", "upstream", boundary+":refs/heads/main")
	r.Git("fetch", "-q", "upstream")

	scan := r.Run("scan", "--include", ".env", "--local")
	if scan.Err != nil || !strings.Contains(scan.Stdout, ".env  2 commits") {
		t.Fatalf("scan: %v\n%s", scan.Err, scan.Stdout)
	}
	if res := r.Run("run", "--yes", "--include", ".env", "--local"); res.Err != nil {
		t.Fatalf("run: %v\n%s\n%s", res.Err, res.Stdout, res.Stderr)
	}

	if got := strings.TrimSpace(r.Git("merge-base", "main", "upstream/main")); got != boundary {
		t.Errorf("main no longer builds on the pushed history: merge-base %s, want %s", got, boundary)
	}
	if out := r.Git("ls-tree", "-r", "--name-only", "main"); strings.Contains(out, ".env") {
		t.Errorf(".env still in main:\n%s", out)
	}
}

func TestRunLocalWithHeadPushedKeepsTrackedFiles(t *testing.T) {
	r, _ := rangeRepo(t)
	remote := r.NewBare("origin.git")
	r.Git("remote", "add", "upstream", remote)
	r.Git("push", "-q", "upstream", "main")
	r.Git("fetch", "-q", "upstream")
	head := strings.TrimSpace(r.Git("rev-parse", "HEAD"))
	r.Git("checkout", "-q", "-b", "feature")
	r.Write(".env", "LOCAL=1\n")
	r.Commit("local env")
	r.Git("checkout", "-q", "main")

	if res := r.Run("run", "--yes", "--include", ".env", "--local"); res.Err != nil {
		t.Fatalf("run: %v\n%s\n%s", res.Err, res.Stdout, res.Stderr)
	}
	if got := strings.TrimSpace(r.Git("rev-parse", "HEAD")); got != head {
		t.Errorf("pushed HEAD rewritten: %s, want %s", got, head)
	}
	if st := r.Git("status", "--porcelain"); st != "" {
		t.Errorf("working tree changed:\n%s", st)
	}
	if out := r.Git("ls-tree", "-r", "--name-only", "feature"); strings.Contains(out, ".env") {
		t.Errorf(".env still in feature:\n%s", out)
	}
}
