package testkit

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// StandIn is a git executable placed first on PATH that forwards to the real
// git, except that while armed it runs a shell snippet in place of chosen
// subcommands. It injects failures into the tool's own git invocations; the
// fixture's git calls are only affected while armed.
type StandIn struct {
	// Dir is the directory holding the stand-in. Snippets can use it as $dir,
	// for example to leave marker files the test can wait for.
	Dir string
}

// StandInGit installs a stand-in for the test. rules maps a git subcommand to
// the shell snippet that replaces it while armed; a snippet that falls through
// runs the real command.
func (r *Repo) StandInGit(rules map[string]string) *StandIn {
	r.T.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		r.T.Fatal(err)
	}
	dir := filepath.Join(r.Root, "standin")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		r.T.Fatal(err)
	}
	cmds := make([]string, 0, len(rules))
	for c := range rules {
		cmds = append(cmds, c)
	}
	sort.Strings(cmds)
	var b strings.Builder
	b.WriteString("#!/bin/sh\ndir=" + shellQuote(dir) + "\nif [ -f \"$dir/armed\" ]; then\ncase \"$1\" in\n")
	for _, c := range cmds {
		fmt.Fprintf(&b, "%s)\n%s\n;;\n", c, rules[c])
	}
	b.WriteString("esac\nfi\nexec " + shellQuote(realGit) + " \"$@\"\n")
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(b.String()), 0o700); err != nil { //nolint:gosec // test script must be executable
		r.T.Fatal(err)
	}
	r.T.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return &StandIn{Dir: dir}
}

// Arm makes the stand-in replace its configured subcommands.
func (s *StandIn) Arm() error {
	if err := os.WriteFile(filepath.Join(s.Dir, "armed"), nil, 0o600); err != nil {
		return fmt.Errorf("arm stand-in: %w", err)
	}
	return nil
}

// Disarm makes the stand-in forward everything to the real git.
func (s *StandIn) Disarm() error {
	if err := os.Remove(filepath.Join(s.Dir, "armed")); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("disarm stand-in: %w", err)
	}
	return nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
