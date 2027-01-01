package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/exit"
	"github.com/aaronflorey/git-filterx/internal/testkit"
)

// runInjected runs the purge with the stand-in armed and returns the result.
func runInjected(t *testing.T, r *testkit.Repo, s *testkit.StandIn) testkit.Result {
	t.Helper()
	if err := s.Arm(); err != nil {
		t.Fatal(err)
	}
	res := r.Run(purgeArgs...)
	if err := s.Disarm(); err != nil {
		t.Fatal(err)
	}
	return res
}

func marker(r *testkit.Repo) string { return filepath.Join(r.Work, ".git", "git-filterx-unfinished") }

func requireRestorable(t *testing.T, r *testkit.Repo, snap *testkit.Snapshot) {
	t.Helper()
	if res := r.Run(purgeArgs...); exit.CodeOf(res.Err) != exit.Preflight || !strings.Contains(res.Err.Error(), "git filterx restore") {
		t.Errorf("a later run: exit %d, error %v; want a refusal pointing at restore", exit.CodeOf(res.Err), res.Err)
	}
	if res := r.Run("restore", "--yes"); res.Err != nil {
		t.Fatalf("restore: %v", res.Err)
	}
	for _, p := range snap.VerifyRestored(r) {
		t.Error(p)
	}
}

func TestFailureInjectionImportFailsMidStream(t *testing.T) {
	r := purgeFixture(t)
	s := r.StandInGit(map[string]string{
		"fast-import": `head -c 100 >/dev/null; echo "fatal: injected import failure" >&2; exit 1`,
	})
	snap := r.Snapshot()

	res := runInjected(t, r, s)
	if code := exit.CodeOf(res.Err); code != exit.Failure {
		t.Fatalf("exit %d (%v), want %d", code, res.Err, exit.Failure)
	}
	if !strings.Contains(res.Err.Error(), "injected import failure") {
		t.Errorf("error does not carry git's diagnostics: %v", res.Err)
	}
	for _, p := range snap.VerifyRestored(r) {
		t.Error(p)
	}
	if _, err := os.Stat(marker(r)); err == nil {
		t.Error("marker left behind although nothing changed")
	}
}

func TestFailureInjectionPruningFails(t *testing.T) {
	r := purgeFixture(t)
	s := r.StandInGit(map[string]string{"gc": `echo "fatal: injected gc failure" >&2; exit 1`})
	snap := r.Snapshot()

	res := runInjected(t, r, s)
	if code := exit.CodeOf(res.Err); code != exit.Failure {
		t.Fatalf("exit %d (%v), want %d", code, res.Err, exit.Failure)
	}
	if _, err := os.Stat(marker(r)); err != nil {
		t.Error("marker missing after a failed run")
	}
	requireRestorable(t, r, snap)
}

func TestFailureInjectionReflogExpiryFails(t *testing.T) {
	r := purgeFixture(t)
	s := r.StandInGit(map[string]string{"reflog": `echo "fatal: injected reflog failure" >&2; exit 1`})
	snap := r.Snapshot()

	res := runInjected(t, r, s)
	if code := exit.CodeOf(res.Err); code != exit.Failure {
		t.Fatalf("exit %d (%v), want %d", code, res.Err, exit.Failure)
	}
	if _, err := os.Stat(marker(r)); err != nil {
		t.Error("marker missing after a failed run")
	}
	requireRestorable(t, r, snap)
}

func TestFailureInjectionSilentImportNoOpFailsVerification(t *testing.T) {
	r := purgeFixture(t)
	// Ref updates report success but change nothing.
	s := r.StandInGit(map[string]string{"update-ref": `cat >/dev/null; exit 0`})
	snap := r.Snapshot()

	res := runInjected(t, r, s)
	if code := exit.CodeOf(res.Err); code != exit.VerificationFailed {
		t.Fatalf("exit %d (%v), want %d", code, res.Err, exit.VerificationFailed)
	}
	if !strings.Contains(res.Err.Error(), "git filterx restore") {
		t.Errorf("error does not print the restore command: %v", res.Err)
	}
	if _, err := os.Stat(marker(r)); err != nil {
		t.Error("marker missing after failed verification")
	}
	requireRestorable(t, r, snap)
}
