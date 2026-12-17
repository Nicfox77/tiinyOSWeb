package modelctl

import (
	"context"
	"errors"
	"net/http"
	"time"
)

type pendingOperation struct {
	result     Result
	sawLoading bool
}

// RestorePending restores durable intent before exposing a newly constructed
// client. It never sends a mutation. Missing historical loading observations
// stay unknown rather than inferring failure from absence after a restart.
func (c *Client) RestorePending(ctx context.Context, result Result) error {
	ctx, leave, err := c.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	if !validID(result.ModelID) || c.scrub(result.ModelID) != result.ModelID || c.pending != nil {
		return failure(ErrInvalid)
	}
	switch result.Action {
	case ActionLoad, ActionUnload, ActionDownload, ActionDelete:
	default:
		return failure(ErrInvalid)
	}
	result.State = StateUnknown
	c.pending = &pendingOperation{result: result}
	return ctx.Err()
}

func (c *Client) enter(ctx context.Context) (context.Context, func(), error) {
	if ctx == nil {
		return nil, nil, failure(ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, c.operationTimeout)
	select {
	case c.lane <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-c.lane
			cancel()
			return nil, nil, &Error{Kind: ErrTransport, cause: err}
		}
		return ctx, func() { <-c.lane; cancel() }, nil
	case <-ctx.Done():
		cancel()
		return nil, nil, &Error{Kind: ErrTransport, cause: ctx.Err()}
	}
}

// Load checks installation, optional chat capability and available residency
// units, then issues at most one start and waits for explicit running status.
// It never evicts another model, performs inference or polls NPU status.
func (c *Client) Load(ctx context.Context, id string, opts LoadOptions) (Result, error) {
	return c.action(ctx, ActionLoad, id, opts)
}

// Unload checks installation and residency, sends at most one stop, then waits
// for absence from both running lists. A stop reply alone is not proof.
func (c *Client) Unload(ctx context.Context, id string) (Result, error) {
	return c.action(ctx, ActionUnload, id, LoadOptions{})
}

// Delete refuses a resident model, including loading/failed/unknown instances.
// It never unloads implicitly. It waits for installed-catalog absence.
func (c *Client) Delete(ctx context.Context, id string) (Result, error) {
	return c.action(ctx, ActionDelete, id, LoadOptions{})
}

// Download accepts only a model on the verified online catalog. A successful
// reply means Accepted, not installed; call Reconcile to verify installation.
// Both Features.Download and Features.OnlineCatalog must be enabled. Progress
// support is independent and is not required to initiate a verified download.
func (c *Client) Download(ctx context.Context, id string) (Result, error) {
	return c.action(ctx, ActionDownload, id, LoadOptions{})
}

func (c *Client) action(parent context.Context, action Action, id string, opts LoadOptions) (Result, error) {
	result := Result{Action: action, ModelID: c.scrub(id), State: StateUnknown}
	if !validID(id) || c.scrub(id) != id {
		return result, failure(ErrInvalid)
	}
	ctx, leave, err := c.enter(parent)
	if err != nil {
		return result, err
	}
	defer leave()
	// Authorization runs before all device calls, even for apparent no-ops.
	// Never wrap the callback's error: it could contain credentials.
	if c.authorize == nil || c.authorize(ctx, action, id) != nil {
		return result, failure(ErrUnauthorized)
	}
	if c.pending != nil {
		return result, failure(ErrPending)
	}
	if action == ActionDelete && !c.features.Delete || action == ActionDownload && (!c.features.Download || !c.features.OnlineCatalog) {
		return result, failure(ErrUnsupported)
	}
	models, err := c.Installed(ctx)
	if err != nil {
		return result, err
	}
	model, installed := findModel(models, id)
	if action != ActionDownload && (!installed || !model.InstalledComplete()) {
		return result, failure(ErrNotInstalled)
	}
	if action == ActionDownload {
		if installed && model.InstalledComplete() {
			result.State = StateInstalled
			return result, nil
		}
		catalog, err := c.OnlineCatalog(ctx)
		if err != nil {
			return result, err
		}
		if _, exists := findModel(catalog, id); !exists {
			return result, failure(ErrUnsupported)
		}
	} else {
		running, err := c.Running(ctx)
		if err != nil {
			return result, err
		}
		switch action {
		case ActionLoad:
			if opts.RequireChat && !model.CanChat() {
				return result, failure(ErrNotChat)
			}
			if running.resident(id) {
				result.State = running.state(id)
				if result.State == StateReady {
					return result, nil
				}
				if result.State == StateFailed {
					return result, failure(ErrFailed)
				}
				// Never restart a loading or indeterminate resident instance.
				return result, failure(ErrRunning)
			}
			if err := budget(models, running, model); err != nil {
				return result, err
			}
		case ActionUnload:
			if !running.resident(id) {
				result.State = StateAbsent
				return result, nil
			}
		case ActionDelete:
			if running.resident(id) {
				return result, failure(ErrRunning)
			}
		}
	}
	method, suffix := http.MethodPost, ""
	switch action {
	case ActionLoad:
		suffix = "/start"
	case ActionUnload:
		suffix = "/stop"
	case ActionDownload:
		suffix = "/download"
	case ActionDelete:
		method = http.MethodDelete
	}
	result.Changed = true
	err = c.request(ctx, method, modelPath(id, suffix), nil)
	if err != nil {
		if errors.Is(err, ErrAmbiguous) {
			c.pending = &pendingOperation{result: result}
		}
		return result, err
	}
	result.State = StateAccepted
	c.pending = &pendingOperation{result: result}
	if action == ActionDownload {
		return result, nil
	}
	return c.wait(ctx)
}

