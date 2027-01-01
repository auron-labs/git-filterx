package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"

	"github.com/aaronflorey/git-filterx/internal/exit"
)

const testDSN = "https://public@example.invalid/1"

type captureTransport struct {
	mu     sync.Mutex
	events []*sentry.Event
}

func (c *captureTransport) Configure(sentry.ClientOptions)        {}
func (c *captureTransport) Flush(time.Duration) bool              { return true }
func (c *captureTransport) FlushWithContext(context.Context) bool { return true }
func (c *captureTransport) Close()                                {}
func (c *captureTransport) SendEvent(e *sentry.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, e)
}

func TestSentryNoDSNSendsNothing(t *testing.T) {
	tr := &captureTransport{}
	r := New("", "test", tr)
	r.Report(errors.New("boom"))
	if len(tr.events) != 0 {
		t.Fatalf("want no events, got %d", len(tr.events))
	}
}

func TestSentryExpectedErrorsNotReported(t *testing.T) {
	tr := &captureTransport{}
	r := New(testDSN, "test", tr)
	for _, code := range []int{exit.Misuse, exit.Preflight, exit.Interrupted} {
		r.Report(exit.New(code, errors.New("expected")))
	}
	if len(tr.events) != 0 {
		t.Fatalf("want no events, got %d", len(tr.events))
	}
}

func TestSentryEventHasNoSensitiveStrings(t *testing.T) {
	tr := &captureTransport{}
	r := New(testDSN, "test", tr)

	secrets := []string{
		"/home/alice/work/secret-repo/.env",
		`^config/.*\.pem$`,
		"secret-repo",
		"git@github.com:acme/secret-repo.git",
		"https://token@example.com/acme/secret-repo.git",
	}
	err := fmt.Errorf("rewrite %s with %s from %s: %w", secrets[0], secrets[1], secrets[4],
		exit.New(exit.Failure, fmt.Errorf("repo %s remote %s", secrets[2], secrets[3])))
	r.Report(err)

	if len(tr.events) != 1 {
		t.Fatalf("want 1 event, got %d", len(tr.events))
	}
	raw, jerr := json.Marshal(tr.events[0])
	if jerr != nil {
		t.Fatal(jerr)
	}
	body := string(raw)
	for _, s := range secrets {
		if strings.Contains(body, s) {
			t.Errorf("event contains %q: %s", s, body)
		}
	}
	if len(tr.events[0].Exception) == 0 {
		t.Error("event should still carry the exception type")
	}
}

func TestSentryStackPathsAreBaseNames(t *testing.T) {
	tr := &captureTransport{}
	r := New(testDSN, "test", tr)
	r.Report(errors.New("x"))
	for _, ex := range tr.events[0].Exception {
		if ex.Stacktrace == nil {
			continue
		}
		for _, f := range ex.Stacktrace.Frames {
			if strings.Contains(f.Filename, "/") || f.AbsPath != "" {
				t.Errorf("frame leaks path: %+v", f)
			}
		}
	}
}
