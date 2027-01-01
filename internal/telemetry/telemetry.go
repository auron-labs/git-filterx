// Package telemetry reports unexpected errors to Sentry when a DSN is present
// in the environment. Events are reduced to error types and code locations;
// error messages are never sent because they carry paths, patterns and remote
// URLs.
package telemetry

import (
	"path"
	"time"

	"github.com/getsentry/sentry-go"

	"github.com/aaronflorey/git-filterx/internal/exit"
)

const flushTimeout = 2 * time.Second

// Reporter sends scrubbed error events. The zero value and nil are disabled.
type Reporter struct {
	client *sentry.Client
}

// New returns a Reporter that is enabled only when dsn is non-empty. A DSN
// that cannot be used disables reporting. transport overrides the default
// HTTP transport and is intended for tests.
func New(dsn, release string, transport sentry.Transport) *Reporter {
	if dsn == "" {
		return nil
	}
	client, err := sentry.NewClient(sentry.ClientOptions{
		Dsn:            dsn,
		Release:        release,
		Transport:      transport,
		MaxBreadcrumbs: -1,
		BeforeSend: func(event *sentry.Event, _ *sentry.EventHint) *sentry.Event {
			return scrub(event)
		},
	})
	if err != nil {
		return nil
	}
	return &Reporter{client: client}
}

// Unexpected reports whether err is an operational or verification failure
// rather than a usage error, preflight refusal or interrupt.
func Unexpected(err error) bool {
	switch exit.CodeOf(err) {
	case exit.Failure, exit.VerificationFailed:
		return true
	}
	return false
}

// Report sends err if it is unexpected and waits briefly for delivery.
func (r *Reporter) Report(err error) {
	if r == nil || err == nil || !Unexpected(err) {
		return
	}
	hub := sentry.NewHub(r.client, sentry.NewScope())
	hub.CaptureException(err)
	r.client.Flush(flushTimeout)
}

// scrub keeps only what is safe to send: exception types, code locations
// inside the binary (file base names), release and environment.
func scrub(event *sentry.Event) *sentry.Event {
	event.Message = ""
	event.Transaction = ""
	event.ServerName = ""
	event.User = sentry.User{}
	event.Request = nil
	event.DebugMeta = nil
	event.Tags = nil
	event.Contexts = nil
	event.Breadcrumbs = nil
	event.Modules = nil
	event.Fingerprint = nil
	event.Sdk.Integrations = nil
	for i := range event.Exception {
		ex := &event.Exception[i]
		ex.Value = ""
		ex.Mechanism = nil
		scrubStacktrace(ex.Stacktrace)
	}
	for i := range event.Threads {
		scrubStacktrace(event.Threads[i].Stacktrace)
	}
	return event
}

func scrubStacktrace(st *sentry.Stacktrace) {
	if st == nil {
		return
	}
	for i := range st.Frames {
		f := &st.Frames[i]
		f.AbsPath = ""
		f.Filename = path.Base(f.Filename)
		f.Vars = nil
		f.PreContext = nil
		f.ContextLine = ""
		f.PostContext = nil
	}
}
