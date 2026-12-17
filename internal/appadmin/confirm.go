package appadmin

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// The helpers in this file settle the question a timeout leaves open.
//
// A mutating call that runs out of time has told the caller nothing about
// what the device did. The device may still be working on it, and the answer
// is only ever found by looking again: has the service appeared, is it
// running, is it gone.
//
// The rule these helpers follow is that a question is never answered by
// repeating the action that made it ambiguous. An install that timed out is
// followed by a look, not by a second install; a removal that timed out is
// followed by a look, not by a second removal. A second removal of a service
// the first call is still removing can take out the wrong thing.

// ConfirmRunning waits until the device reports a service as running.
//
// A service that does not exist yet is not running, so that is not an error
// here: an install that timed out may not have created the service yet, and
// the caller is waiting for exactly that.
//
// The wait ends when the service reports running, or when the context ends.
// On the second case the last status that was seen is returned together with
// the error, so the caller can show what the device last said.
func (c *Client) ConfirmRunning(ctx context.Context, id string) (*ServiceStatus, error) {
	if err := ValidateServiceID(id); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var last *ServiceStatus
	var lastErr error
	for {
		status, err := c.Status(ctx, id)
		if err == nil {
			last = status
			if status.Running() {
				return status, nil
			}
			lastErr = nil
		} else {
			lastErr = err
			var ae *Error
			if errors.As(err, &ae) && ae.Kind != KindNotFound {
				return last, err
			}
		}

		if err := c.wait(ctx); err != nil {
			if lastErr != nil {
				return last, lastErr
			}
			return last, &Error{
				Op:      "ConfirmRunning",
				Kind:    KindTimeout,
				Message: fmt.Sprintf("the service %q did not report running before the wait ended", id),
				Err:     err,
			}
		}
	}
}

// ConfirmAbsent waits until the device no longer knows a service.
//
// This settles a removal that timed out. A service that is still there means
// the removal has not happened yet, which is not an error: the caller is
// waiting for it.
//
// The wait ends when the device answers 404, or when the context ends. On the
// second case the answer is false, with the error that ended the wait.
func (c *Client) ConfirmAbsent(ctx context.Context, id string) (bool, error) {
	if err := ValidateServiceID(id); err != nil {
		return false, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	for {
		_, err := c.Get(ctx, id)
		if err == nil {
			// Still there.
		} else {
			var ae *Error
			if errors.As(err, &ae) && ae.Kind == KindNotFound {
				return true, nil
			}
			return false, err
		}

		if err := c.wait(ctx); err != nil {
			return false, err
		}
	}
}

// ConfirmInstalled waits until the device knows a service.
//
// This settles an install that timed out. A service that is not there yet
// means the install has not landed, which is not an error.
//
// The wait ends when the device answers with the service, or when the context
// ends.
func (c *Client) ConfirmInstalled(ctx context.Context, id string) (*ServiceDetail, error) {
	if err := ValidateServiceID(id); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	for {
		detail, err := c.Get(ctx, id)
		if err == nil {
			return detail, nil
		}
		var ae *Error
		if !errors.As(err, &ae) || ae.Kind != KindNotFound {
			return nil, err
		}

		if err := c.wait(ctx); err != nil {
			return nil, &Error{
				Op:      "ConfirmInstalled",
				Kind:    KindTimeout,
				Message: fmt.Sprintf("the service %q did not appear before the wait ended", id),
				Err:     err,
			}
		}
	}
}

// wait sleeps for one poll interval, or until the context ends.
//
// The context is the caller's deadline, so a caller that wants a shorter or
// a longer wait says so with its own context.
//
// The interval is never zero, because a wait with no pause is a busy loop
// against the device.
func (c *Client) wait(ctx context.Context) error {
	interval := c.pollInterval
	if interval <= 0 {
		interval = time.Millisecond
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
