package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/testkit"
)

func TestRunStripsConfiguredCoauthors(t *testing.T) {
	r := testkit.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("init")
	r.Write("a.txt", "b\n")
	r.Commit("ai commit\n\nCo-authored-by: Claude <noreply@anthropic.com>\nCo-authored-by: Pat <pat@example.com>")
	r.Git("tag", "v1")
	r.Write("a.txt", "c\n")
	r.Commit("child")
	cfg := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfg, []byte("strip_coauthors = ['(?i)anthropic']\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	res := r.Run("--config", cfg, "run", "--yes")
	if res.Err != nil {
		t.Fatalf("run: %v\n%s", res.Err, res.Stderr)
	}

	log := r.Git("log", "--format=%B", "main")
	if strings.Contains(log, "anthropic") || !strings.Contains(log, "Co-authored-by: Pat <pat@example.com>") {
		t.Errorf("history after run:\n%s", log)
	}
	if tag := strings.TrimSpace(r.Git("log", "-1", "--format=%B", "v1")); strings.Contains(tag, "Claude") {
		t.Errorf("tagged commit still names the co-author:\n%s", tag)
	}
	if again := r.Run("--config", cfg, "scan"); again.Err != nil || !strings.Contains(again.Stdout, "Nothing matched") {
		t.Errorf("rescan should find nothing: %v\n%s", again.Err, again.Stdout)
	}
}

func TestRunReplacesConfiguredAuthors(t *testing.T) {
	r := testkit.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("init")
	r.Write("a.txt", "b\n")
	r.Commit("change")
	r.Git("tag", "-a", "-m", "release", "v1")
	stamps := strings.TrimSpace(r.Git("log", "-1", "--format=%at %ct", "main"))
	head := strings.TrimSpace(r.Git("rev-parse", "main"))

	cfg := filepath.Join(t.TempDir(), "config.toml")
	body := "[[replace_authors]]\n" +
		"find = '@example\\.com>'\n" +
		"replace = '@example.org>'\n" +
		"[[replace_authors]]\n" +
		"find = '^Test Committer'\n" +
		"replace = 'Boss'\n"
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	scan := r.Run("--config", cfg, "scan")
	if scan.Err != nil || !strings.Contains(scan.Stdout, "identities would be replaced in 2 commits") {
		t.Fatalf("scan: %v\n%s", scan.Err, scan.Stdout)
	}
	if got := strings.TrimSpace(r.Git("rev-parse", "main")); got != head {
		t.Error("scan changed history")
	}

	res := r.Run("--config", cfg, "run", "--yes")
	if res.Err != nil {
		t.Fatalf("run: %v\n%s", res.Err, res.Stderr)
	}
	want := "Test Author <author@example.org>|Boss <committer@example.org>\n"
	if got := r.Git("log", "--format=%an <%ae>|%cn <%ce>", "main"); got != want+want {
		t.Errorf("identities:\n%sgot want:\n%s%s", got, want, want)
	}
	if got := strings.TrimSpace(r.Git("log", "-1", "--format=%at %ct", "main")); got != stamps {
		t.Errorf("timestamps changed: %s, want %s", got, stamps)
	}
	if got := strings.TrimSpace(r.Git("rev-parse", "v1^{commit}")); got != strings.TrimSpace(r.Git("rev-parse", "main")) {
		t.Error("annotated tag did not follow the rewritten tip")
	}
	if st := r.Git("status", "--porcelain=v1"); st != "" {
		t.Errorf("working tree changed:\n%s", st)
	}
	if again := r.Run("--config", cfg, "scan"); again.Err != nil || !strings.Contains(again.Stdout, "Nothing matched") {
		t.Errorf("rescan should find nothing: %v\n%s", again.Err, again.Stdout)
	}
}

func TestRunRejectsNonIdempotentReplaceAuthors(t *testing.T) {
	r := testkit.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("init")
	head := strings.TrimSpace(r.Git("rev-parse", "main"))
	cfg := filepath.Join(t.TempDir(), "config.toml")
	// The replacement contains the find text, so a second application changes
	// the identity again; this must fail before anything is backed up or moved.
	body := "replace_authors = [{find = 'author@example\\.com', replace = 'new-author@example.com'}]\n"
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	res := r.Run("--config", cfg, "run", "--yes")
	if res.Err == nil || !strings.Contains(res.Err.Error()+res.Stderr, "not idempotent") {
		t.Fatalf("want a not-idempotent error, got %v\n%s", res.Err, res.Stderr)
	}
	if got := strings.TrimSpace(r.Git("rev-parse", "main")); got != head {
		t.Error("history changed despite the non-idempotent config")
	}
	if _, err := os.Stat(filepath.Join(r.State, "git-filterx")); err == nil {
		t.Error("a backup was created despite the non-idempotent config")
	}
}

func TestRunRejectsInvalidReplaceAuthors(t *testing.T) {
	r := testkit.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("init")
	head := strings.TrimSpace(r.Git("rev-parse", "main"))
	cfg := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfg, []byte("replace_authors = [{find = '(', replace = 'x'}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := r.Run("--config", cfg, "run", "--yes")
	if res.Err == nil || !strings.Contains(res.Err.Error()+res.Stderr, "replace_authors") {
		t.Fatalf("want a replace_authors error, got %v\n%s", res.Err, res.Stderr)
	}
	if got := strings.TrimSpace(r.Git("rev-parse", "main")); got != head {
		t.Error("history changed despite the invalid config")
	}
}
