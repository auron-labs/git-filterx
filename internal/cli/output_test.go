package cli_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/cli"
	"github.com/aaronflorey/git-filterx/internal/testkit"
)

type captured struct{ stdout, stderr bytes.Buffer }

func runCaptured(t *testing.T, r *testkit.Repo, tty bool, env map[string]string, args ...string) (*captured, error) {
	t.Helper()
	c := &captured{}
	root := cli.NewRoot(cli.Env{
		Stdin:  strings.NewReader(""),
		Stdout: &c.stdout,
		Stderr: &c.stderr,
		Getenv: func(k string) string {
			if v, ok := env[k]; ok {
				return v
			}
			return r.Getenv(k)
		},
		StderrIsTerminal: func() bool { return tty },
	}, "test")
	root.SetArgs(append([]string{"-C", r.Work}, args...))
	return c, root.Execute() //nolint:wrapcheck // test helper
}

func outputEnv(*testing.T) map[string]string { return map[string]string{} }

func TestOutputReportOnStdoutProgressOnStderr(t *testing.T) {
	r := purgeFixture(t)
	c, err := runCaptured(t, r, false, outputEnv(t), append([]string{"-v"}, purgeArgs...)...)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, c.stderr.String())
	}
	if !strings.Contains(c.stdout.String(), "Backup:") {
		t.Errorf("report missing from stdout:\n%s", c.stdout.String())
	}
	if strings.Contains(c.stderr.String(), "Backup:") {
		t.Errorf("report leaked to stderr:\n%s", c.stderr.String())
	}
	if !strings.Contains(c.stderr.String(), "Rewriting history") {
		t.Errorf("progress missing from stderr:\n%s", c.stderr.String())
	}
	if strings.Contains(c.stdout.String(), "Rewriting history") {
		t.Errorf("progress leaked to stdout:\n%s", c.stdout.String())
	}
}

func TestOutputVerboseLogsGitInvocations(t *testing.T) {
	r := purgeFixture(t)
	c, err := runCaptured(t, r, false, outputEnv(t), "scan", "-v", "--include", "**/.env")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.stderr.String(), "args=") || !strings.Contains(c.stderr.String(), "rev-parse") {
		t.Errorf("verbose output does not log git invocations:\n%s", c.stderr.String())
	}
	c, err = runCaptured(t, r, false, outputEnv(t), "scan", "--include", "**/.env")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.stderr.String(), "rev-parse") {
		t.Errorf("git invocations logged without --verbose:\n%s", c.stderr.String())
	}
}

func TestOutputNoColourWhenNotTerminal(t *testing.T) {
	r := purgeFixture(t)
	c, err := runCaptured(t, r, false, outputEnv(t), "scan", "--include", "**/.env")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.stderr.String(), "\x1b") || strings.Contains(c.stdout.String(), "\x1b") {
		t.Errorf("escape sequences written to a non-terminal: %q %q", c.stderr.String(), c.stdout.String())
	}
}

func TestOutputNoColourWhenNoColorSet(t *testing.T) {
	r := purgeFixture(t)
	env := outputEnv(t)
	env["NO_COLOR"] = "1"
	c, err := runCaptured(t, r, true, env, "scan", "--include", "**/.env")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.stderr.String(), "\x1b") || strings.Contains(c.stdout.String(), "\x1b") {
		t.Errorf("escape sequences written despite NO_COLOR: %q", c.stderr.String())
	}
	if !strings.Contains(c.stderr.String(), "Analysing history") {
		t.Errorf("progress missing:\n%s", c.stderr.String())
	}
}

func TestOutputAnimatesOnTerminal(t *testing.T) {
	r := purgeFixture(t)
	c, err := runCaptured(t, r, true, outputEnv(t), "scan", "--include", "**/.env")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.stderr.String(), "\x1b[") {
		t.Errorf("no styling on a terminal: %q", c.stderr.String())
	}
	if strings.Contains(c.stdout.String(), "\x1b") {
		t.Errorf("reports must stay plain: %q", c.stdout.String())
	}
}

func TestOutputErrorNamesStep(t *testing.T) {
	r := testkit.New(t)
	res := r.Run("-C", t.TempDir(), "scan", "--include", "**/.env")
	if res.Err == nil {
		t.Fatal("expected an error outside a repository")
	}
	if !strings.Contains(res.Err.Error(), "git rev-parse") {
		t.Errorf("error does not carry git's step and message: %v", res.Err)
	}
	if strings.Contains(res.Err.Error(), "Usage:") || strings.Contains(res.Stderr, "Usage:") {
		t.Errorf("operational failure printed usage")
	}
}

func TestFinalReportContent(t *testing.T) {
	r := purgeFixture(t)
	c, err := runCaptured(t, r, false, outputEnv(t), purgeArgs...)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, c.stderr.String())
	}
	out := c.stdout.String()
	for _, want := range []string{
		"Backup: ", "contains the removed files",
		"Refs deleted because no history was left", "refs/heads/onlysecret",
		"Re-add the remote", "Force-push", "Re-clone", "Rotate", "Delete the backup",
		"Fetching or pulling", "brings the removed files back",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("final report missing %q:\n%s", want, out)
		}
	}
}
