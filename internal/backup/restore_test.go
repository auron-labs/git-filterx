package backup_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/exit"
	"github.com/aaronflorey/git-filterx/internal/testkit"
)

// rewriteAway simulates a finished run: the secret file disappears from all
// history, reflogs and unreachable objects, and from the working tree.
func rewriteAway(r *testkit.Repo) {
	r.Git("filter-branch", "-f", "--index-filter", "git rm --cached --ignore-unmatch -q .env", "--", "--all")
	r.Git("update-ref", "-d", "refs/original/refs/heads/main")
	r.Git("reflog", "expire", "--expire=now", "--all")
	r.Git("gc", "-q", "--prune=now")
	r.Remove(".env")
}

func restoreOutputOK(t *testing.T, res testkit.Result) {
	t.Helper()
	if res.Err != nil {
		t.Fatalf("restore: %v\n%s", res.Err, res.Stderr)
	}
}

func TestRestoreReturnsRepositoryToSnapshot(t *testing.T) {
	r := fixture(t)
	snap := r.Snapshot()
	if _, err := create(t, r, backupDir(r), nil); err != nil {
		t.Fatal(err)
	}
	rewriteAway(r)
	if p := snap.VerifyRestored(r); len(p) == 0 {
		t.Fatal("fixture rewrite changed nothing")
	}

	res := r.Run("restore", "--yes", "--backup-dir", backupDir(r))

	restoreOutputOK(t, res)
	if p := snap.VerifyRestored(r); len(p) > 0 {
		t.Errorf("not restored: %v", p)
	}
	if !strings.Contains(res.Stdout, "still contains the removed files") {
		t.Errorf("missing reminder:\n%s", res.Stdout)
	}
}

func TestRestoreWorksWithDeletedGitDirectory(t *testing.T) {
	r := fixture(t)
	snap := r.Snapshot()
	if _, err := create(t, r, backupDir(r), nil); err != nil {
		t.Fatal(err)
	}
	r.Remove(".git")

	restoreOutputOK(t, r.Run("restore", "--yes", "--backup-dir", backupDir(r)))

	if p := snap.VerifyRestored(r); len(p) > 0 {
		t.Errorf("not restored: %v", p)
	}
}

func TestRestoreWorksWithCorruptedGitDirectory(t *testing.T) {
	r := fixture(t)
	snap := r.Snapshot()
	if _, err := create(t, r, backupDir(r), nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Work, ".git", "HEAD"), []byte("garbage\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Remove(".git/objects")

	restoreOutputOK(t, r.Run("restore", "--yes", "--backup-dir", backupDir(r)))

	if p := snap.VerifyRestored(r); len(p) > 0 {
		t.Errorf("not restored: %v", p)
	}
}

func TestRestoreLeavesFilesNotInBackupAlone(t *testing.T) {
	r := fixture(t)
	r.Write("node_modules/dep/index.js", "skipped dir\n")
	if _, err := create(t, r, backupDir(r), nil); err != nil {
		t.Fatal(err)
	}
	r.Write("later.txt", "written after the backup\n")

	restoreOutputOK(t, r.Run("restore", "--yes", "--backup-dir", backupDir(r)))

	for _, p := range []string{"later.txt", "node_modules/dep/index.js"} {
		if _, err := os.Stat(filepath.Join(r.Work, p)); err != nil {
			t.Errorf("%s removed by restore: %v", p, err)
		}
	}
}

func TestRestoreNamedBackup(t *testing.T) {
	r := fixture(t)
	first, err := create(t, r, backupDir(r), nil)
	if err != nil {
		t.Fatal(err)
	}
	snap := r.Snapshot()
	r.Write("third.txt", "three\n")
	r.Commit("three")
	if _, err := create(t, r, backupDir(r), nil); err != nil {
		t.Fatal(err)
	}

	restoreOutputOK(t, r.Run("restore", first.ID, "--yes", "--backup-dir", backupDir(r)))

	if got := strings.TrimSpace(r.Git("rev-parse", "HEAD")); got != snap.Head {
		t.Errorf("HEAD %s, want the first backup's %s", got, snap.Head)
	}
}

func TestRestoreListShowsCompleteBackups(t *testing.T) {
	r := fixture(t)
	first, _ := create(t, r, backupDir(r), nil)
	second, _ := create(t, r, backupDir(r), nil)
	incomplete, _ := create(t, r, backupDir(r), nil)
	if err := os.Remove(filepath.Join(incomplete.Path, "manifest.json")); err != nil {
		t.Fatal(err)
	}

	res := r.Run("restore", "--list", "--backup-dir", backupDir(r))

	restoreOutputOK(t, res)
	i1, i2 := strings.Index(res.Stdout, first.ID), strings.Index(res.Stdout, second.ID)
	if i1 < 0 || i2 < 0 || i2 > i1 {
		t.Errorf("want both backups, newest first:\n%s", res.Stdout)
	}
	if strings.Contains(res.Stdout, incomplete.ID) {
		t.Errorf("incomplete backup listed:\n%s", res.Stdout)
	}
}

func TestRestoreIgnoresBackupWithoutManifest(t *testing.T) {
	r := fixture(t)
	b, err := create(t, r, backupDir(r), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(b.Path, "manifest.json")); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{{"restore", "--yes"}, {"restore", b.ID, "--yes"}} {
		res := r.Run(append(args, "--backup-dir", backupDir(r))...)
		if res.Err == nil {
			t.Errorf("%v restored an incomplete backup", args)
		}
	}
}

func TestRestoreRefusesBackupFromAnotherRepository(t *testing.T) {
	other := fixture(t)
	b, err := create(t, other, backupDir(other), nil)
	if err != nil {
		t.Fatal(err)
	}
	r := fixture(t)
	snap := r.Snapshot()

	res := r.Run("restore", b.Path, "--yes")

	if exit.CodeOf(res.Err) != exit.Preflight || !strings.Contains(res.Err.Error(), "not from this repository") {
		t.Errorf("want refusal, got %v", res.Err)
	}
	if p := snap.VerifyRestored(r); len(p) > 0 {
		t.Errorf("repository changed: %v", p)
	}
}

func TestRestoreFailedCopyKeepsPreviousGitDirectory(t *testing.T) {
	r := fixture(t)
	if _, err := create(t, r, backupDir(r), nil); err != nil {
		t.Fatal(err)
	}
	r.Write("later.txt", "x\n")
	r.Commit("later")
	head := strings.TrimSpace(r.Git("rev-parse", "HEAD"))
	// A directory where a backed-up file belongs makes the copy fail.
	r.Remove("second.txt")
	if err := os.Mkdir(filepath.Join(r.Work, "second.txt"), 0o750); err != nil {
		t.Fatal(err)
	}

	res := r.Run("restore", "--yes", "--backup-dir", backupDir(r))

	if res.Err == nil {
		t.Fatal("restore succeeded despite the failing copy")
	}
	if got := strings.TrimSpace(r.Git("rev-parse", "HEAD")); got != head {
		t.Errorf("git directory was replaced: HEAD %s, want %s", got, head)
	}
	if _, err := os.Lstat(filepath.Join(r.Work, ".git.git-filterx-new")); err == nil {
		t.Error("staged git directory left behind")
	}
}
