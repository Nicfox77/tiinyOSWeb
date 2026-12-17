package appadmin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The device's app manager answers on the management port behind its own
// virtual host.
//
// The host is not optional: the management port also serves the device's own
// management interface, so a request without the Host header is answered by
// the wrong service.
const (
	// AppsVirtualHost addresses the device's Docker app-management API.
	AppsVirtualHost = "agent-services.api.tiiny"

	// DefaultBaseURL is the device-local address of the app manager.
	//
	// The console runs on the device itself, so the app manager is on the
	// device's loopback interface.
	DefaultBaseURL = "http://127.0.0.1:80"

	// apiRoot is the root of the app-management API.
	apiRoot = "/api/services"
)

// Defaults for Config.
const (
	// DefaultTimeout bounds one read.
	DefaultTimeout = 30 * time.Second
	// DefaultMutationTimeout bounds one install, stop or removal.
	DefaultMutationTimeout = 60 * time.Second
	// DefaultStartTimeout bounds one start.
	//
	// The device's start route waits for the container to report a runtime
	// state before it answers, so a container that comes up and then
	// crash-loops holds the connection. The budget is longer than the others
	// for that reason, and a start that still runs out of time is reported
	// as ambiguous rather than as a failure.
	DefaultStartTimeout = 120 * time.Second
	// DefaultMaxBodyBytes caps how much of a response this client reads.
	DefaultMaxBodyBytes = 1 << 20
	// DefaultPollInterval is how long the confirm helpers wait between two
	// readings.
	DefaultPollInterval = 2 * time.Second
	// defaultUserAgent identifies this client to the device.
	defaultUserAgent = "pocket-console-appadmin/1"
)

// Config describes the device's app manager.
//
// The zero value is not usable: BaseURL is required, and everything else has
// a sensible default.
type Config struct {
	// BaseURL is the address of the app manager. Defaults to
	// DefaultBaseURL.
	BaseURL string
	// VirtualHost is the Host header the app manager is addressed with.
	// Defaults to AppsVirtualHost.
	VirtualHost string
	// Key is the device's bearer key. It is sent as
	// "Authorization: Bearer <key>", it is held in memory only, and it is
	// never written into an error message.
	//
	// See Authenticate for how a key is obtained from the device.
	KeyProvider func() (string, error)
	Key         string
	// Timeout bounds one read. Defaults to DefaultTimeout.
	Timeout time.Duration
	// MutationTimeout bounds one install, stop or removal. Defaults to
	// DefaultMutationTimeout.
	MutationTimeout time.Duration
	// StartTimeout bounds one start. Defaults to DefaultStartTimeout.
	StartTimeout time.Duration
	// MaxBodyBytes caps a response body. Defaults to DefaultMaxBodyBytes.
	//
	// The cap is lower than the read-only client's, because the answers
	// here carry compose files and the write calls are worth bounding more
	// tightly.
	MaxBodyBytes int64
	// PollInterval is how long the confirm helpers wait between two
	// readings. Defaults to DefaultPollInterval.
	PollInterval time.Duration
	// UserAgent is the User-Agent header value. Defaults to a name that
	// identifies this client.
	UserAgent string
	// HTTPClient is the client used for every request.
	//
	// A nil value means a fresh http.Client with no timeout of its own; the
	// per-request context is what bounds the call, so injecting a client
	// with its own Timeout is optional rather than required. Injecting one
	// is how a test answers every request with an httptest server.
	HTTPClient *http.Client
}

// Client manages the Docker apps of one device.
//
// It is safe for concurrent use.
type Client struct {
	keyProvider func() (string, error)
	httpClient  *http.Client

	baseURL     string
	virtualHost string
	key         string

	timeout         time.Duration
	mutationTimeout time.Duration
	startTimeout    time.Duration
	maxBody         int64
	pollInterval    time.Duration
	userAgent       string

	// mu guards secrets and reservedOverride.
	mu               sync.Mutex
	secrets          map[string]struct{}
	reservedOverride reservedOverride
}

