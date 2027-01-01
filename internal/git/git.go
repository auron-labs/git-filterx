// Package git is the only place that runs the git binary. Every invocation
// uses explicit arguments (no shell), a fixed locale and the caller's context.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// MinVersion is the oldest git release the tool supports.
var MinVersion = Version{2, 36}

// Sentinels returned (wrapped) by Open for conditions that preflight reports.
var (
	ErrTooOld      = errors.New("git is older than the minimum supported version")
	ErrNotWorktree = errors.New("not inside a non-bare git working tree")
)

// Version is a git release as major.minor.
type Version struct{ Major, Minor int }

// AtLeast reports whether v is at or after o.
func (v Version) AtLeast(o Version) bool {
	return v.Major > o.Major || (v.Major == o.Major && v.Minor >= o.Minor)
}

func (v Version) String() string { return fmt.Sprintf("%d.%d", v.Major, v.Minor) }

// Error is a failed git invocation. Message carries git's own diagnostics.
type Error struct {
	Command string
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("git %s: %v", e.Command, e.Err)
	}
	return fmt.Sprintf("git %s: %s", e.Command, e.Message)
}

func (e *Error) Unwrap() error { return e.Err }

// Git runs git inside one repository work tree.
type Git struct {
	// Dir is the repository root once opened.
	Dir     string
	Version Version
	log     *slog.Logger
}

// Open resolves the repository containing dir (the root is found from any
// subdirectory) and verifies the git version.
func Open(ctx context.Context, dir string, log *slog.Logger) (*Git, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	g := &Git{Dir: dir, log: log}

	out, err := g.Run(ctx, "version")
	if err != nil {
		return nil, err
	}
	if g.Version, err = parseVersion(string(out)); err != nil {
		return nil, err
	}
	if !g.Version.AtLeast(MinVersion) {
		return nil, fmt.Errorf("%w: git %s is too old, git-filterx needs git %s or newer", ErrTooOld, g.Version, MinVersion)
	}

	out, err = g.Run(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		var ge *Error
		if errors.As(err, &ge) && ctx.Err() == nil {
			return nil, fmt.Errorf("%w: %w", ErrNotWorktree, err)
		}
		return nil, err
	}
	g.Dir = strings.TrimSpace(string(out))
	return g, nil
}

// GitDir returns the absolute path of the repository's git directory.
func (g *Git) GitDir(ctx context.Context) (string, error) {
	out, err := g.Run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func parseVersion(s string) (Version, error) {
	fields := strings.Fields(s)
	if len(fields) < 3 || fields[0] != "git" || fields[1] != "version" {
		return Version{}, fmt.Errorf("unrecognised git version output %q", strings.TrimSpace(s))
	}
	parts := strings.SplitN(fields[2], ".", 3)
	if len(parts) < 2 {
		return Version{}, fmt.Errorf("unrecognised git version %q", fields[2])
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return Version{}, fmt.Errorf("unrecognised git version %q", fields[2])
	}
	return Version{major, minor}, nil
}

// Run executes git and returns its standard output.
func (g *Git) Run(ctx context.Context, args ...string) ([]byte, error) {
	return g.RunInput(ctx, nil, args...)
}

// RunInput is Run with data supplied on standard input. On failure the
// standard output git wrote is returned along with the error, because some
// commands (fsck) report their findings there.
func (g *Git) RunInput(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	cmd := g.command(ctx, args)
	cmd.Stdin = stdin
	var stdout bytes.Buffer
	stderr := &tailBuffer{max: stderrLimit}
	cmd.Stdout = &stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return stdout.Bytes(), g.wrap(ctx.Err, args, stderr, err)
	}
	return stdout.Bytes(), nil
}

// Process is a running git command whose standard output is streamed.
type Process struct {
	Stdout io.Reader      // set by Start
	Stdin  io.WriteCloser // set by StartInput

	g      *Git
	ctxErr func() error
	cancel context.CancelFunc
	cmd    *exec.Cmd
	args   []string
	stderr *tailBuffer
}

// Start launches git with its standard output available as a stream. The
// caller must finish with Wait or Abort.
func (g *Git) Start(ctx context.Context, args ...string) (*Process, error) {
	return g.start(ctx, false, args)
}

// StartInput launches git with its standard input available as a stream and
// its standard output discarded. The caller must close Stdin and then finish
// with Wait, or finish with Abort.
func (g *Git) StartInput(ctx context.Context, args ...string) (*Process, error) {
	return g.start(ctx, true, args)
}

func (g *Git) start(ctx context.Context, input bool, args []string) (*Process, error) {
	ctx, cancel := context.WithCancel(ctx)
	cmd := g.command(ctx, args)
	stderr := &tailBuffer{max: stderrLimit}
	cmd.Stderr = stderr
	p := &Process{g: g, ctxErr: ctx.Err, cancel: cancel, cmd: cmd, args: args, stderr: stderr}
	var err error
	if input {
		p.Stdin, err = cmd.StdinPipe()
	} else {
		p.Stdout, err = cmd.StdoutPipe()
	}
	if err != nil {
		cancel()
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, g.wrap(ctx.Err, args, stderr, err)
	}
	return p, nil
}

// Wait waits for git to exit after its output has been consumed.
func (p *Process) Wait() error {
	defer p.cancel()
	if err := p.cmd.Wait(); err != nil {
		return p.g.wrap(p.ctxErr, p.args, p.stderr, err)
	}
	return nil
}

// Abort stops git without reporting its exit status.
func (p *Process) Abort() {
	p.cancel()
	_ = p.cmd.Wait()
}

func (g *Git) command(ctx context.Context, args []string) *exec.Cmd {
	g.log.Debug("git", "dir", g.Dir, "args", args)
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // fixed binary, explicit args, no shell
	cmd.Dir = g.Dir
	// Fixed locale keeps output parseable; optional locks off keeps read-only
	// commands from touching the repository.
	cmd.Env = append(os.Environ(), "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0")
	return cmd
}

func (g *Git) wrap(ctxErr func() error, args []string, stderr *tailBuffer, err error) error {
	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	if cerr := ctxErr(); cerr != nil {
		return fmt.Errorf("git %s: %w", name, cerr)
	}
	e := &Error{Command: name, Message: strings.TrimSpace(stderr.String()), Err: err}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		g.log.Debug("git failed", "command", name, "exit", exitErr.ExitCode())
	}
	return e
}

const stderrLimit = 64 << 10

// tailBuffer keeps the first max bytes written and discards the rest.
type tailBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.buf.Len(); room > 0 {
		b.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (b *tailBuffer) String() string { return b.buf.String() }
