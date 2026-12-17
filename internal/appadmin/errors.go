package appadmin

import (
	"errors"
	"fmt"
	"strings"
)

// Kind classifies why an app-management call failed.
//
// It is deliberately small. A caller that only needs "the device said no"
// can look at KindHTTP or KindAPI; a caller that wants to know whether it is
// safe to try again can look at Retryable; and a caller that wants to tell a
// refused request apart from an unreachable device can look at KindProtected
// and KindUnreachable.
type Kind int

const (
	// KindUnknown is the zero value. It is never used for a real failure.
	KindUnknown Kind = iota
	// KindHTTP means the device answered with a status outside 2xx.
	KindHTTP
	// KindAPI means the device answered 2xx but put an error envelope in the
	// body.
	KindAPI
	// KindNotFound means the device answered 404: the service does not exist.
	KindNotFound
	// KindConflict means the device answered 409: the service already exists.
	KindConflict
	// KindTimeout means the request did not finish inside its budget.
	//
	// For a mutating call a timeout is ambiguous: the device may still be
	// doing the work. Mutating calls therefore report a timeout in their
	// result rather than as an error, so that the caller re-checks the
	// service state instead of guessing.
	KindTimeout
	// KindCanceled means the caller's context was canceled.
	//
	// For a mutating call a cancellation also leaves the outcome unknown:
	// the request was sent, and the device may still be working on it. The
	// service state has to be re-checked.
	KindCanceled
	// KindUnreachable means nothing accepted the connection.
	KindUnreachable
	// KindDecode means the body was not the JSON this client expected.
	KindDecode
	// KindTooLarge means the body was over the configured size cap.
	KindTooLarge
	// KindInvalid means the request was refused locally, before anything was
	// sent: a malformed service id, a missing credential, an unknown catalog
	// entry. The device was never asked.
	KindInvalid
	// KindProtected means the request named a reserved core service and was
	// refused locally, before anything was sent.
	KindProtected
)

// String returns a short, stable name for the kind.
func (k Kind) String() string {
	switch k {
	case KindHTTP:
		return "http"
	case KindAPI:
		return "api"
	case KindNotFound:
		return "not found"
	case KindConflict:
		return "conflict"
	case KindTimeout:
		return "timeout"
	case KindCanceled:
		return "canceled"
	case KindUnreachable:
		return "unreachable"
	case KindDecode:
		return "decode"
	case KindTooLarge:
		return "too large"
	case KindInvalid:
		return "invalid"
	case KindProtected:
		return "protected"
	default:
		return "unknown"
	}
}

// Sentinels for errors.Is. Every *Error unwraps to the sentinel for its kind
// plus whatever underlying cause it carried, so a caller can ask
// errors.Is(err, ErrTimeout) without knowing which call produced it.
var (
	// ErrHTTP means the device answered with a non-2xx status.
	ErrHTTP = errors.New("appadmin: http error status")
	// ErrAPI means the device put an error envelope in a successful response.
	ErrAPI = errors.New("appadmin: api error envelope")
	// ErrNotFound means the device does not know that service.
	ErrNotFound = errors.New("appadmin: service not found")
	// ErrConflict means the service already exists.
	ErrConflict = errors.New("appadmin: service already exists")
	// ErrTimeout means the request ran out of time.
	ErrTimeout = errors.New("appadmin: request timed out")
	// ErrCanceled means the caller's context was canceled.
	ErrCanceled = errors.New("appadmin: request canceled")
	// ErrUnreachable means nothing accepted the connection.
	ErrUnreachable = errors.New("appadmin: device unreachable")
	// ErrDecode means the response was not the JSON this client expected.
	ErrDecode = errors.New("appadmin: malformed response")
	// ErrTooLarge means the response was over the size cap.
	ErrTooLarge = errors.New("appadmin: response too large")
	// ErrInvalid means the request was refused locally and never sent.
	ErrInvalid = errors.New("appadmin: invalid request")
	// ErrProtected means a reserved core service was protected from a
	// destructive call.
	ErrProtected = errors.New("appadmin: reserved service protected")
)

// Error is the typed error every failing call in this package returns.
//
// Callers should match it with errors.As and use the package sentinels with
// errors.Is:
//
//	var ae *appadmin.Error
//	if errors.As(err, &ae) && ae.Kind == appadmin.KindProtected {
//		// a reserved core service refused a destructive call
//	}
type Error struct {
	// Op names the call that failed, for example "Install" or "Remove".
	Op string
	// Kind classifies the failure.
	Kind Kind
	// Status is the HTTP status code, or 0 when no response arrived.
	Status int
	// Code is the device's own error code, or 0 when it sent none.
	Code int
	// Message is the device's own text, or a short local explanation. It has
	// already had the bearer key and every registered secret taken out of it,
	// so it is safe to log.
	Message string
	// Err is the underlying cause, if there was one.
	Err error
}

// Error implements the error interface.
func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString("appadmin: ")
	if e.Op != "" {
		b.WriteString(e.Op)
		b.WriteString(": ")
	}
	b.WriteString(e.Kind.String())
	if e.Status != 0 {
		fmt.Fprintf(&b, " (HTTP %d)", e.Status)
	}
	if e.Code != 0 {
		fmt.Fprintf(&b, " (code %d)", e.Code)
	}
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	return b.String()
}

// Unwrap exposes both the sentinel for the kind and the underlying cause, so
// that errors.Is finds ErrTimeout, ErrHTTP and friends, and so that
// errors.Is(err, context.Canceled) works for a canceled call.
func (e *Error) Unwrap() []error {
	errs := make([]error, 0, 2)
	if s := e.sentinel(); s != nil {
		errs = append(errs, s)
	}
	if e.Err != nil {
		errs = append(errs, e.Err)
	}
	return errs
}

// sentinel returns the package sentinel that matches the kind.
func (e *Error) sentinel() error {
	switch e.Kind {
	case KindHTTP:
		return ErrHTTP
	case KindAPI:
		return ErrAPI
	case KindNotFound:
		return ErrNotFound
	case KindConflict:
		return ErrConflict
	case KindTimeout:
		return ErrTimeout
	case KindCanceled:
		return ErrCanceled
	case KindUnreachable:
		return ErrUnreachable
	case KindDecode:
		return ErrDecode
	case KindTooLarge:
		return ErrTooLarge
	case KindInvalid:
		return ErrInvalid
	case KindProtected:
		return ErrProtected
	default:
		return nil
	}
}

// Retryable reports whether trying the same call again could plausibly
// succeed.
//
// Only a failure that never reached the device qualifies. An HTTP status, even
// a 5xx, means the device answered, and so did an error envelope, a malformed
// body and a body that was too large: none of those get better by asking
// again. A timeout with no status is retryable, because the device may simply
// have been slow to answer.
func (e *Error) Retryable() bool {
	switch e.Kind {
	case KindUnreachable:
		return true
	case KindTimeout:
		return e.Status == 0
	default:
		return false
	}
}

// AsError extracts a *Error from an error chain.
func AsError(err error) (*Error, bool) {
	var ae *Error
	ok := errors.As(err, &ae)
	return ae, ok
}

// invalidError builds a local refusal: the device was never asked.
func invalidError(op, message string) *Error {
	return &Error{Op: op, Kind: KindInvalid, Message: message}
}

// protectedError builds a local refusal for a reserved core service.
func protectedError(op, message string) *Error {
	return &Error{Op: op, Kind: KindProtected, Message: message}
}
