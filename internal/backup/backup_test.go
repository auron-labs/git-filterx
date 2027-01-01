package backup_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/backup"
	"github.com/aaronflorey/git-filterx/internal/git"
	"github.com/aaronflorey/git-filterx/internal/testkit"
)

var skipDirs = []string{"node_modules", "vendor", "build"}

// fixture is a repository with committed and untracked content.
func fixture(t *testing.T) *testkit.Repo {
	t.Helper()
	r := testkit.New(t)
	r.Write("main.go", "package main\n")
	r.Write(".env", "SECRET=1\n")
	r.WriteMode("bin/run.sh", "#!/bin/sh\n", 0o755)
	r.Symlink("link", "main.go")
	r.Commit("one")
	r.Write("second.txt", "two\n")
	r.Commit("two")
	return r
}

func create(t *testing.T, r *testkit.Repo, dir string, warn func(string)) (*backup.Backup, error) {
	t.Helper()
	g, err := git.Open(context.Background(), r.Work, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := backup.Create(context.Background(), g, backup.Options{
		Dir: dir, SkipDirs: skipDirs, ToolVersion: "test", Warn: warn,
	})
	if err != nil {
		return nil, fmt.Errorf("create: %w", err)
	}
	return b, nil
}

func backupDir(r *testkit.Repo) string { return filepath.Join(r.Root, "backups") }

func TestBackupIsOutsideRepositoryWithManifest(t *testing.T) {
	r := fixture(t)
	snap := r.Snapshot()

	b, err := create(t, r, backupDir(r), nil)
	if err != nil {
		t.Fatal(err)
	}

	if rel, err := filepath.Rel(r.Work, b.Path); err == nil && !strings.HasPrefix(rel, "..") {
		t.Errorf("backup %s is inside the repository", b.Path)
	}
	data, err := os.ReadFile(filepath.Join(b.Path, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m backup.Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if m.Source != r.Work || m.ToolVersion != "test" || m.Head != "refs/heads/main" {
		t.Errorf("manifest %+v", m)
	}
	if len(m.Refs) != len(snap.Refs) || m.Refs["refs/heads/main"] != snap.Refs["refs/heads/main"] {
		t.Errorf("manifest refs %v, want %v", m.Refs, snap.Refs)
	}
	for _, want := range []string{"git/HEAD", "git/objects", "work/main.go", "work/.env", "work/bin/run.sh"} {
		if _, err := os.Lstat(filepath.Join(b.Path, want)); err != nil {
			t.Errorf("backup lacks %s: %v", want, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(b.Path, "work", ".git")); err == nil {
		t.Error("the git directory must not be duplicated in the working-tree copy")
	}
}

func TestBackupDependencyDirectories(t *testing.T) {
	r := fixture(t)
	r.Write("vendor/lib/tracked.go", "package lib\n")
	r.Write("pkg/node_modules/dep/tracked.js", "x\n")
	r.Commit("tracked dependency dirs")
	r.Write("node_modules/left-pad/index.js", "untracked\n")
	r.Write("vendor/lib/untracked.go", "untracked\n")
	r.Write("pkg/build/out.o", "untracked\n")

	b, err := create(t, r, backupDir(r), nil)
	if err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{"vendor/lib/tracked.go", "vendor/lib/untracked.go", "pkg/node_modules/dep/tracked.js"} {
		if _, err := os.Lstat(filepath.Join(b.WorkPath(), p)); err != nil {
			t.Errorf("%s should be copied: %v", p, err)
		}
	}
	for _, p := range []string{"node_modules", "pkg/build"} {
		if _, err := os.Lstat(filepath.Join(b.WorkPath(), p)); err == nil {
			t.Errorf("%s has no tracked files and should be skipped", p)
		}
	}
	want := []string{"node_modules", "pkg/build"}
	slices.Sort(b.Manifest.SkippedDirs)
	if !slices.Equal(b.Manifest.SkippedDirs, want) {
		t.Errorf("skipped %v, want %v", b.Manifest.SkippedDirs, want)
	}
}

func TestBackupPreservesModesAndSymlinks(t *testing.T) {
	r := fixture(t)

	b, err := create(t, r, backupDir(r), nil)
	if err != nil {
		t.Fatal(err)
	}

	fi, err := os.Lstat(filepath.Join(b.WorkPath(), "bin", "run.sh"))
	if err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("run.sh: %v %v", fi, err)
	}
	if target, err := os.Readlink(filepath.Join(b.WorkPath(), "link")); err != nil || target != "main.go" {
		t.Errorf("link not copied as a link: %q %v", target, err)
	}
}

func TestBackupSkipsOtherFileTypesWithWarning(t *testing.T) {
	r := fixture(t)
	if err := syscall.Mkfifo(filepath.Join(r.Work, "pipe"), 0o600); err != nil {
		t.Skip("fifos unavailable:", err)
	}
	var warned []string

	b, err := create(t, r, backupDir(r), func(m string) { warned = append(warned, m) })
	if err != nil {
		t.Fatal(err)
	}

	if _, err := os.Lstat(filepath.Join(b.WorkPath(), "pipe")); err == nil {
		t.Error("fifo was copied")
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "pipe") {
		t.Errorf("warnings %v", warned)
	}
}

func TestBackupUnwritableDirectoryLeavesRepositoryUnchanged(t *testing.T) {
	r := fixture(t)
	snap := r.Snapshot()
	blocker := filepath.Join(r.Root, "blocker")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := create(t, r, filepath.Join(blocker, "backups"), nil)

	if err == nil {
		t.Fatal("backup into an unwritable location succeeded")
	}
	if p := snap.VerifyRestored(r); len(p) > 0 {
		t.Errorf("repository changed: %v", p)
	}
}

func TestBackupFailingVerificationAbortsAndLeavesNothing(t *testing.T) {
	r := fixture(t)
	if err := syscall.Mkfifo(filepath.Join(r.Work, "pipe"), 0o600); err != nil {
		t.Skip("fifos unavailable:", err)
	}
	// The warning fires while the working tree is copied, after the git
	// directory: moving a ref there makes the backup differ from the source.
	moved := func(string) { r.Git("branch", "moved-during-backup") }

	_, err := create(t, r, backupDir(r), moved)

	if err == nil || !strings.Contains(err.Error(), "verification") {
		t.Fatalf("want verification failure, got %v", err)
	}
	groups, _ := os.ReadDir(backupDir(r))
	for _, g := range groups {
		if entries, _ := os.ReadDir(filepath.Join(backupDir(r), g.Name())); len(entries) != 0 {
			t.Errorf("partial backup left behind: %v", entries)
		}
	}
}

func TestBackupWithoutManifestIsNotListed(t *testing.T) {
	r := fixture(t)
	b, err := create(t, r, backupDir(r), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(b.Path, "manifest.json")); err != nil {
		t.Fatal(err)
	}

	list, err := backup.List(filepath.Dir(b.Path))
	if err != nil || len(list) != 0 {
		t.Errorf("incomplete backup listed: %v %v", list, err)
	}
	if _, err := backup.Load(b.Path); err == nil {
		t.Error("incomplete backup loaded")
	}
}

func TestBackupListIsNewestFirst(t *testing.T) {
	r := fixture(t)
	first, err := create(t, r, backupDir(r), nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := create(t, r, backupDir(r), nil)
	if err != nil {
		t.Fatal(err)
	}

	list, err := backup.List(backup.RepoDir(backupDir(r), r.Work))
	if err != nil || len(list) != 2 || list[0].ID != second.ID || list[1].ID != first.ID {
		t.Errorf("list %v err %v", list, err)
	}
}
