package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/cli"
)

func execute(t *testing.T, env map[string]string, args ...string) (stdout string, err error) {
	t.Helper()
	var out bytes.Buffer
	root := cli.NewRoot(cli.Env{
		Stdin:  strings.NewReader(""),
		Stdout: &out,
		Stderr: &out,
		Getenv: func(k string) string { return env[k] },
	}, "1.2.3")
	root.SetArgs(args)
	err = root.Execute()
	return out.String(), err
}

func TestHelpVersion(t *testing.T) {
	xdg := t.TempDir()
	env := map[string]string{"XDG_CONFIG_HOME": xdg}

	out, err := execute(t, env, "--help")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{filepath.Join(xdg, "git-filterx", "config.toml"), "environment variables", "command-line flags", "config file", "Exclusion always wins"} {
		if !strings.Contains(out, want) {
			t.Errorf("help missing %q", want)
		}
	}
	out, err = execute(t, env, "--version")
	if err != nil || !strings.Contains(out, "1.2.3") {
		t.Errorf("version output %q, err %v", out, err)
	}
	if entries, _ := os.ReadDir(xdg); len(entries) != 0 {
		t.Errorf("help/version must have no side effects, found %v", entries)
	}
}

func TestNoTemplateActive(t *testing.T) {
	env := map[string]string{"XDG_CONFIG_HOME": t.TempDir()}
	for _, cmd := range []string{"scan", "run"} {
		out, err := execute(t, env, cmd)
		if err != nil || !strings.Contains(out, "Nothing selected") {
			t.Errorf("%s: want nothing selected, got out=%q err=%v", cmd, out, err)
		}
	}
}

func TestConfigInit(t *testing.T) {
	xdg := t.TempDir()
	env := map[string]string{"XDG_CONFIG_HOME": xdg}
	want := filepath.Join(xdg, "git-filterx", "config.toml")

	out, err := execute(t, env, "config", "init")
	if err != nil || strings.TrimSpace(out) != want {
		t.Fatalf("init printed %q, err %v", out, err)
	}
	if _, err := execute(t, env, "config", "init"); err == nil {
		t.Error("second init without --force should fail")
	}
	if _, err := execute(t, env, "config", "init", "--force"); err != nil {
		t.Errorf("init --force: %v", err)
	}
}

func TestCompletions(t *testing.T) {
	env := map[string]string{"XDG_CONFIG_HOME": t.TempDir()}
	out, err := execute(t, env, "__complete", "scan", "--template", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"dotenv", "private-keys", "dependencies"} {
		if !strings.Contains(out, name) {
			t.Errorf("template completion missing %q in %q", name, out)
		}
	}
	out, err = execute(t, env, "__complete", "scan", "--")
	if err != nil || !strings.Contains(out, "--include") || !strings.Contains(out, "--exclude") {
		t.Errorf("flag completion incomplete: %q %v", out, err)
	}
	if out, err = execute(t, env, "completion", "bash"); err != nil || out == "" {
		t.Errorf("completion script: %v", err)
	}
}
