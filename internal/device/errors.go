package device

import (
	"errors"
	"fmt"
	"strings"
)

// Kind classifies why a device call failed. It is deliberately small: a caller
// that only needs "the device said no" can look at KindHTTP or KindAPI, and a
// caller that wants to retry can look at Retryable.
type Kind int

const (
	// KindUnknown is the zero value. It is never used for a real failure.
	KindUnknown Kind = iota
	// KindHTTP means the device answered with a status outside 2xx.
	KindHTTP
	// KindAPI means the device answered 2xx but put an error envelope in the
	// body. The device does this: the NPU busy code arrives as HTTP 200.
	KindAPI
	// KindBusy means the device reported its "busy" code, 150004.
	KindBusy
	// KindTimeout means the request did not finish inside its budget.
	KindTimeout
	// KindCanceled means the caller's context was canceled.
	KindCanceled
	// KindUnreachable means nothing accepted the connection.
	KindUnreachable
	// KindDecode means the body was not the JSON this client expected.
	KindDecode
	// KindTooLarge means the body was over the configured size cap.
	KindTooLarge
)

// String returns a short, stable name for the kind.
func (k Kind) String() string {
	switch k {
	case KindHTTP:
		return "http"
	case KindAPI:
		return "api"
	case KindBusy:
		return "busy"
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
	default:
		return "unknown"
	}
}

// Sentinels for errors.Is. Every *Error unwraps to the sentinel for its kind
// plus whatever underlying cause it carried, so a caller can ask
// errors.Is(err, ErrTimeout) without knowing which call produced it.
var (
	// ErrHTTP means the device answered with a non-2xx status.
	ErrHTTP = errors.New("device: http error status")
	// ErrAPI means the device put an error envelope in a successful response.
	ErrAPI = errors.New("device: api error envelope")
	// ErrBusy means the device reported that it was busy.
	ErrBusy = errors.New("device: device busy")
	// ErrTimeout means the request ran out of time.
	ErrTimeout = errors.New("device: request timed out")
	// ErrCanceled means the caller's context was canceled.
	ErrCanceled = errors.New("device: request canceled")
	// ErrUnreachable means nothing accepted the connection.
	ErrUnreachable = errors.New("device: device unreachable")
	// ErrDecode means the response was not the JSON this client expected.
	ErrDecode = errors.New("device: malformed response")
	// ErrTooLarge means the response was over the size cap.
	ErrTooLarge = errors.New("device: response too large")
)

// Error is the typed error every failing call in this package returns.
//
// Callers should match it with errors.As and use the package sentinels with
// errors.Is:
//
//	var de *device.Error
//	if errors.As(err, &de) && de.Kind == device.KindHTTP {
//		// the device answered, it just said no
//	}
type Error struct {
	// Op names the call that failed, for example "Models" or "Apps".
	Op string
	// Kind classifies the failure.
	Kind Kind
	// Status is the HTTP status code, or 0 when no response arrived.
	Status int
	// Code is the device's own error code, or 0 when it sent none.
	Code int
	// Message is the device's own text. It has already had the bearer key
	// taken out of it, so it is safe to log.
	Message string
	// Err is the underlying cause, if there was one.
	Err error
}

// Error implements the error interface.
func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString("device: ")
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
	case KindBusy:
		return ErrBusy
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
	default:
		return nil
	}
}

// Retryable reports whether trying the same call again, possibly on another
// transport, could plausibly succeed.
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
	var de *Error
	ok := errors.As(err, &de)
	return de, ok
}
