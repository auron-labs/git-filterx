package cli_test

import (
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/testkit"
)

// originRepo has a local main, a local branch "shared" that differs from the
// origin branch of the same name, origin-only branches, and a second remote.
func originRepo(t *testing.T) (*testkit.Repo, string) {
	t.Helper()
	r := testkit.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("init")
	r.Write(".env", "S=1\n")
	r.Commit("add env")
	r.Write("b.txt", "b\n")
	r.Commit("add b")
	remote := r.NewBare("origin.git")
	other := r.NewBare("other.git")
	r.Git("remote", "add", "origin", remote)
	r.Git("remote", "add", "upstream", other)
	r.Git("branch", "shared", "main~1")
	r.Git("branch", "only-origin", "main~2")
	r.Git("push", "-q", "origin", "main", "shared", "only-origin")
	r.Git("push", "-q", "upstream", "main")
	r.Git("fetch", "-q", "origin")
	r.Git("fetch", "-q", "upstream")
	r.Git("branch", "-q", "-D", "only-origin")
	r.Git("update-ref", "refs/heads/shared", "main")
	return r, remote
}

func TestOriginMigratedToLocalBranches(t *testing.T) {
	r, _ := originRepo(t)
	sharedBefore := strings.TrimSpace(r.Git("log", "-1", "--format=%s", "shared"))

	if res := r.Run("run", "--yes", "--include", "**/.env"); res.Err != nil {
		t.Fatalf("run: %v\n%s", res.Err, res.Stderr)
	}

	if out := r.Git("remote"); strings.Contains(out, "origin") || !strings.Contains(out, "upstream") {
		t.Errorf("remotes after run: %q", out)
	}
	if out := r.Git("for-each-ref", "refs/remotes/origin"); out != "" {
		t.Errorf("origin tracking refs remain:\n%s", out)
	}
	if got := strings.TrimSpace(r.Git("log", "-1", "--format=%s", "only-origin")); got != "init" {
		t.Errorf("only-origin at %q, want init", got)
	}
	if got := strings.TrimSpace(r.Git("log", "-1", "--format=%s", "shared")); got != sharedBefore {
		t.Errorf("shared (a pre-existing local branch) at %q, want %q", got, sharedBefore)
	}
	if got := strings.TrimSpace(r.Git("rev-parse", "refs/remotes/upstream/main")); got != strings.TrimSpace(r.Git("rev-parse", "main")) {
		t.Errorf("upstream tracking ref not rewritten in place: %s", got)
	}
}

func TestOriginRestoredWithOriginalURLsWithoutFetch(t *testing.T) {
	r, remote := originRepo(t)
	r.Git("config", "remote.origin.pushurl", "ssh://example.invalid/push.git")

	if res := r.Run("run", "--yes", "--restore-origin", "--include", "**/.env"); res.Err != nil {
		t.Fatalf("run: %v\n%s", res.Err, res.Stderr)
	}

	if got := strings.TrimSpace(r.Git("remote", "get-url", "origin")); got != remote {
		t.Errorf("fetch URL = %q, want %q", got, remote)
	}
	if got := strings.TrimSpace(r.Git("remote", "get-url", "--push", "origin")); got != "ssh://example.invalid/push.git" {
		t.Errorf("push URL = %q", got)
	}
	if out := r.Git("for-each-ref", "refs/remotes/origin"); out != "" {
		t.Errorf("origin was fetched:\n%s", out)
	}
	if out, _ := r.TryGit("config", "--get-regexp", `^branch\..*\.remote$`); strings.Contains(out, "origin") {
		t.Errorf("branch upstream config restored:\n%s", out)
	}
}
