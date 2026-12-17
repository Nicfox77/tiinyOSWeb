package devicectl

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

// The virtual hosts the device's services answer to on the management port.
//
// The Host header is load-bearing rather than decorative: port 80 also serves
// the device's own management interface, so a request without the right header
// is answered by the wrong service.
const (
	// WiFiVirtualHost addresses the device's Wi-Fi service.
	WiFiVirtualHost = "wifi.api.tiiny"
	// AccountVirtualHost addresses the device's local account service.
	AccountVirtualHost = "auth.api.tiiny.local"
	// FirmwareVirtualHost addresses the device's firmware update service.
	FirmwareVirtualHost = "hardware-upgrade.api.tiiny"
)

// The routes this client calls.
//
// Every one of them was read off the reference client. A route that the
// reference does not call is not called here either: an endpoint that was
// guessed would be a guess about what the device would do with it.
const (
	pathDeviceInfo     = "/api/v1/sys/device_info"
	pathSystemStatus   = "/api/v1/sys/status"
	pathWiFiStatus     = "/api/v1/sys/wifi/connection_status"
	pathWiFiList       = "/api/v1/sys/wifi/wifi_list"
	pathWiFiSwitch     = "/api/v1/sys/wifi/connection_switch"
	pathWiFiConnect    = "/api/v1/sys/wifi/wifi_connect"
	pathWiFiDisconnect = "/api/v1/sys/wifi/wifi_disconnect"
	pathAccountConnect = "/api/v1/connect"
	pathAccountInfo    = "/api/v1/account/set_local_account_info"
	pathAccountCheck   = "/api/v1/account/check_main_password"
	pathAccountChange  = "/api/v1/account/change_password"
	pathUpgradeCheck   = "/api/upgrade/check"
	pathUpgradeStatus  = "/api/upgrade/status/v2"
	pathUpgradeClear   = "/api/upgrade/clear_cache"
	pathUpgradePrepare = "/api/upgrade/download_and_ota_prepare"
	pathUpgradeResume  = "/api/upgrade/resume_prepare"
	pathUpgradeTo      = "/api/upgrade/upgrade_to"
	pathUpgradeLogs    = "/api/web/logs"
)

// Defaults for Config.
const (
	// DefaultBaseURL is the device's own management address.
	//
	// The console runs on the device, so the address is its loopback
	// interface.
	DefaultBaseURL = "http://127.0.0.1:80"
	// DefaultFirmwarePort is the port the firmware update service answers on.
	//
	// The reference client uses port 80 with the virtual host, and notes
	// that the documented upgrade.api.tiiny:5555 refuses connections.
	DefaultFirmwarePort = 80
	// DefaultTimeout bounds one read.
	DefaultTimeout = 30 * time.Second
	// DefaultMutationTimeout bounds one command.
	DefaultMutationTimeout = 60 * time.Second
	// DefaultMonitorTimeout bounds one firmware monitor.
	DefaultMonitorTimeout = 2 * time.Hour
	// DefaultMaxBodyBytes caps how much of a response this client reads.
	DefaultMaxBodyBytes = 4 << 20
	// DefaultPollInterval is how long the firmware monitor waits between two
	// readings.
	DefaultPollInterval = 2 * time.Second
	// DefaultPrepareGrace is how long a monitor tolerates the stale failure
	// a preparation leaves behind.
	//
	// A preparation starts asynchronously and can briefly report the
	// previous failure before its worker resets the state, so a failure that
	// arrives right after a preparation is not yet the truth.
	DefaultPrepareGrace = 15 * time.Second
	// defaultUserAgent identifies this client to the device.
	defaultUserAgent = "pocket-console-devicectl/1"
)

