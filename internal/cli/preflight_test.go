package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/exit"
	"github.com/aaronflorey/git-filterx/internal/preflight"
)

func TestPreflightConditions(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, dir string)
		want  []string
	}{
		{"modified tracked file", func(t *testing.T, dir string) { writeFile(t, dir, "keep.txt", "changed\n") }, []string{"staged or modified"}},
		{"staged file", func(t *testing.T, dir string) {
			writeFile(t, dir, "new.txt", "n\n")
			gitIn(t, dir, "add", "new.txt")
		}, []string{"staged or modified"}},
		{"detached HEAD", func(t *testing.T, dir string) { gitIn(t, dir, "checkout", "-q", "--detach") }, []string{"HEAD is detached"}},
		{"merge in progress", func(t *testing.T, dir string) { writeGitDirFile(t, dir, "MERGE_HEAD") }, []string{"merge is in progress"}},
		{"rebase in progress", func(t *testing.T, dir string) { writeGitDirFile(t, dir, "rebase-merge/head-name") }, []string{"rebase is in progress"}},
		{"cherry-pick in progress", func(t *testing.T, dir string) { writeGitDirFile(t, dir, "CHERRY_PICK_HEAD") }, []string{"cherry-pick is in progress"}},
		{"revert in progress", func(t *testing.T, dir string) { writeGitDirFile(t, dir, "REVERT_HEAD") }, []string{"revert is in progress"}},
		{"bisect in progress", func(t *testing.T, dir string) { writeGitDirFile(t, dir, "BISECT_LOG") }, []string{"bisect is in progress"}},
		{"patch application in progress", func(t *testing.T, dir string) { writeGitDirFile(t, dir, "rebase-apply/applying") }, []string{"patch application is in progress"}},
		{"unfinished run", func(t *testing.T, dir string) {
			if err := preflight.WriteMarker(filepath.Join(dir, ".git"), "backup at /x"); err != nil {
				t.Fatal(err)
			}
		}, []string{"git filterx restore"}},
		{"shallow", func(t *testing.T, dir string) {
			writeFile(t, dir, ".git/shallow", gitIn(t, dir, "rev-parse", "HEAD"))
		}, []string{"shallow"}},
		{"partial clone", func(t *testing.T, dir string) {
			gitIn(t, dir, "config", "extensions.partialclone", "origin")
		}, []string{"partial clone"}},
		{"sparse checkout", func(t *testing.T, dir string) { gitIn(t, dir, "config", "core.sparseCheckout", "true") }, []string{"sparse checkout"}},
		{"alternates", func(t *testing.T, dir string) { writeGitDirFile(t, dir, "objects/info/alternates") }, []string{"alternates"}},
		{"linked worktree", func(t *testing.T, dir string) {
			gitIn(t, dir, "worktree", "add", "-q", filepath.Join(t.TempDir(), "wt"), "side")
		}, []string{"linked worktrees"}},
		{"stash", func(t *testing.T, dir string) {
			writeFile(t, dir, "keep.txt", "stashed\n")
			gitIn(t, dir, "stash", "-q")
		}, []string{"stashed changes exist"}},
		{"notes ref", func(t *testing.T, dir string) { gitIn(t, dir, "notes", "add", "-m", "n") }, []string{"cannot be rewritten", "refs/notes/commits"}},
		{"missing object", func(t *testing.T, dir string) {
			blob := strings.TrimSpace(gitIn(t, dir, "rev-parse", "HEAD:keep.txt"))
			if err := os.Remove(filepath.Join(dir, ".git", "objects", blob[:2], blob[2:])); err != nil {
				t.Fatal(err)
			}
		}, []string{"integrity check", "missing blob", "git fsck --connectivity-only"}},
		{"ref to non-commit", func(t *testing.T, dir string) {
			tree := strings.TrimSpace(gitIn(t, dir, "rev-parse", "HEAD^{tree}"))
			gitIn(t, dir, "update-ref", "refs/tags/treetag", tree)
		}, []string{"do not resolve to a commit", "refs/tags/treetag"}},
	}
	env := map[string]string{"XDG_CONFIG_HOME": ""}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := scanRepo(t)
			env["XDG_CONFIG_HOME"] = t.TempDir()
			tc.setup(t, dir)
			refs, status := gitIn(t, dir, "for-each-ref"), gitIn(t, dir, "status", "--porcelain")

			out, err := execute(t, env, "run", "-C", dir, "--include", "**/*.env")
			if code := exit.CodeOf(err); code != exit.Preflight {
				t.Fatalf("run exit %d (%v), want %d", code, err, exit.Preflight)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("refusal missing %q: %v", w, err)
				}
			}
			_ = out

			out, err = execute(t, env, "scan", "-C", dir, "--include", "**/*.env")
			if err != nil {
				t.Fatalf("scan: %v\n%s", err, out)
			}
			if !strings.Contains(out, "`run` would refuse") {
				t.Errorf("scan did not warn:\n%s", out)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("scan missing %q:\n%s", w, out)
				}
			}
			if got := gitIn(t, dir, "for-each-ref"); got != refs {
				t.Errorf("refs changed")
			}
			if got := gitIn(t, dir, "status", "--porcelain"); got != status {
				t.Errorf("working tree changed")
			}
		})
	}
}

