package modelctl

import (
	"errors"
	"fmt"
)

var (
	ErrNoActive      = errors.New("modelctl: no active chat generation was interrupted")
	ErrInvalid       = errors.New("modelctl: invalid input")
	ErrUnauthorized  = errors.New("modelctl: authenticated confirmation required")
	ErrUnsupported   = errors.New("modelctl: capability not verified")
	ErrNotInstalled  = errors.New("modelctl: model is not fully installed")
	ErrNotChat       = errors.New("modelctl: model cannot chat")
	ErrBudget        = errors.New("modelctl: insufficient NPU residency budget")
	ErrBudgetUnknown = errors.New("modelctl: NPU residency budget is unknown")
	ErrRunning       = errors.New("modelctl: model is resident; unload before deleting")
	ErrBusy          = errors.New("modelctl: device is busy")
	ErrHTTP          = errors.New("modelctl: HTTP refusal")
	ErrAPI           = errors.New("modelctl: device refusal")
	ErrResponse      = errors.New("modelctl: invalid or incomplete response")
	ErrTooLarge      = errors.New("modelctl: response exceeds size limit")
	ErrTransport     = errors.New("modelctl: transport failure")
	ErrFailed        = errors.New("modelctl: model load failed")
	ErrAmbiguous     = errors.New("modelctl: outcome unknown; reconcile before another action")
	ErrPending       = errors.New("modelctl: an unresolved action blocks further mutations")
)

// Error exposes safe classifications and numeric device codes only. Remote text,
// response bodies and transport/authorization errors are deliberately omitted:
// they may contain keys, passwords, URLs or arbitrary reflected credentials.
// Unwrap exposes only package sentinels and standard context errors.
type Error struct {
	Kind      error
	Status    int
	Code      int
	Ambiguous bool
	cause     error
}

func (e *Error) Error() string {
	s := e.Kind.Error()
	if e.Status != 0 {
		s += fmt.Sprintf(" (HTTP %d)", e.Status)
	}
	if e.Code != 0 {
		s += fmt.Sprintf(" (code %d)", e.Code)
	}
	if e.Ambiguous {
		s += "; " + ErrAmbiguous.Error()
	}
	return s
}

func (e *Error) Unwrap() []error {
	out := []error{e.Kind}
	if e.Ambiguous {
		out = append(out, ErrAmbiguous)
	}
	if e.cause != nil {
		out = append(out, e.cause)
	}
	return out
}

func failure(kind error) *Error { return &Error{Kind: kind} }
