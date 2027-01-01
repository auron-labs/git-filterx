package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aaronflorey/git-filterx/internal/exit"
	"github.com/aaronflorey/git-filterx/internal/testkit"
)

// buildBinary compiles the tool. It must run before the fixture isolates HOME,
// or the build would populate caches inside the temp tree.
func buildBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "git-filterx")
	if out, err := exec.CommandContext(context.Background(), "go", "build", "-o", bin, ".").CombinedOutput(); err != nil { //nolint:gosec // test builds the binary under test
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

func interruptFixture(t *testing.T) *testkit.Repo {
	t.Helper()
	r := testkit.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("init")
	r.Write(".env", "SECRET=1\n")
	r.Commit("add secret")
	r.Write("a.txt", "a2\n")
	r.Commit("edit")
	r.Write("untracked.txt", "u\n")
	return r
}

// interrupted runs the real binary with the stand-in's blocking subcommand,
// sends SIGINT once the stand-in reports it was reached, and returns the exit
// code and stderr.
func interrupted(t *testing.T, bin string, r *testkit.Repo, s *testkit.StandIn) (int, string) {
	t.Helper()
	if err := s.Arm(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Disarm() }()

	cmd := exec.CommandContext(context.Background(), bin, "-C", r.Work, "run", "--yes", "--include", "**/.env") //nolint:gosec // binary built by this test
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	reached := filepath.Join(s.Dir, "reached")
	deadline := time.After(60 * time.Second)
	for {
		if _, err := os.Stat(reached); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("exited before reaching the injected step: %v\n%s", err, stderr.String())
		case <-deadline:
			_ = cmd.Process.Kill()
			t.Fatal("timed out waiting for the injected step")
		case <-time.After(20 * time.Millisecond):
		}
	}
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		code := 0
		if ee, ok := err.(*exec.ExitError); ok { //nolint:errorlint // direct result of Wait
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return code, stderr.String()
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("binary did not exit after SIGINT")
	}
	return 0, ""
}

func TestInterruptDuringExportLeavesRepositoryUnchanged(t *testing.T) {
	bin := buildBinary(t)
	r := interruptFixture(t)
	// The first export is the analysis; block the rewrite's.
	s := r.StandInGit(map[string]string{
		"fast-export": `n=$(cat "$dir/n" 2>/dev/null || echo 0); n=$((n+1)); echo $n >"$dir/n"
if [ "$n" -ge 2 ]; then touch "$dir/reached"; exec sleep 60; fi`,
	})
	snap := r.Snapshot()

	code, stderr := interrupted(t, bin, r, s)
	if code != exit.Interrupted {
		t.Fatalf("exit %d, want %d\n%s", code, exit.Interrupted, stderr)
	}
	for _, p := range snap.VerifyRestored(r) {
		t.Error(p)
	}
	if _, err := os.Stat(filepath.Join(r.Work, ".git", "git-filterx-unfinished")); err == nil {
		t.Error("marker left behind although nothing changed")
	}
	if out := r.Git("for-each-ref", "refs/git-filterx-staging"); strings.TrimSpace(out) != "" {
		t.Errorf("staging refs left behind:\n%s", out)
	}
}

func TestInterruptDuringFinalisationIsRestorable(t *testing.T) {
	bin := buildBinary(t)
	r := interruptFixture(t)
	s := r.StandInGit(map[string]string{"gc": `touch "$dir/reached"; exec sleep 60`})
	snap := r.Snapshot()

	code, stderr := interrupted(t, bin, r, s)
	if code != exit.Interrupted {
		t.Fatalf("exit %d, want %d\n%s", code, exit.Interrupted, stderr)
	}
	if !strings.Contains(stderr, "git filterx restore") {
		t.Errorf("restore command not reported:\n%s", stderr)
	}
	if _, err := os.Stat(filepath.Join(r.Work, ".git", "git-filterx-unfinished")); err != nil {
		t.Error("marker missing after an interrupted finalisation")
	}

	res := r.Run("restore", "--yes")
	if res.Err != nil {
		t.Fatalf("restore: %v", res.Err)
	}
	for _, p := range snap.VerifyRestored(r) {
		t.Error(p)
	}
}
