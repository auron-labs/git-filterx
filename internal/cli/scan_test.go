package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // test helper
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func commitAll(t *testing.T, dir, msg string) {
	t.Helper()
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", msg)
}

func scanRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+k+"_NAME", "T")
		t.Setenv("GIT_"+k+"_EMAIL", "t@example.com")
	}
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	writeFile(t, dir, "keep.txt", "keep\n")
	writeFile(t, dir, "sub dir/é.env", "SECRET=1\n")
	commitAll(t, dir, "one")
	writeFile(t, dir, "sub dir/é.env", "SECRET=22\n")
	commitAll(t, dir, "two")
	gitIn(t, dir, "tag", "v1")
	gitIn(t, dir, "checkout", "-q", "-b", "side", "main~1")
	writeFile(t, dir, "other.txt", "x\n")
	commitAll(t, dir, "side")
	gitIn(t, dir, "checkout", "-q", "main")
	writeFile(t, dir, "copy.txt", "SECRET=22\n")
	commitAll(t, dir, "copy of secret")
	gitIn(t, dir, "checkout", "-q", "--orphan", "clean")
	gitIn(t, dir, "rm", "-rf", "-q", ".")
	writeFile(t, dir, "fine.txt", "fine\n")
	commitAll(t, dir, "unrelated")
	gitIn(t, dir, "checkout", "-q", "main")
	return dir
}

func TestScanReport(t *testing.T) {
	dir := scanRepo(t)
	refsBefore := gitIn(t, dir, "for-each-ref")
	objectsBefore := gitIn(t, dir, "count-objects", "-v")

	out, err := execute(t, map[string]string{"XDG_CONFIG_HOME": t.TempDir()}, "scan", "-C", dir, "--include", "**/*.env")
	if err != nil {
		t.Fatalf("scan: %v\n%s", err, out)
	}
	for _, want := range []string{
		"sub dir/é.env", "2 commits", "19 B",
		"refs/heads/main", "refs/tags/v1",
		"also exists at copy.txt",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("report missing %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "refs/heads/side") {
		t.Errorf("side branch contains the first version and must be listed:\n%s", out)
	}
	if strings.Contains(out, "refs/heads/clean") {
		t.Errorf("unrelated branch must not be listed:\n%s", out)
	}
	if got := gitIn(t, dir, "for-each-ref"); got != refsBefore {
		t.Errorf("refs changed:\n%s\n%s", refsBefore, got)
	}
	if got := gitIn(t, dir, "count-objects", "-v"); got != objectsBefore {
		t.Errorf("object store changed:\n%s\n%s", objectsBefore, got)
	}
	if st := gitIn(t, dir, "status", "--porcelain"); st != "" {
		t.Errorf("working tree changed: %s", st)
	}
}

func TestScanShowsRulesAndWhatEachSelected(t *testing.T) {
	dir := scanRepo(t)
	cfg := filepath.Join(t.TempDir(), "config.toml")
	writeFile(t, filepath.Dir(cfg), "config.toml", "default_templates = ['envs']\n[templates]\nenvs = ['\\.env$']\n")

	out, err := execute(t, map[string]string{"XDG_CONFIG_HOME": t.TempDir()}, "scan", "-C", dir, "--config", cfg,
		"--include", "keep.txt", "--include", ".planning/**", "--exclude", "copy.txt")
	if err != nil {
		t.Fatalf("scan: %v\n%s", err, out)
	}
	lines := strings.Split(out, "\n")
	for _, want := range [][]string{
		{"1 path", `template envs \.env$`},
		{"1 path", "include keep.txt"},
		{"0 paths", "include .planning/**"},
		{"exclude copy.txt"},
		{"sub dir/é.env", "[template envs]"},
		{"keep.txt", "[include keep.txt]"},
	} {
		if !slices.ContainsFunc(lines, func(l string) bool {
			for _, w := range want {
				if !strings.Contains(l, w) {
					return false
				}
			}
			return true
		}) {
			t.Errorf("no line contains all of %q:\n%s", want, out)
		}
	}
}

func TestScanCollapsesToolRefNamespaces(t *testing.T) {
	r := purgeFixture(t)
	res := r.Run("scan", "--include", "**/.env")
	if res.Err != nil {
		t.Fatalf("scan: %v\n%s", res.Err, res.Stderr)
	}
	if !strings.Contains(res.Stdout, "refs/t3/* (2 refs)") || strings.Contains(res.Stdout, "refs/t3/checkpoints") {
		t.Errorf("checkpoint refs not collapsed into one line:\n%s", res.Stdout)
	}
	if !strings.Contains(res.Stdout, "refs/heads/main") || !strings.Contains(res.Stdout, "refs/heads/feature") {
		t.Errorf("branches must stay listed by name:\n%s", res.Stdout)
	}
}

func TestScanDoesNotWarnAboutSharedEmptyContent(t *testing.T) {
	dir := scanRepo(t)
	writeFile(t, dir, "dist/.gitkeep", "")
	writeFile(t, dir, "site/.gitkeep", "")
	commitAll(t, dir, "placeholders")
	out, err := execute(t, map[string]string{"XDG_CONFIG_HOME": t.TempDir()}, "scan", "-C", dir, "--include", "dist/**")
	if err != nil || !strings.Contains(out, "dist/.gitkeep") || strings.Contains(out, "also exists at") {
		t.Errorf("err %v, out:\n%s", err, out)
	}
}

func TestScanReportFromSubdirectory(t *testing.T) {
	dir := scanRepo(t)
	out, err := execute(t, map[string]string{"XDG_CONFIG_HOME": t.TempDir()}, "scan", "-C", filepath.Join(dir, "sub dir"), "--include", "keep.txt")
	if err != nil || !strings.Contains(out, "keep.txt") {
		t.Errorf("err %v, out:\n%s", err, out)
	}
}

func TestScanNothingMatched(t *testing.T) {
	dir := scanRepo(t)
	out, err := execute(t, map[string]string{"XDG_CONFIG_HOME": t.TempDir()}, "scan", "-C", dir, "--include", "nope/**")
	if err != nil || !strings.Contains(out, "Nothing matched") {
		t.Errorf("err %v, out:\n%s", err, out)
	}
}

func TestScanOutsideRepository(t *testing.T) {
	scanRepo(t)
	_, err := execute(t, map[string]string{"XDG_CONFIG_HOME": t.TempDir()}, "scan", "-C", t.TempDir(), "--include", "x")
	if err == nil {
		t.Error("expected an error outside a repository")
	}
}
