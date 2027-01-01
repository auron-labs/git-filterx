package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/backup"
	"github.com/aaronflorey/git-filterx/internal/exit"
	"github.com/aaronflorey/git-filterx/internal/git"
	"github.com/aaronflorey/git-filterx/internal/testkit"
)

// confirmFixture has a clean repository and one backup, so both run and
// restore reach their confirmation.
func confirmFixture(t *testing.T) *testkit.Repo {
	t.Helper()
	r := testkit.New(t)
	r.Write("a.txt", "a\n")
	r.Write(".env", "SECRET=1\n")
	r.Commit("one")
	g, err := git.Open(context.Background(), r.Work, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backup.Create(context.Background(), g, backup.Options{Dir: filepath.Join(r.State, "git-filterx", "backups")}); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestConfirmationNeedsTerminalWithoutYes(t *testing.T) {
	r := confirmFixture(t)

	for _, args := range [][]string{{"run", "--include", "**/.env"}, {"restore"}} {
		res := r.Run(args...)
		if exit.CodeOf(res.Err) != exit.Misuse || !strings.Contains(res.Err.Error(), "--yes") {
			t.Errorf("%v: want usage error mentioning --yes, got %v", args, res.Err)
		}
	}
}

func TestConfirmationWithYesSkipsPrompt(t *testing.T) {
	r := confirmFixture(t)

	if res := r.Run("restore", "--yes"); res.Err != nil {
		t.Errorf("restore --yes: %v", res.Err)
	}
}

func TestConfirmationProceedsOnTypedDirectoryName(t *testing.T) {
	r := confirmFixture(t)
	r.Write("later.txt", "x\n")

	res := r.RunInteractive(filepath.Base(r.Work)+"\n", "restore")

	if res.Err != nil {
		t.Fatalf("restore: %v", res.Err)
	}
	if !strings.Contains(res.Stderr, filepath.Base(r.Work)) {
		t.Errorf("prompt did not name the directory:\n%s", res.Stderr)
	}
}

func TestConfirmationRejectsWrongNameAndChangesNothing(t *testing.T) {
	r := confirmFixture(t)
	if err := os.WriteFile(filepath.Join(r.Work, "a.txt"), []byte("edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, in := range []string{"nope\n", ""} {
		res := r.RunInteractive(in, "restore")
		if res.Err == nil {
			t.Fatalf("input %q was accepted", in)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(r.Work, "a.txt")); string(b) != "edited\n" {
		t.Errorf("working file changed without confirmation: %q", b)
	}
}

func TestConfirmationRunProceedsPastPromptOnTypedName(t *testing.T) {
	r := confirmFixture(t)

	res := r.RunInteractive(filepath.Base(r.Work)+"\n", "run", "--include", "**/.env")

	if exit.CodeOf(res.Err) == exit.Misuse || (res.Err != nil && strings.Contains(res.Err.Error(), "confirmation")) {
		t.Errorf("confirmed run stopped at the prompt: %v", res.Err)
	}
}