// New builds a client for one device's app manager.
func New(cfg Config) (*Client, error) {
	base, err := normalizeBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}

	virtualHost := strings.TrimSpace(cfg.VirtualHost)
	if virtualHost == "" {
		virtualHost = AppsVirtualHost
	}

	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	mutationTimeout := cfg.MutationTimeout
	if mutationTimeout == 0 {
		mutationTimeout = DefaultMutationTimeout
	}
	startTimeout := cfg.StartTimeout
	if startTimeout == 0 {
		startTimeout = DefaultStartTimeout
	}
	// A negative budget is refused rather than treated as no budget. A
	// caller that computes a deadline by subtraction can land on a negative
	// number, and a negative budget would remove the bound altogether.
	if timeout < 0 || mutationTimeout < 0 || startTimeout < 0 {
		return nil, errors.New("appadmin: a request budget cannot be negative")
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody == 0 {
		maxBody = DefaultMaxBodyBytes
	}
	if maxBody < 0 {
		return nil, errors.New("appadmin: Config.MaxBodyBytes cannot be negative")
	}
	if maxBody >= math.MaxInt64 {
		// The cap is read with a sentinel one byte over it, so a cap at the
		// top of the range would wrap the counter and read nothing at all.
		return nil, errors.New("appadmin: Config.MaxBodyBytes is too large")
	}
	pollInterval := cfg.PollInterval
	if pollInterval == 0 {
		pollInterval = DefaultPollInterval
	}
	if pollInterval < 0 {
		return nil, errors.New("appadmin: Config.PollInterval cannot be negative")
	}

	userAgent := strings.TrimSpace(cfg.UserAgent)
	if userAgent == "" {
		userAgent = defaultUserAgent
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}

	return &Client{
		httpClient:  httpClient,
		baseURL:     base,
		virtualHost: virtualHost,
		key:         cfg.Key, keyProvider: cfg.KeyProvider,
		timeout:          timeout,
		mutationTimeout:  mutationTimeout,
		startTimeout:     startTimeout,
		maxBody:          maxBody,
		pollInterval:     pollInterval,
		userAgent:        userAgent,
		secrets:          map[string]struct{}{},
		reservedOverride: reservedOverride{},
	}, nil
}

// normalizeBaseURL checks the address of the app manager.
func normalizeBaseURL(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		text = DefaultBaseURL
	}
	parsed, err := url.Parse(text)
	if err != nil {
		return "", fmt.Errorf("appadmin: Config.BaseURL is not an address: %w", err)
	}
	switch parsed.Scheme {
	case "http", "https":
	default:
		return "", fmt.Errorf("appadmin: unsupported base URL scheme %q", parsed.Scheme)
	}
	if parsed.Host == "" {
		return "", errors.New("appadmin: Config.BaseURL needs a host")
	}
	return strings.TrimRight(text, "/"), nil
}

// BaseURL is the address the app manager is called at, for display.
func (c *Client) BaseURL() string {
	return c.baseURL
}

// VirtualHost is the Host header the app manager is called with, for display.
func (c *Client) VirtualHost() string {
	return c.virtualHost
}

// List returns every registered service.
//
// This is a read: it starts nothing and changes nothing.
func (c *Client) List(ctx context.Context) ([]Service, error) {
	raw, err := c.do(ctx, "List", http.MethodGet, "", nil, c.timeout, false)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	var services ServiceList
	if err := json.Unmarshal(raw, &services); err != nil {
		return nil, c.decodeError("List", raw, err)
	}
	return services, nil
}

// Get returns one service, including the compose file it was created from.
//
// The compose file can carry the app's own credentials, so the returned value
// is secret bearing: never log it and never send it to a browser.
func (c *Client) Get(ctx context.Context, id string) (*ServiceDetail, error) {
	if err := ValidateServiceID(id); err != nil {
		return nil, err
	}
	raw, err := c.do(ctx, "Get", http.MethodGet, "/"+id, nil, c.timeout, false)
	if err != nil {
		return nil, err
	}
	out := &ServiceDetail{}
	if len(bytes.TrimSpace(raw)) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return nil, c.decodeError("Get", raw, err)
	}
	return out, nil
}

