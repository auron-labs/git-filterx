package rewrite

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/git"
)

func openKeepRepo(t *testing.T) (*git.Git, string) {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.CommandContext(context.Background(), "git", "-C", dir, "init", "-q").CombinedOutput(); err != nil { //nolint:gosec // test-owned temp dir
		t.Fatalf("git init: %v: %s", err, out)
	}
	g, err := git.Open(context.Background(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	return g, filepath.Join(g.Dir, ".git", "info", "exclude")
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p) //nolint:gosec // test-owned temp path
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestKeepWriteExcludeMergesIntoExistingBlock(t *testing.T) {
	g, path := openKeepRepo(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	existing := "# user line\n*.log\n" + excludeBegin + "\n/old.env\n/b.pem\n" + excludeEnd + "\ntrailing-user\n"
	if err := os.WriteFile(path, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := WriteExclude(context.Background(), g, []string{"/b.pem", "/new.env"}); err != nil {
		t.Fatal(err)
	}
	want := "# user line\n*.log\n" + excludeBegin + "\n/b.pem\n/new.env\n/old.env\n" + excludeEnd + "\ntrailing-user\n"
	if got := readFile(t, path); got != want {
		t.Fatalf("exclude file:\n%s\nwant:\n%s", got, want)
	}
}

func TestKeepWriteExcludeTwiceAddsNoDuplicates(t *testing.T) {
	g, path := openKeepRepo(t)
	entries := []string{"/a.env", "/b.env"}
	if err := WriteExclude(context.Background(), g, entries); err != nil {
		t.Fatal(err)
	}
	first := readFile(t, path)
	if err := WriteExclude(context.Background(), g, entries); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != first {
		t.Fatalf("second write changed file:\n%s\nwas:\n%s", got, first)
	}
	if n := strings.Count(first, "/a.env"); n != 1 {
		t.Fatalf("/a.env appears %d times", n)
	}
}

func TestKeepWriteExcludeRejectsUnterminatedBlock(t *testing.T) {
	g, path := openKeepRepo(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(excludeBegin+"\n/a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteExclude(context.Background(), g, []string{"/b"}); err == nil {
		t.Fatal("expected error for block with no end marker")
	}
}