func (c *Client) wait(ctx context.Context) (Result, error) {
	for {
		// This progress tick is deliberately restricted to an explicitly confirmed
		// load worker holding the shared device lane, never a dashboard refresh.
		if c.features.AdvanceConfirmedLoad && c.pending != nil && c.pending.result.Action == ActionLoad {
			if err := c.request(ctx, http.MethodGet, "/api/v1/models/npu/status", nil); err != nil {
				return c.pending.result, ambiguous(err)
			}
		}
		result, done, err := c.observe(ctx)
		if done {
			return result, err
		}
		if err != nil {
			// The write was already sent. A failed verification cannot safely
			// turn acceptance into a refusal or permit another mutation.
			return result, ambiguous(err)
		}
		timer := time.NewTimer(c.pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			result.State = StateUnknown
			c.pending.result = result
			return result, &Error{Kind: ErrAmbiguous, cause: ctx.Err()}
		case <-timer.C:
		}
	}
}

// Reconcile makes one bounded, read-only observation of the unresolved action.
// Ready/failed for load, installed for download, or verified absence for
// unload/delete releases the action lane. A ready observation during unload
// means the model is still resident, so the unload remains unresolved.
// An absent model after an ambiguous load is still unknown: the
// original request could start later. No timeout or absent observation clears
// that uncertainty, and there is deliberately no blind reset/retry method.
func (c *Client) Reconcile(parent context.Context) (Result, error) {
	ctx, leave, err := c.enter(parent)
	if err != nil {
		return Result{State: StateUnknown}, err
	}
	defer leave()
	if c.pending == nil {
		return Result{State: StateUnknown}, failure(ErrInvalid)
	}
	if c.features.AdvanceConfirmedLoad && c.pending != nil && c.pending.result.Action == ActionLoad && c.authorize != nil && c.authorize(ctx, ActionLoad, c.pending.result.ModelID) == nil {
		if err := c.request(ctx, http.MethodGet, "/api/v1/models/npu/status", nil); err != nil {
			return c.pending.result, ambiguous(err)
		}
	}
	result, _, err := c.observe(ctx)
	if err != nil && c.pending != nil {
		err = ambiguous(err)
	}
	return result, err
}

// Preserve safe diagnostics such as a busy code during failed verification,
// while making the unresolved earlier mutation visible through errors.Is.
func ambiguous(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		copy := *e
		copy.Ambiguous = true
		return &copy
	}
	return &Error{Kind: ErrAmbiguous}
}

func (c *Client) observe(ctx context.Context) (Result, bool, error) {
	pending := c.pending
	result := pending.result
	result.State = StateUnknown
	done := false
	if result.Action == ActionLoad || result.Action == ActionUnload {
		running, err := c.Running(ctx)
		if err != nil {
			return result, false, err
		}
		state := running.state(result.ModelID)
		if result.Action == ActionUnload {
			result.State = state
			done = state == StateAbsent
		} else {
			switch state {
			case StateReady, StateFailed:
				result.State, done = state, true
			case StateLoading:
				pending.sawLoading = true
				result.State = StateLoading
			case StateAbsent:
				if pending.sawLoading {
					result.State, done = StateFailed, true
				}
			}
		}
	} else {
		models, err := c.Installed(ctx)
		if err != nil {
			return result, false, err
		}
		model, installed := findModel(models, result.ModelID)
		if result.Action == ActionDelete && !installed {
			result.State, done = StateAbsent, true
		}
		if result.Action == ActionDownload && installed && model.InstalledComplete() {
			result.State, done = StateInstalled, true
		}
	}
	pending.result = result
	if done {
		c.pending = nil
	}
	if result.State == StateFailed {
		return result, done, failure(ErrFailed)
	}
	return result, done, nil
}
