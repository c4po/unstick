// Package herr is the one error type the hub's HTTP layer knows how to render: a status, a machine-readable code,
// a human message and the few extra fields the wire format carries (retry-after, poll interval, the ask's state).
package herr

import "fmt"

// Error is returned by every package below the HTTP layer for conditions that have a defined wire response.
type Error struct {
	Status     int
	Code       string
	Message    string
	RetryAfter int // seconds; 0 = no Retry-After header
	Interval   int // seconds; the poll interval a slow_down answer asks for (0 = absent)
	State      any // the current view of the ask, attached to 409/424 answers (nil = absent)
}

func (e *Error) Error() string { return fmt.Sprintf("%d %s: %s", e.Status, e.Code, e.Message) }

// New builds an error with no extras.
func New(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

// BadRequest is the common 400 invalid_request.
func BadRequest(message string) *Error { return New(400, "invalid_request", message) }

// Badf is BadRequest with formatting.
func Badf(format string, a ...any) *Error { return BadRequest(fmt.Sprintf(format, a...)) }

// WithRetryAfter returns the error with a Retry-After of n seconds.
func (e *Error) WithRetryAfter(n int) *Error { e.RetryAfter = n; return e }

// WithState attaches the ask view that explains a conflict.
func (e *Error) WithState(v any) *Error { e.State = v; return e }
