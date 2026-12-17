package devicectl

import (
	"errors"
	"fmt"
	"strings"
)

// Kind classifies why a call to the device failed.
//
// It is deliberately small. A caller that only needs "the device said no" can
// look at KindHTTP or KindAPI; a caller that wants to know whether it is safe
// to try again can look at Retryable; and a caller that wants to tell a
// refused request apart from an unreachable device can look at KindUnreachable
// and KindUnconfirmed.
type Kind int

const (
	// KindUnknown is the zero value. It is never used for a real failure.
	KindUnknown Kind = iota
	// KindHTTP means the device answered with a status outside 2xx.
	KindHTTP
	// KindAPI means the device answered 2xx but put an error envelope in the
	// body.
	KindAPI
	// KindNotFound means the device answered 404: the route or the service is
	// not there.
	KindNotFound
	// KindTimeout means the request did not finish inside its budget.
	//
	// For a command a timeout is ambiguous: the device may still be doing the
	// work. Commands therefore report a timeout in their result rather than as
	// an error alone, so that the caller re-checks the device's state instead
	// of guessing.
	KindTimeout
	// KindCanceled means the caller's context was canceled.
	//
	// For a command a cancellation also leaves the outcome unknown: the
	// request was sent, and the device may still be working on it. The state
	// has to be re-checked.
	KindCanceled
	// KindUnreachable means nothing accepted the connection.
	KindUnreachable
	// KindDecode means the body was not the JSON this client expected.
	KindDecode
	// KindTooLarge means the body was over the configured size cap.
	KindTooLarge
	// KindInvalid means the request was refused locally, before anything was
	// sent: a malformed version, an empty network name, a password that does
	// not meet the device's rule. The device was never asked.
	KindInvalid
	// KindUnconfirmed means the caller did not confirm the command. The
	// device was never asked.
	KindUnconfirmed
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
	case KindUnconfirmed:
		return "unconfirmed"
	default:
		return "unknown"
	}
}

// Sentinels for errors.Is. Every *Error unwraps to the sentinel for its kind
// plus whatever underlying cause it carried, so a caller can ask
// errors.Is(err, ErrTimeout) without knowing which call produced it.
var (
	// ErrHTTP means the device answered with a non-2xx status.
	ErrHTTP = errors.New("devicectl: http error status")
	// ErrAPI means the device put an error envelope in a successful response.
	ErrAPI = errors.New("devicectl: api error envelope")
	// ErrNotFound means the device does not serve that route.
	ErrNotFound = errors.New("devicectl: route not found")
	// ErrTimeout means the request ran out of time.
	ErrTimeout = errors.New("devicectl: request timed out")
	// ErrCanceled means the caller's context was canceled.
	ErrCanceled = errors.New("devicectl: request canceled")
	// ErrUnreachable means nothing accepted the connection.
	ErrUnreachable = errors.New("devicectl: device unreachable")
	// ErrDecode means the response was not the JSON this client expected.
	ErrDecode = errors.New("devicectl: malformed response")
	// ErrTooLarge means the response was over the size cap.
	ErrTooLarge = errors.New("devicectl: response too large")
	// ErrInvalid means the request was refused locally and never sent.
	ErrInvalid = errors.New("devicectl: invalid request")
	// ErrUnconfirmed means the caller did not confirm the command.
	ErrUnconfirmed = errors.New("devicectl: command not confirmed")
)

// Error is the typed error every failing call in this package returns.
//
// Callers should match it with errors.As and use the package sentinels with
// errors.Is:
//
//	var de *devicectl.Error
//	if errors.As(err, &de) && de.Kind == devicectl.KindUnconfirmed {
//		// the caller did not confirm the command
//	}
type Error struct {
	// Op names the call that failed, for example "ApplyWiFi" or
	// "InstallPreparedFirmware".
	Op string
	// Kind classifies the failure.
	Kind Kind
	// Status is the HTTP status code, or 0 when no response arrived.
	Status int
	// Code is the device's own error code, or 0 when it sent none.
	Code int
	// Message is the device's own text, or a short local explanation. It has
	// already had the device key and every registered secret taken out of it,
	// so it is safe to log.
	Message string
	// Err is the underlying cause, if there was one.
	Err error
}

// Error implements the error interface.
func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString("devicectl: ")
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
	case KindUnconfirmed:
		return ErrUnconfirmed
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
//
// This is about a read. A command that failed is never repeated on the
// strength of this answer: see OutcomeAmbiguous.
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

// Ambiguous reports whether the outcome of a command is unknown.
//
// A timeout, a cancellation and a gateway that is restarting all leave the
// question open: the request was sent, and the device may still be doing the
// work. Such a command is settled by looking at the device's state, never by
// sending it again.
func (e *Error) Ambiguous() bool {
	switch e.Kind {
	case KindTimeout, KindCanceled, KindUnreachable:
		return true
	case KindHTTP:
		return e.Status == 502 || e.Status == 503 || e.Status == 504
	default:
		return false
	}
}

// AsError extracts a *Error from an error chain.
func AsError(err error) (*Error, bool) {
	var de *Error
	ok := errors.As(err, &de)
	return de, ok
}

// invalidError builds a local refusal: the device was never asked.
func invalidError(op, message string) *Error {
	return &Error{Op: op, Kind: KindInvalid, Message: message}
}

// unconfirmedError builds a local refusal for a command nobody confirmed.
func unconfirmedError(op, message string) *Error {
	return &Error{Op: op, Kind: KindUnconfirmed, Message: message}
}

// Outcome says what the device confirmed about a command.
type Outcome int

const (
	// OutcomeNone is the zero value: nothing was reported. A result that was
	// never filled in claims nothing.
	OutcomeNone Outcome = iota
	// OutcomeConfirmed means the device answered and accepted the action.
	OutcomeConfirmed
	// OutcomeAmbiguous means the request ran out of time. The device may or
	// may not have performed the action, so the state of the device has to be
	// re-checked before anything else is attempted.
	OutcomeAmbiguous
)

// String returns a short, stable name for the outcome.
func (o Outcome) String() string {
	switch o {
	case OutcomeConfirmed:
		return "confirmed"
	case OutcomeAmbiguous:
		return "ambiguous"
	default:
		return "none"
	}
}