// Config describes the device's settings, Wi-Fi and firmware services.
//
// The zero value is not usable: BaseURL is required, and everything else has
// a sensible default.
type Config struct {
	// BaseURL is the device's management address. Defaults to
	// DefaultBaseURL.
	BaseURL string
	// FallbackURLs are other addresses the same device answers on.
	//
	// A read that fails in a way that means nothing answered is tried on the
	// next address, because a read changes nothing. A command is never sent
	// to a second address: the device may still be doing the work the first
	// call asked for.
	FallbackURLs []string
	// FirmwarePort is the port the firmware update service answers on.
	// Defaults to DefaultFirmwarePort.
	FirmwarePort int
	// Key is the device's bearer key. It is sent as
	// "Authorization: Bearer <key>", it is held in memory only, and it is
	// never written into an error message.
	KeyProvider func() (string, error)
	Key         string
	// Timeout bounds one read. Defaults to DefaultTimeout.
	Timeout time.Duration
	// MutationTimeout bounds one command. Defaults to
	// DefaultMutationTimeout.
	MutationTimeout time.Duration
	// MonitorTimeout bounds one firmware monitor. Defaults to
	// DefaultMonitorTimeout.
	//
	// The monitor also stops when the caller's context ends, so a caller
	// that wants a shorter watch says so with its own context.
	MonitorTimeout time.Duration
	// MaxBodyBytes caps a response body. Defaults to DefaultMaxBodyBytes.
	MaxBodyBytes int64
	// PollInterval is how long the firmware monitor waits between two
	// readings. Defaults to DefaultPollInterval.
	PollInterval time.Duration
	// PrepareGrace is how long a monitor tolerates the stale failure a
	// preparation leaves behind. Defaults to DefaultPrepareGrace.
	PrepareGrace time.Duration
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

// envelopePolicy says how the error envelope of a response is read.
type envelopePolicy int

const (
	// envelopeDevice refuses the call when the device's answer carries an
	// error code.
	envelopeDevice envelopePolicy = iota
	// envelopeAccount skips the error code check.
	//
	// The account route describes the account's state with codes of its own,
	// so a code on that route is information rather than a refusal.
	envelopeAccount
)

// Client reads and changes one device's settings, Wi-Fi and firmware.
//
// It is safe for concurrent use.
type Client struct {
	keyProvider func() (string, error)
	httpClient  *http.Client

	baseURL      string
	fallbackURLs []string
	firmwarePort int
	key          string

	timeout         time.Duration
	mutationTimeout time.Duration
	monitorTimeout  time.Duration
	maxBody         int64
	pollInterval    time.Duration
	prepareGrace    time.Duration
	userAgent       string

	// mu guards secrets.
	mu      sync.Mutex
	secrets map[string]struct{}
}

// New builds a client for one device.
func New(cfg Config) (*Client, error) {
	base, err := normalizeBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}

	fallbacks := make([]string, 0, len(cfg.FallbackURLs))
	for _, raw := range cfg.FallbackURLs {
		fallback, err := normalizeBaseURL(raw)
		if err != nil {
			return nil, err
		}
		fallbacks = append(fallbacks, fallback)
	}

	firmwarePort := cfg.FirmwarePort
	if firmwarePort == 0 {
		firmwarePort = DefaultFirmwarePort
	}
	if firmwarePort < 1 || firmwarePort > 65535 {
		return nil, errors.New("devicectl: Config.FirmwarePort is not a port number")
	}

	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	mutationTimeout := cfg.MutationTimeout
	if mutationTimeout == 0 {
		mutationTimeout = DefaultMutationTimeout
	}
	monitorTimeout := cfg.MonitorTimeout
	if monitorTimeout == 0 {
		monitorTimeout = DefaultMonitorTimeout
	}
	// A negative budget is refused rather than treated as no budget. A
	// caller that computes a deadline by subtraction can land on a negative
	// number, and a negative budget would remove the bound altogether.
	if timeout < 0 || mutationTimeout < 0 || monitorTimeout < 0 {
		return nil, errors.New("devicectl: a request budget cannot be negative")
	}

	maxBody := cfg.MaxBodyBytes
	if maxBody == 0 {
		maxBody = DefaultMaxBodyBytes
	}
	if maxBody < 0 {
		return nil, errors.New("devicectl: Config.MaxBodyBytes cannot be negative")
	}
	if maxBody >= math.MaxInt64 {
		// The cap is read with a sentinel one byte over it, so a cap at the
		// top of the range would wrap the counter and read nothing at all.
		return nil, errors.New("devicectl: Config.MaxBodyBytes is too large")
	}

	pollInterval := cfg.PollInterval
	if pollInterval == 0 {
		pollInterval = DefaultPollInterval
	}
	if pollInterval < 0 {
		return nil, errors.New("devicectl: Config.PollInterval cannot be negative")
	}

	prepareGrace := cfg.PrepareGrace
	if prepareGrace == 0 {
		prepareGrace = DefaultPrepareGrace
	}
	if prepareGrace < 0 {
		return nil, errors.New("devicectl: Config.PrepareGrace cannot be negative")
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
		httpClient:   httpClient,
		baseURL:      base,
		fallbackURLs: fallbacks,
		firmwarePort: firmwarePort,
		key:          cfg.Key, keyProvider: cfg.KeyProvider,
		timeout:         timeout,
		mutationTimeout: mutationTimeout,
		monitorTimeout:  monitorTimeout,
		maxBody:         maxBody,
		pollInterval:    pollInterval,
		prepareGrace:    prepareGrace,
		userAgent:       userAgent,
		secrets:         map[string]struct{}{},
	}, nil
}

