// Package exit defines the process exit codes and the error type that carries them.
package exit

import "errors"

// Process exit codes.
const (
	OK                 = 0
	Failure            = 1   // operational failure
	Misuse             = 2   // usage or configuration error
	Preflight          = 3   // preflight refusal, repository unchanged
	VerificationFailed = 4   // verification failed after rewrite, repository changed
	Interrupted        = 130 // interrupted by signal
)

// Error is an error with an associated exit code.
type Error struct {
	Code int
	Err  error
}

func (e *Error) Error() string { return e.Err.Error() }

func (e *Error) Unwrap() error { return e.Err }

// New wraps err with an exit code.
func New(code int, err error) error {
	return &Error{Code: code, Err: err}
}

// CodeOf returns the exit code carried by err, or Failure when it carries none.
func CodeOf(err error) int {
	if err == nil {
		return OK
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return Failure
}
