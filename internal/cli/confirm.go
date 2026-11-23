package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// stdinIsTerminal reports whether input comes from a person at a terminal.
func (a *app) stdinIsTerminal() bool {
	if a.env.StdinIsTerminal != nil {
		return a.env.StdinIsTerminal()
	}
	f, ok := a.env.Stdin.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// confirm asks the user to type the repository directory name before a
// destructive action. yes skips the prompt; without it and without a terminal
// the command fails with a usage error instead of waiting for input.
func (a *app) confirm(cmd *cobra.Command, yes bool, action, repoName string) error {
	if yes {
		return nil
	}
	if !a.stdinIsTerminal() {
		return usageError(cmd, errors.New("confirmation needs a terminal; pass --yes to proceed without one"))
	}
	_, _ = fmt.Fprintf(a.env.Stderr, "%s\nType the repository directory name (%s) to continue: ", action, repoName)
	line, err := bufio.NewReader(a.env.Stdin).ReadString('\n')
	if strings.TrimSpace(line) == repoName {
		return nil
	}
	if err != nil && line == "" {
		return failure(errors.New("no confirmation received; nothing was changed"))
	}
	return failure(errors.New("confirmation did not match the repository directory name; nothing was changed"))
}