// Status returns the runtime status of one service.
//
// The device's status answer carries fields this client does not model, so
// the whole answer is kept: see ServiceStatus.Raw.
func (c *Client) Status(ctx context.Context, id string) (*ServiceStatus, error) {
	if err := ValidateServiceID(id); err != nil {
		return nil, err
	}
	raw, err := c.do(ctx, "Status", http.MethodGet, "/"+id+"/status", nil, c.timeout, false)
	if err != nil {
		return nil, err
	}
	out := &ServiceStatus{}
	if len(bytes.TrimSpace(raw)) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return nil, c.decodeError("Status", raw, err)
	}
	return out, nil
}

// ResourceUsage returns the per-service CPU and memory snapshot.
//
// The snapshot is allowed to be incomplete: a service that is not running has
// no row, so a missing row means "no numbers", never "no such service".
func (c *Client) ResourceUsage(ctx context.Context) ([]ResourceUsage, error) {
	raw, err := c.do(ctx, "ResourceUsage", http.MethodGet, "/resource-usage", nil, c.timeout, false)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	var usage UsageList
	if err := json.Unmarshal(raw, &usage); err != nil {
		return nil, c.decodeError("ResourceUsage", raw, err)
	}
	return usage, nil
}

// Summary returns one compact row per service, with its usage merged in.
//
// A failed usage snapshot means no numbers, not no services, so the rows are
// still produced.
func (c *Client) Summary(ctx context.Context) ([]ServiceSummary, error) {
	services, err := c.List(ctx)
	if err != nil {
		return nil, err
	}
	usage, err := c.ResourceUsage(ctx)
	if err != nil {
		usage = nil
	}
	return mergeSummary(services, usage), nil
}

// mergeSummary merges the service list with the resource-usage snapshot.
func mergeSummary(services []Service, usage []ResourceUsage) []ServiceSummary {
	byID := make(map[string]ResourceUsage, len(usage))
	for _, row := range usage {
		if row.ServiceID != "" {
			byID[row.ServiceID] = row
		}
	}
	rows := make([]ServiceSummary, 0, len(services))
	for _, service := range services {
		numbers, ok := byID[service.ID]
		if !ok {
			numbers = ResourceUsage{}
		}
		name := service.Name
		if name == "" {
			name = service.ID
		}
		status := service.Status
		if status == "" {
			status = numbers.Status
		}
		if status == "" {
			status = "unknown"
		}
		rows = append(rows, ServiceSummary{
			ID:               service.ID,
			Name:             name,
			Status:           status,
			Description:      service.Description,
			MemoryBytes:      numbers.TotalMemoryUsageBytes,
			MemoryLimitBytes: numbers.TotalMemoryLimitBytes,
			CPUPercent:       numbers.TotalCPUPercent,
			Reserved:         IsReservedServiceID(service.ID),
		})
	}
	return rows
}

// Start asks the device to start a service.
//
// The device's start route waits for the container to report a runtime state,
// so a container that comes up and then crash-loops leaves this call waiting
// on a reply that will never carry anything useful. The container may still
// be running fine, so a timeout is not reported as a failure: the result
// comes back with OutcomeAmbiguous and the caller re-checks the status.
func (c *Client) Start(ctx context.Context, id string) (*ActionResult, error) {
	if err := ValidateServiceID(id); err != nil {
		return nil, err
	}
	return c.lifecycle(ctx, "Start", id, "start", c.startTimeout)
}

// Stop asks the device to stop a service.
//
// Stopping a protected core service is refused here, before anything is sent.
func (c *Client) Stop(ctx context.Context, id string) (*ActionResult, error) {
	if err := ValidateServiceID(id); err != nil {
		return nil, err
	}
	if err := c.checkDestructive("Stop", "stopped", id); err != nil {
		return nil, err
	}
	return c.lifecycle(ctx, "Stop", id, "stop", c.mutationTimeout)
}

