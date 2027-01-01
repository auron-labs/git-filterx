// Command git-filterx removes paths from every trace of a git repository.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/aaronflorey/git-filterx/internal/cli"
	"github.com/aaronflorey/git-filterx/internal/exit"
	"github.com/aaronflorey/git-filterx/internal/telemetry"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = ""

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], cli.Env{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Getenv: os.Getenv,
	})
	stop()
	os.Exit(code)
}

// run executes the command tree and maps the outcome to an exit code. It is
// the only place that renders the final error.
func run(ctx context.Context, args []string, env cli.Env) int {
	root := cli.NewRoot(env, buildVersion())
	root.SetArgs(args)
	err := root.ExecuteContext(ctx)
	if err == nil {
		return exit.OK
	}
	code := exit.CodeOf(err)
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		code = exit.Interrupted
	}
	if code != exit.Interrupted {
		telemetry.New(env.Getenv("SENTRY_DSN"), buildVersion(), nil).Report(err)
	}
	_, _ = fmt.Fprintf(env.Stderr, "git-filterx: %v\n", err)
	return code
}

func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "dev"
}
