package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aaronflorey/git-filterx/internal/cli"
)

func runMain(t *testing.T, args ...string) (code int, stderr string) {
	t.Helper()
	var errb bytes.Buffer
	code = run(context.Background(), args, cli.Env{
		Stdin:  strings.NewReader(""),
		Stdout: &bytes.Buffer{},
		Stderr: &errb,
		Getenv: func(k string) string {
			if k == "XDG_CONFIG_HOME" {
				return t.TempDir()
			}
			return ""
		},
	})
	return code, errb.String()
}

func TestConfigErrors(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]struct {
		content string
		args    []string
		want    string
	}{
		"unknown key":          {"bogus_key = 1\n", []string{"scan"}, "bogus_key"},
		"invalid regex":        {"[templates]\nbad = ['(']\n", []string{"scan"}, `"("`},
		"unknown template":     {"[templates]\na = ['x']\n", []string{"scan", "--template", "nope"}, `"nope"`},
		"invalid include glob": {"", []string{"scan", "--include", "[a"}, `"[a"`},
		"invalid exclude glob": {"", []string{"scan", "--exclude", "[b"}, `"[b"`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".toml")
			if err := os.WriteFile(cfg, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			code, stderr := runMain(t, append([]string{"--config", cfg}, tc.args...)...)
			if code != 2 || !strings.Contains(stderr, tc.want) {
				t.Errorf("want exit 2 naming %s, got %d: %s", tc.want, code, stderr)
			}
		})
	}
}

func TestUsageErrorsExitTwo(t *testing.T) {
	if code, stderr := runMain(t, "scan", "--nope"); code != 2 || !strings.Contains(stderr, "Usage:") {
		t.Errorf("bad flag: exit %d, stderr %q", code, stderr)
	}
	if code, _ := runMain(t, "bogus"); code != 2 {
		t.Errorf("unknown command: exit %d", code)
	}
}
