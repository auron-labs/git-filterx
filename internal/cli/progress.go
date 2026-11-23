package cli

import (
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"golang.org/x/term"
)

// stderrIsTerminal reports whether diagnostics go to a person at a terminal.
func (a *app) stderrIsTerminal() bool {
	if a.env.StderrIsTerminal != nil {
		return a.env.StderrIsTerminal()
	}
	f, ok := a.env.Stderr.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// fancy reports whether colour and animation may be used on stderr: only on a
// terminal, never when NO_COLOR is set, and never with --verbose, whose log
// lines would land in the middle of the spinner's line.
func (a *app) fancy() bool {
	return !a.verbose && a.env.Getenv("NO_COLOR") == "" && a.stderrIsTerminal()
}

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// step announces a long-running step on stderr and returns a function that
// ends it. On a terminal the step is animated; otherwise it is one plain line.
func (a *app) step(msg string) func() {
	w := a.env.Stderr
	if !a.fancy() {
		_, _ = fmt.Fprintln(w, msg+"...")
		return func() {}
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for i := 0; ; i++ {
			writeSpinner(w, spinnerFrames[i%len(spinnerFrames)], msg)
			select {
			case <-stop:
				_, _ = fmt.Fprintf(w, "\r\x1b[K\x1b[32m✓\x1b[0m %s\n", msg)
				return
			case <-t.C:
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(stop)
			<-done
		})
	}
}

func writeSpinner(w io.Writer, frame, msg string) {
	_, _ = fmt.Fprintf(w, "\r\x1b[K\x1b[36m%s\x1b[0m %s", frame, msg)
}