// BaseURL is the address the client is called at, for display.
func (c *Client) BaseURL() string {
	return c.baseURL
}

// request describes one call to the device.
type request struct {
	// op names the call, for the error message.
	op string
	// method is the HTTP method.
	method string
	// path is the path, including any query string.
	path string
	// host is the virtual host header. Empty means the address's own host.
	host string
	// port overrides the port of the address. Zero means the address's own
	// port.
	port int
	// body is the request body, or nil for a request without one.
	body any
	// budget is the time budget for this call. Zero means the client's read
	// budget.
	budget time.Duration
	// mutating says the call changes the device.
	//
	// A mutating call is sent to one address, once. It is never repeated and
	// never sent to a second address, because the device may still be doing
	// the work the first call asked for.
	mutating bool
	skipAuth bool
	// policy says how to read the error envelope.
	policy envelopePolicy
}

// do makes one call and returns the raw body.
//
// A read may be tried on the next address when nothing answered. A command is
// never tried again: see request.mutating.
func (c *Client) do(ctx context.Context, r request) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	addresses := c.addresses(r)
	var last error
	for i, address := range addresses {
		raw, err := c.attempt(ctx, r, address)
		if err == nil {
			return raw, nil
		}
		last = err
		if r.mutating || i == len(addresses)-1 {
			return nil, err
		}
		var de *Error
		if errors.As(err, &de) && de.Retryable() {
			continue
		}
		return nil, err
	}
	return nil, last
}

// addresses lists the addresses one call may be made on, best first.
func (c *Client) addresses(r request) []string {
	bases := []string{c.baseURL}
	if !r.mutating {
		bases = append(bases, c.fallbackURLs...)
	}
	out := make([]string, 0, len(bases))
	for _, base := range bases {
		if r.port != 0 {
			base = withPort(base, r.port)
		}
		out = append(out, base)
	}
	return out
}

