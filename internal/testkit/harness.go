package testkit

import (
	"bytes"
	"strings"

	"github.com/aaronflorey/git-filterx/internal/cli"
)

// Result is the outcome of an in-process command run.
type Result struct {
	Stdout string
	Stderr string
	Err    error
}

// Run executes the command tree in-process against the fixture repository,
// with injected args, streams and environment. Standard input is empty and
// not a terminal.
func (r *Repo) Run(args ...string) Result { return r.exec("", false, args) }

// RunWithStdin is Run with injected standard input that is not a terminal.
func (r *Repo) RunWithStdin(stdin string, args ...string) Result { return r.exec(stdin, false, args) }

// RunInteractive is Run with injected standard input that behaves like a
// terminal, for answering confirmation prompts.
func (r *Repo) RunInteractive(stdin string, args ...string) Result {
	return r.exec(stdin, true, args)
}

func (r *Repo) exec(stdin string, tty bool, args []string) Result {
	r.T.Helper()
	var out, errb bytes.Buffer
	root := cli.NewRoot(cli.Env{
		Stdin:           strings.NewReader(stdin),
		Stdout:          &out,
		Stderr:          &errb,
		Getenv:          r.Getenv,
		StdinIsTerminal: func() bool { return tty },
	}, "test")
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(append([]string{"-C", r.Work}, args...))
	err := root.Execute()
	return Result{Stdout: out.String(), Stderr: errb.String(), Err: err}
}
