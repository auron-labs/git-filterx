package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/testkit"
)

func keepRepo(t *testing.T) *testkit.Repo {
	t.Helper()
	r := testkit.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("init")
	r.WriteMode(".env", "SECRET=1\n", 0o600)
	r.WriteMode("dir/odd [x]*.pem", "KEY\n", 0o755)
	r.Commit("add secrets")
	r.Write("b.txt", "b\n")
	r.Commit("add b")
	return r
}

func excludeFile(r *testkit.Repo) string {
	b, err := os.ReadFile(filepath.Join(r.Work, ".git", "info", "exclude"))
	if err != nil {
		return ""
	}
	return string(b)
}

func TestKeepLeavesFilesIdenticalAndIgnored(t *testing.T) {
	r := keepRepo(t)
	r.Write(".git/info/exclude", "# mine\n*.swp\n")

	res := r.Run("run", "--yes", "--keep", "--include", "**/.env", "--include", "**/*.pem")
	if res.Err != nil {
		t.Fatalf("run: %v\n%s", res.Err, res.Stderr)
	}

	for p, want := range map[string]struct {
		content string
		mode    os.FileMode
	}{".env": {"SECRET=1\n", 0o600}, "dir/odd [x]*.pem": {"KEY\n", 0o755}} {
		b, err := os.ReadFile(filepath.Join(r.Work, p)) //nolint:gosec // fixture path
		if err != nil || string(b) != want.content {
			t.Errorf("%s content = %q, %v", p, b, err)
		}
		if fi, _ := os.Stat(filepath.Join(r.Work, p)); fi.Mode().Perm() != want.mode {
			t.Errorf("%s mode = %v, want %v", p, fi.Mode().Perm(), want.mode)
		}
		out := r.Git("check-ignore", "-v", "--", p)
		if !strings.Contains(out, ".git/info/exclude") {
			t.Errorf("%s not ignored via the exclude file: %q", p, out)
		}
	}
	if out := r.Git("status", "--porcelain=v1"); out != "" {
		t.Errorf("status not clean:\n%s", out)
	}
	ex := excludeFile(r)
	if !strings.HasPrefix(ex, "# mine\n*.swp\n") || !strings.Contains(ex, "# BEGIN git-filterx") {
		t.Errorf("exclude file lost user lines or lacks the block:\n%s", ex)
	}
	if _, err := r.TryGit("cat-file", "-e", "main~1:.env"); err == nil {
		t.Error("history still contains the kept file")
	}
}

func TestKeepSecondRunAddsNoDuplicates(t *testing.T) {
	r := keepRepo(t)
	args := []string{"run", "--yes", "--keep", "--include", "**/.env", "--include", "**/*.pem"}
	if res := r.Run(args...); res.Err != nil {
		t.Fatal(res.Err)
	}
	first := excludeFile(r)

	r.Write("later.env.txt", "x\n")
	r.Commit("later")
	if res := r.Run(args...); res.Err != nil {
		t.Fatal(res.Err)
	}

	if got := excludeFile(r); got != first {
		t.Errorf("exclude file changed on second run:\n%s\nwas\n%s", got, first)
	}
	if n := strings.Count(excludeFile(r), "/.env"); n != 1 {
		t.Errorf("/.env appears %d times", n)
	}
}