// Remove removes a service and its containers from the device.
//
// Removing a protected core service is refused here, before anything is sent.
func (c *Client) Remove(ctx context.Context, id string) (*ActionResult, error) {
	if err := ValidateServiceID(id); err != nil {
		return nil, err
	}
	if err := c.checkDestructive("Remove", "removed", id); err != nil {
		return nil, err
	}
	raw, err := c.do(ctx, "Remove", http.MethodDelete, "/"+id, nil, c.mutationTimeout, true)
	if err != nil {
		return mutateResult("Remove", id, err)
	}
	result := &ActionResult{ServiceID: id, Action: "remove", Outcome: OutcomeConfirmed}
	c.applyActionPayload(result, raw)
	return result, nil
}

// Install registers one catalog app as a service on the device.
//
// The compose file is built here from the catalog, so no arbitrary YAML
// document can reach the device through this call. The service is created
// but not started unless the request asks for it.
//
// An install that runs out of time comes back with OutcomeAmbiguous: the
// device may still be creating the service. ConfirmInstalled settles that
// question before anything else is attempted.
func (c *Client) Install(ctx context.Context, req InstallRequest) (*InstallResult, error) {
	const op = "Install"

	app, ok := LookupApp(req.AppID)
	if !ok {
		return nil, invalidError(op, fmt.Sprintf(
			"there is no installable app called %q; the catalog has %s",
			req.AppID, strings.Join(catalogIDs(), ", ")))
	}

	serviceID := strings.TrimSpace(req.ServiceID)
	if serviceID == "" {
		serviceID = app.ID
	}
	if err := ValidateServiceID(serviceID); err != nil {
		return nil, invalidError(op, "the service id is not one the device accepts")
	}
	// Installing over a core service would replace it, which is as
	// destructive as removing it.
	if err := c.checkDestructive("Install", "replaced by an install", serviceID); err != nil {
		return nil, err
	}

	compose, err := BuildCompose(app.ID, BuildOptions{
		CredentialFile: req.CredentialFile,
		Port:           req.Port,
		ServiceID:      serviceID,
		Credentials:    req.Credentials,
		DataRoot:       req.DataRoot,
		GatewayBaseURL: req.GatewayBaseURL,
	})
	if err != nil {
		return nil, err
	}

	// The app's own credentials go into the compose file, so the device
	// stores them. Remember their values so that any device text quoting the
	// request has them taken out before it reaches the caller.
	c.rememberSecrets(req.Credentials)

	body := map[string]any{
		"id":           serviceID,
		"name":         app.Name,
		"description":  app.Summary,
		"compose_file": compose,
	}
	raw, err := c.do(ctx, op, http.MethodPost, "", body, c.mutationTimeout, true)
	if err != nil {
		var ae *Error
		if errors.As(err, &ae) && ae.Kind == KindCanceled {
			// The caller gave up. The device may still be creating the
			// service, so the outcome is unknown, and the cancellation is
			// returned as well.
			return &InstallResult{
				ServiceID: serviceID,
				AppID:     app.ID,
				Outcome:   OutcomeAmbiguous,
				Status:    "unknown",
				Message: "The install was canceled. The device may still be creating " +
					"the service; check its status before installing it again.",
			}, err
		}
		if isAmbiguous(err) {
			return &InstallResult{
				ServiceID: serviceID,
				AppID:     app.ID,
				Outcome:   OutcomeAmbiguous,
				Status:    "unknown",
				Message: "The install request timed out. The device may still be " +
					"creating the service; check its status before installing it again.",
			}, nil
		}
		return nil, err
	}

	result := &InstallResult{ServiceID: serviceID, AppID: app.ID, Outcome: OutcomeConfirmed}
	c.applyActionPayloadTo(result, raw)

	if req.Start {
		started, err := c.Start(ctx, serviceID)
		if err != nil {
			// The service was created. A start that failed for a reason
			// other than a timeout is worth reporting, but the creation
			// itself succeeded.
			result.Message = "The service was created, but it could not be started: " + err.Error()
			return result, err
		}
		result.StartOutcome = started.Outcome
		result.Started = started.Outcome == OutcomeConfirmed
		if started.Status != "" {
			result.Status = started.Status
		}
		if started.Message != "" && result.Message == "" {
			result.Message = started.Message
		}
	}
	return result, nil
}