// attempt makes one request and returns the raw body.
func (c *Client) attempt(ctx context.Context, r request, base string) ([]byte, error) {
	budget := r.budget
	if budget <= 0 {
		budget = c.timeout
	}
	actx := ctx
	cancel := func() {}
	if budget > 0 {
		actx, cancel = context.WithTimeout(ctx, budget)
	}
	defer cancel()

	var payload io.Reader
	if r.body != nil {
		encoded, err := json.Marshal(r.body)
		if err != nil {
			return nil, &Error{Op: r.op, Kind: KindInvalid, Message: "the request could not be encoded", Err: err}
		}
		payload = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(actx, r.method, base+r.path, payload)
	if err != nil {
		return nil, &Error{Op: r.op, Kind: KindUnreachable, Message: "the request could not be built", Err: err}
	}
	// net/http ignores a "Host" header and sends req.Host instead, so a
	// virtual host has to be set there to take effect.
	if r.host != "" {
		req.Host = r.host
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	key := c.key
	if c.keyProvider != nil && !r.skipAuth {
		var e error
		key, e = c.keyProvider()
		if e != nil || key == "" || strings.ContainsAny(key, "\r\n") {
			return nil, invalidError(r.op, "the private device credential is unavailable")
		}
	}
	if key != "" && !r.skipAuth {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, c.transportError(r.op, ctx, err)
	}
	defer resp.Body.Close()

	raw, err := c.readBody(r.op, resp)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, c.httpError(r.op, resp.StatusCode, raw)
	}

	// The device can put an error in the body of a successful response. An
	// in-band error is a refusal, whatever the status line said.
	if err := c.checkEnvelope(r, raw); err != nil {
		return nil, err
	}

	// The management services answer with JSON. A body that is not JSON is
	// not an answer this client can read, and reading it as an empty result
	// would be a quiet lie.
	if !json.Valid(bytes.TrimSpace(raw)) {
		return nil, &Error{
			Op:      r.op,
			Kind:    KindDecode,
			Status:  resp.StatusCode,
			Message: "the device returned an invalid management response",
		}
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
	if status == http.StatusNotFound {
		e.Kind = KindNotFound
	}
	if code, ok := bodyErrorCode(raw); ok {
		e.Code = code
	}
	e.Message = c.deviceText(raw)
	if e.Message == "" {
		e.Message = http.StatusText(status)
	}
	return e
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

// checkEnvelope looks for a refusal inside a successful response.
//
// The device puts an error in the body of a successful response on these
// routes. A body that carries an error code is a refusal, whatever the status
// line said.
//
// The shapes that are in the wild:
//
//	{"code": 140001, "message": "Connection failed"}
//	{"error": {"code": 404, "message": "..."}}
//	{"error_code": 140001, "message": "Connection failed"}
//	{"error_code": "0", "data": {...}}
//
// A code of zero is a success in every one of them.
func (c *Client) checkEnvelope(r request, raw []byte) error {
	if r.policy == envelopeAccount {
		return nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil
	}

	// A nested error object, on the routes that use one.
	if nested, ok := fields["error"]; ok {
		var inner struct {
			Code    *int   `json:"code"`
			Message string `json:"message"`
			Msg     string `json:"msg"`
		}
		if err := json.Unmarshal(nested, &inner); err == nil && inner.Code != nil {
			return c.apiError(r, *inner.Code, firstNonEmpty(inner.Message, inner.Msg))
		}
	}

	// A plain code. The OpenAI-shaped answers carry one next to their
	// choices, and those are not the device's own code, so a payload with
	// choices is left alone.
	if rawCode, ok := fields["code"]; ok {
		if _, hasChoices := fields["choices"]; !hasChoices {
			if code, ok := numericCode(rawCode); ok && code != 0 {
				return c.apiError(r, code, c.deviceText(raw))
			}
		}
	}

	// The management plane and the firmware service both use "error_code".
	// The firmware service sends it as a string.
	if rawCode, ok := fields["error_code"]; ok {
		if code, failed := errorCodeOf(rawCode); failed {
			return c.apiError(r, code, c.deviceText(raw))
		}
	}
	return nil
}

// apiError builds the error for a refusal the device put in the body of a
// successful response.
func (c *Client) apiError(r request, code int, message string) *Error {
	if message == "" {
		message = "the device rejected this operation"
	}
	return &Error{
		Op:      r.op,
		Kind:    KindAPI,
		Status:  http.StatusOK,
		Code:    code,
		Message: c.redact(message),
	}
}

// deviceText reads the device's own explanation out of a response body.
//
// The device reports errors under a handful of names. A body that is not
// JSON, or that has no text, falls back to a short form of the body itself,
// with every secret taken out of it.
func (c *Client) deviceText(raw []byte) string {
	if message := c.deviceMessage(raw); message != "" {
		return message
	}
	return c.redact(truncateText(string(bytes.TrimSpace(raw)), 400))
}

// deviceMessage reads the device's own explanation out of a response body, and
// nothing else.
//
// It is used where a body without a message means "the device said nothing",
// which is the normal case for an accepted command. The fallback of
// deviceText would put the whole body into a message there.
func (c *Client) deviceMessage(raw []byte) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ""
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return ""
	}
	for _, name := range []string{"message", "msg", "error_message", "detail", "error"} {
		text, ok := fields[name]
		if !ok {
			continue
		}
		var value string
		if err := json.Unmarshal(text, &value); err == nil && value != "" {
			return c.redact(truncateText(value, 400))
		}
	}
	return ""
}

// redact takes the bearer key and every registered secret out of a piece of
// text.
//
// The device quotes the request that produced an error, and that request
// carries the key, so device text is not safe to log until the key is gone.
// A Wi-Fi password and a one-time account token are registered for the same
// reason.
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

// rememberSecret registers a value that must never appear in a message.
//
// The registered values are kept for the lifetime of the client and are never
// removed: a password stays a secret for as long as the client can talk to
// the device about it, and the set only grows.
//
// An empty value is not registered. Redacting an empty string would replace
// it everywhere.
func (c *Client) rememberSecret(value string) {
	if value == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.secrets[value] = struct{}{}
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

// numericCode reads a JSON number as a code.
func numericCode(raw json.RawMessage) (int, bool) {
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
		if text == "" {
			return 0, false
		}
	}
	number, err := strconv.Atoi(text)
	if err != nil {
		return 0, false
	}
	return number, true
}

// errorCodeOf reads the device's own error code out of one value.
//
// The management plane sends a number and the firmware service sends a
// string, and a code of zero is a success in both. A code that is neither a
// number nor "0" is not a success either.
//
// The second answer says whether the value carries a failure.
func errorCodeOf(value json.RawMessage) (int, bool) {
	text, quoted, err := numberText(value)
	if err != nil || text == "" {
		return 0, false
	}
	if !quoted {
		number, err := strconv.Atoi(text)
		if err != nil {
			return 0, true
		}
		return number, number != 0
	}
	if text == "0" {
		return 0, false
	}
	number, err := strconv.Atoi(text)
	if err != nil {
		return 0, true
	}
	return number, true
}

// bodyErrorCode reads the error code out of a whole body.
func bodyErrorCode(raw []byte) (int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return 0, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return 0, false
	}
	value, ok := fields["error_code"]
	if !ok {
		return 0, false
	}
	return errorCodeOf(value)
}

// firstNonEmpty returns the first value that carries something.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// normalizeBaseURL checks the address of the device.
func normalizeBaseURL(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		text = DefaultBaseURL
	}
	parsed, err := url.Parse(text)
	if err != nil {
		return "", fmt.Errorf("devicectl: Config.BaseURL is not an address: %w", err)
	}
	switch parsed.Scheme {
	case "http", "https":
	default:
		return "", fmt.Errorf("devicectl: unsupported base URL scheme %q", parsed.Scheme)
	}
	if parsed.Host == "" {
		return "", errors.New("devicectl: Config.BaseURL needs a host")
	}
	return strings.TrimRight(text, "/"), nil
}

// withPort replaces the port of a base address.
func withPort(base string, port int) string {
	if port <= 0 {
		return base
	}
	parsed, err := url.Parse(base)
	if err != nil {
		return base
	}
	host := parsed.Hostname()
	if host == "" {
		return base
	}
	parsed.Host = net.JoinHostPort(host, strconv.Itoa(port))
	return strings.TrimRight(parsed.String(), "/")
}

// wait sleeps for one poll interval, or until the context ends.
//
// The context is the caller's deadline, so a caller that wants a shorter or a
// longer wait says so with its own context.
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
