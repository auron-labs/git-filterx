package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronflorey/git-filter/internal/testkit"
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