func TestPreflightBackupDirInsideRepository(t *testing.T) {
	dir := scanRepo(t)
	env := map[string]string{"XDG_CONFIG_HOME": t.TempDir()}
	for _, bd := range []string{filepath.Join(dir, "backups"), dir} {
		_, err := execute(t, env, "run", "-C", dir, "--include", "**/*.env", "--backup-dir", bd)
		if exit.CodeOf(err) != exit.Preflight || !strings.Contains(err.Error(), "backup directory "+bd+" is inside") {
			t.Errorf("backup dir %s: %v", bd, err)
		}
	}
	_, err := execute(t, env, "run", "-C", dir, "--include", "**/*.env", "--backup-dir", t.TempDir())
	if exit.CodeOf(err) == exit.Preflight {
		t.Errorf("backup dir outside the repository was refused: %v", err)
	}
}

func TestPreflightNotAWorktree(t *testing.T) {
	scanRepo(t)
	env := map[string]string{"XDG_CONFIG_HOME": t.TempDir()}

	_, err := execute(t, env, "run", "-C", t.TempDir(), "--include", "x")
	if exit.CodeOf(err) != exit.Preflight || !strings.Contains(err.Error(), "non-bare git working tree") {
		t.Errorf("outside a repository: %v", err)
	}

	bare := t.TempDir()
	gitIn(t, bare, "init", "-q", "--bare")
	_, err = execute(t, env, "run", "-C", bare, "--include", "x")
	if exit.CodeOf(err) != exit.Preflight {
		t.Errorf("bare repository: %v", err)
	}
}

func TestPreflightCleanRepositoryHasNoWarnings(t *testing.T) {
	dir := scanRepo(t)
	out, err := execute(t, map[string]string{"XDG_CONFIG_HOME": t.TempDir()}, "scan", "-C", dir, "--include", "**/*.env")
	if err != nil || strings.Contains(out, "would refuse") {
		t.Errorf("err %v, out:\n%s", err, out)
	}
}

func TestPreflightMarkerRoundTrip(t *testing.T) {
	gitDir := t.TempDir()
	if m, err := preflight.ReadMarker(gitDir); err != nil || m != "" {
		t.Fatalf("fresh: %q %v", m, err)
	}
	if err := preflight.WriteMarker(gitDir, "backup at /b"); err != nil {
		t.Fatal(err)
	}
	if m, err := preflight.ReadMarker(gitDir); err != nil || m != "backup at /b" {
		t.Fatalf("written: %q %v", m, err)
	}
	if err := preflight.ClearMarker(gitDir); err != nil {
		t.Fatal(err)
	}
	if m, _ := preflight.ReadMarker(gitDir); m != "" {
		t.Errorf("not cleared: %q", m)
	}
}

func writeGitDirFile(t *testing.T, repo, name string) {
	t.Helper()
	p := filepath.Join(repo, ".git", name)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}