// lifecycle makes a start or a stop call.
//
// The lifecycle routes live under the service: /api/services/{id}/start and
// /api/services/{id}/stop.
func (c *Client) lifecycle(ctx context.Context, op, id, action string, budget time.Duration) (*ActionResult, error) {
	raw, err := c.do(ctx, op, http.MethodPost, "/"+id+"/"+action, map[string]any{}, budget, true)
	if err != nil {
		return mutateResult(op, id, err)
	}
	result := &ActionResult{ServiceID: id, Action: strings.ToLower(op), Outcome: OutcomeConfirmed}
	c.applyActionPayload(result, raw)
	return result, nil
}

// ambiguousResult is the result of a mutating call that ran out of time.
func ambiguousResult(op, id string) *ActionResult {
	action := strings.ToLower(op)
	message := "The " + action + " request timed out. The device may still be working on " +
		"it; check the service's status before trying again."
	if op == "Start" {
		message = "The start request timed out. The container may still be starting or " +
			"crash-looping; check its status before starting it again."
	}
	return &ActionResult{
		ServiceID: id,
		Action:    action,
		Outcome:   OutcomeAmbiguous,
		Status:    "unknown",
		Message:   message,
	}
}

// applyActionPayload reads the fields the device answers a lifecycle call
// with: status and message.
//
// A refusal in the body is handled before this point, by checkEnvelope, so
// an answer that reaches here is an acceptance.
func (c *Client) applyActionPayload(result *ActionResult, raw []byte) {
	var payload struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return
	}
	if payload.Status != "" {
		result.Status = payload.Status
	}
	if payload.Message != "" {
		result.Message = c.redact(truncateText(payload.Message, 400))
	}
}

// applyActionPayloadTo reads the same fields into an install result.
func (c *Client) applyActionPayloadTo(result *InstallResult, raw []byte) {
	var payload struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return
	}
	if payload.Status != "" {
		result.Status = payload.Status
	}
	if payload.Message != "" {
		result.Message = c.redact(truncateText(payload.Message, 400))
	}
}

// isAmbiguous reports whether a failure leaves the outcome of a mutating
// call unknown.
//
// A timeout qualifies, and so does a cancellation: in both cases the request
// was sent, and the device may still be working on it. Every other failure
// is a refusal the device made on purpose, and a refusal has an answer.
func isAmbiguous(err error) bool {
	var ae *Error
	if !errors.As(err, &ae) {
		return false
	}
	return ae.Kind == KindTimeout || ae.Kind == KindCanceled
}

// mutateResult turns a failure of a mutating call into a result.
//
// A timeout means the device did not answer in time. The outcome is unknown,
// so the call is reported as ambiguous rather than as a failure.
//
// A cancellation means the caller gave up. The outcome is just as unknown,
// because the request was sent, but the cancellation is returned as well so
// that the caller knows its own context ended.
func mutateResult(op, id string, err error) (*ActionResult, error) {
	var ae *Error
	if errors.As(err, &ae) && ae.Kind == KindCanceled {
		return ambiguousResult(op, id), err
	}
	if isAmbiguous(err) {
		return ambiguousResult(op, id), nil
	}
	return nil, err
}

// do makes one call and returns the raw body.
//
// The body is read with a cap, so a device that answers with an endless body
// cannot exhaust the host's memory.
func (c *Client) do(ctx context.Context, op, method, path string, body any, budget time.Duration, mutating bool) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	actx := ctx
	cancel := func() {}
	if budget > 0 {
		actx, cancel = context.WithTimeout(ctx, budget)
	}
	defer cancel()

	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, &Error{Op: op, Kind: KindInvalid, Message: "the request could not be encoded", Err: err}
		}
		payload = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(actx, method, c.baseURL+apiRoot+path, payload)
	if err != nil {
		return nil, &Error{Op: op, Kind: KindUnreachable, Message: "the request could not be built", Err: err}
	}
	// net/http ignores a "Host" header and sends req.Host instead, so a
	// virtual host has to be set there to take effect.
	req.Host = c.virtualHost
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	key := c.key
	if c.keyProvider != nil {
		var e error
		key, e = c.keyProvider()
		if e != nil || key == "" || strings.ContainsAny(key, "\r\n") {
			return nil, invalidError(op, "the private device credential is unavailable")
		}
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, c.transportError(op, ctx, err)
	}
	defer resp.Body.Close()

	raw, err := c.readBody(op, resp)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, c.httpError(op, resp.StatusCode, raw)
	}

	if err := c.checkEnvelope(op, raw, mutating); err != nil {
		return nil, err
	}
	return raw, nil
}

// readBody reads a response body, refusing to read more than the cap.
func (c *Client) readBody(op string, resp *http.Response) ([]byte, error) {
	if resp.ContentLength > c.maxBody {
		return nil, &Error{
			Op:      op,
			Kind:    KindTooLarge,
			Status:  resp.StatusCode,
			Message: fmt.Sprintf("the device sent %d bytes, over the %d byte limit", resp.ContentLength, c.maxBody),
		}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBody+1))
	if err != nil {
		return nil, &Error{
			Op:      op,
			Kind:    KindDecode,
			Status:  resp.StatusCode,
			Message: "the response body could not be read",
			Err:     err,
		}
	}
	if int64(len(raw)) > c.maxBody {
		return nil, &Error{
			Op:      op,
			Kind:    KindTooLarge,
			Status:  resp.StatusCode,
			Message: fmt.Sprintf("the device sent more than the %d byte limit", c.maxBody),
		}
	}
	return raw, nil
}

// httpError turns a non-2xx answer into a typed error, keeping the device's
// own text when there is any.
func (c *Client) httpError(op string, status int, raw []byte) *Error {
	e := &Error{Op: op, Kind: KindHTTP, Status: status}
	switch status {
	case http.StatusNotFound:
		e.Kind = KindNotFound
	case http.StatusConflict:
		e.Kind = KindConflict
	}
	// A 422 is the device's answer to a body it does not accept. This client
	// checks identifiers itself, so seeing one means the device and this
	// client disagree about the rule; it stays an http error, because the
	// device did answer and did the refusing.
	if message := c.detailOf(raw); message != "" {
		e.Message = message
	} else {
		e.Message = http.StatusText(status)
	}
	return e
}

// detailOf reads the device's own error text out of a body.
//
// The app manager reports errors as JSON with a "detail" field. A body that
// is not JSON, or that has no text, falls back to a short form of the body
// itself, with every secret taken out of it.
func (c *Client) detailOf(raw []byte) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	if trimmed[0] == '{' {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &fields); err == nil {
			for _, name := range []string{"detail", "message", "msg", "error"} {
				text, ok := fields[name]
				if !ok {
					continue
				}
				var value string
				if err := json.Unmarshal(text, &value); err == nil && value != "" {
					return c.redact(truncateText(value, 400))
				}
			}
		}
	}
	return c.redact(truncateText(string(trimmed), 400))
}

// checkEnvelope looks for a refusal inside a successful response.
//
// The device puts an error in the body of a successful response on some
// routes. A body that says success is false is a refusal, whatever the
// status line said.
func (c *Client) checkEnvelope(op string, raw []byte, mutating bool) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil
	}

	message := c.detailOf(trimmed)

	if rawSuccess, ok := fields["success"]; ok {
		var success bool
		if err := json.Unmarshal(rawSuccess, &success); err == nil && !success {
			return &Error{Op: op, Kind: KindAPI, Status: http.StatusOK, Message: message}
		}
	}

	// A numeric code is only an error on a mutating route, and only when it
	// stands on its own. The device's error envelope carries a code and a
	// message; a lifecycle answer carries the runtime state, and a code
	// next to that state is not a refusal.
	if mutating {
		if _, hasState := fields["status"]; !hasState {
			if rawCode, ok := fields["code"]; ok {
				if code, ok := intOf(rawCode); ok && code != 0 {
					return &Error{Op: op, Kind: KindAPI, Status: http.StatusOK, Code: code, Message: message}
				}
			}
		}
	}
	return nil
}

// transportError classifies a failure that happened before a response
// arrived.
func (c *Client) transportError(op string, parent context.Context, err error) *Error {
	// The caller's own context wins: a canceled or expired caller context is
	// not the device's fault and must not look like a device timeout.
	if parentErr := parent.Err(); parentErr != nil {
		if errors.Is(parentErr, context.Canceled) {
			return &Error{Op: op, Kind: KindCanceled, Message: "the request was canceled", Err: parentErr}
		}
		return &Error{Op: op, Kind: KindTimeout, Message: "the request deadline passed", Err: parentErr}
	}
	if errors.Is(err, context.Canceled) {
		return &Error{Op: op, Kind: KindCanceled, Message: "the request was canceled", Err: err}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &Error{Op: op, Kind: KindTimeout, Message: "the request ran out of time", Err: err}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &Error{Op: op, Kind: KindTimeout, Message: "the request ran out of time", Err: err}
	}
	return &Error{Op: op, Kind: KindUnreachable, Message: c.redact(truncateText(err.Error(), 200)), Err: err}
}

// decodeError builds the error for a body that was not the expected JSON.
func (c *Client) decodeError(op string, raw []byte, err error) *Error {
	return &Error{
		Op:   op,
		Kind: KindDecode,
		Message: "the device sent a body this client cannot read: " +
			c.redact(truncateText(string(bytes.TrimSpace(raw)), 160)),
		Err: err,
	}
}

// redact takes the bearer key and every registered secret out of a piece of
// text.
//
// The device quotes the request that produced an error, and that request
// carries the key, so device text is not safe to log until the key is gone.
// The app's own credentials are registered for the same reason: the device
// keeps the compose record and can quote it back.
func (c *Client) redact(text string) string {
	if c.keyProvider != nil {
		if key, e := c.keyProvider(); e == nil && key != "" {
			text = strings.ReplaceAll(text, key, "[redacted]")
		}
	}
	if text == "" {
		return text
	}
	text = Redact(c.key, text)
	c.mu.Lock()
	defer c.mu.Unlock()
	for secret := range c.secrets {
		text = strings.ReplaceAll(text, secret, "[redacted]")
	}
	return text
}

// rememberSecrets registers values that must never appear in a message.
//
// The device keeps the compose record and can quote it back, so an app's own
// credential has to be taken out of any device text the same way the bearer
// key is.
//
// The registered values are kept for the lifetime of the client and are never
// removed: an installed app's credential stays a secret for as long as the
// client can talk to the device about it, and the set only grows, so a
// credential from an earlier install is still redacted.
//
// A value shorter than four characters is not registered. Redacting a very
// short string would replace it everywhere, in every unrelated word, and make
// every message unreadable. The catalog refuses a credential that short, so
// the rule never applies to a real one.
func (c *Client) rememberSecrets(values map[string]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, value := range values {
		if len(value) >= 4 {
			c.secrets[value] = struct{}{}
		}
	}
}

// Redact takes a secret out of a piece of text.
//
// It is exported so that a caller that holds the device key can scrub a
// message before logging it. The key never has to be logged to begin with,
// but a device error can quote a request that carried it.
func Redact(secret, text string) string {
	if secret == "" || text == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "[redacted]")
}

// truncateText shortens a body for an error message.
func truncateText(text string, limit int) string {
	trimmed := strings.TrimSpace(text)
	if len(trimmed) <= limit {
		return trimmed
	}
	return trimmed[:limit] + "..."
}

// intOf reads an integer out of a raw JSON value, accepting a number or a
// numeric string.
func intOf(raw json.RawMessage) (int, bool) {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return 0, false
	}
	if strings.HasPrefix(text, `"`) {
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return 0, false
		}
		text = strings.TrimSpace(value)
	}
	if text == "" {
		return 0, false
	}
	if number, err := strconv.Atoi(text); err == nil {
		return number, true
	}
	return 0, false
}
