// Package device is a read-only HTTP/JSON client for Tiiny Pocket devices.
//
// It is the Go side of the reference Python client's read-only half. Every
// call in this package issues a GET and nothing else: there is no code path
// here that loads a model, installs an app, changes a network setting or
// reboots anything.
//
// # The device has four surfaces
//
// One Tiiny Pocket runs several HTTP services on different ports. This client
// uses four of them, and the difference matters because a request to the
// wrong one either 404s or, worse, answers with a different service's
// payload:
//
//   - The management plane, on port 80. It serves /api/v1/sys/* and needs no
//     virtual host header.
//   - The AI gateway, on port 8800. It serves the model lifecycle and NPU
//     endpoints. On firmware where that port is closed to the LAN the same
//     service answers on port 80 behind the virtual host p8800.api.tiiny.
//     The Host header is not optional there: without it port 80 serves the
//     management UI instead.
//   - The Docker app manager, on port 80 behind the virtual host
//     agent-services.api.tiiny. Also not optional, for the same reason.
//   - The discovery service, on port 39218, which serves an unauthenticated
//     /device.json.
//
// # What the client guarantees
//
//   - Only GET requests. There is no mutating method anywhere in this
//     package, and no way to add one without editing it.
//   - The bearer key is never written into an error message. Device error
//     text can quote the request that produced it, so every message that
//     carries device text has the key taken out of it first.
//   - Response bodies are bounded. A device that answers with an endless
//     body cannot exhaust the host's memory.
//   - Unknown JSON fields are ignored, so a firmware update that adds a field
//     does not break the console.
//
// # What it does not do
//
// It does not discover devices, it does not hold state between calls beyond
// remembering which gateway transport worked, and it does not retry on its
// own except to try the other gateway transport when a connection was never
// accepted.
package device

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Ports the device serves its surfaces on.
const (
	// DefaultManagementPort is the port the management plane and the app
	// manager answer on.
	DefaultManagementPort = 80
	// DefaultGatewayPort is the port the AI gateway answers on.
	DefaultGatewayPort = 8800
	// DefaultDiscoveryPort is the port the discovery service answers on.
	DefaultDiscoveryPort = 39218
)

// Virtual hosts the device answers to on the management port.
//
// Without the right Host header the management port serves the device's own
// management UI, so these headers are load-bearing rather than decorative.
const (
	// GatewayVirtualHost addresses the model lifecycle and NPU endpoints.
	GatewayVirtualHost = "p8800.api.tiiny"
	// AppsVirtualHost addresses the Docker app-management API.
	AppsVirtualHost = "agent-services.api.tiiny"
)

// Defaults for Config.
const (
	// DefaultTimeout is the budget for one request when Config.Timeout is
	// zero.
	DefaultTimeout = 30 * time.Second
	// DefaultMaxBodyBytes caps how much of a response this client reads.
	DefaultMaxBodyBytes = 4 << 20
	// defaultUserAgent identifies this client to the device.
	defaultUserAgent = "pocket-console-device/1"
	// probeTimeout caps the first attempt while a second transport is still
	// available. A closed port refuses at once, but a filtered one hangs, and
	// waiting out the full request timeout before trying the other transport
	// would make a reachable device look dead.
	probeTimeout = 5 * time.Second
)

// busyCode is the device's "the NPU is already busy" code.
//
// The device sends it in the body of an HTTP 200, not as a status, so it has
// to be read out of the payload rather than out of the response line.
const busyCode = 150004

// The paths this client reads.
//
// The trailing slash on pathModels is part of the path the device serves. The
// reference client and the reference device both use it, and the path without
// it is a different request.
const (
	pathDeviceJSON       = "/device.json"
	pathDeviceInfo       = "/api/v1/sys/device_info"
	pathSystemStatus     = "/api/v1/sys/status"
	pathModels           = "/api/v1/models/"
	pathModelsRunning    = "/api/v1/models/running"
	pathNPUUnits         = "/api/v1/models/npu/status"
	pathNPUStatus        = "/api/v1/npu/status"
	pathAppServices      = "/api/services"
	pathAppResourceUsage = "/api/services/resource-usage"
)

// Transport selects how the AI gateway is addressed.
type Transport int

const (
	// TransportAuto tries the gateway's own port first and falls back to the
	// virtual host on the management port, then remembers which one answered.
	TransportAuto Transport = iota
	// TransportDirect always uses the gateway's own port.
	TransportDirect
	// TransportVirtualHost always uses the management port with a Host
	// header.
	TransportVirtualHost
)

// String returns a short, stable name for the transport.
func (t Transport) String() string {
	switch t {
	case TransportDirect:
		return "direct"
	case TransportVirtualHost:
		return "virtual host"
	default:
		return "auto"
	}
}

// Config describes one device.
//
// The zero value is not usable: Host is required. Everything else has a
// sensible default.
type Config struct {
	// Host is the device's address: a hostname, an IPv4 address or an IPv6
	// address. Brackets around an IPv6 address are accepted and stripped.
	Host string
	// Scheme is "http" unless set otherwise. The device is addressed over
	// plain HTTP on a local network.
	Scheme string
	// Port is the management port. Defaults to DefaultManagementPort.
	Port int
	// GatewayPort is the AI gateway's own port. Defaults to
	// DefaultGatewayPort.
	GatewayPort int
	// DiscoveryPort is the discovery service's port. Defaults to
	// DefaultDiscoveryPort.
	DiscoveryPort int
	// Key is the device's static bearer key. It is sent as
	// "Authorization: Bearer <key>" and is never written into an error
	// message. An empty key means unauthenticated, which only the discovery
	// surface accepts.
	KeyProvider func() (string, error)
	Key         string
	// Timeout bounds one request. Defaults to DefaultTimeout, so a call
	// always has a bound even when the caller supplies no deadline.
	Timeout time.Duration
	// MaxBodyBytes caps a response body. Defaults to DefaultMaxBodyBytes.
	MaxBodyBytes int64
	// Transport selects how the gateway is addressed. Defaults to
	// TransportAuto.
	Transport Transport
	// UserAgent is the User-Agent header value. Defaults to a name that
	// identifies this client.
	UserAgent string
	// HTTPClient is the client used for every request. A nil value means a
	// fresh http.Client with no timeout of its own; the per-request context
	// is what bounds the call, so injecting a client with its own Timeout is
	// optional rather than required.
	HTTPClient *http.Client
}

// surface is one of the device's HTTP services.
type surface int

const (
	surfaceManagement surface = iota
	surfaceGateway
	surfaceApps
	surfaceDiscovery
)

// Client reads from one device. It is safe for concurrent use.
type Client struct {
	keyProvider func() (string, error)
	httpClient  *http.Client

	scheme        string
	host          string
	port          int
	gatewayPort   int
	discoveryPort int

	key       string
	timeout   time.Duration
	maxBody   int64
	userAgent string

	// transport is the configured gateway transport mode.
	transport Transport

	// mu guards working, the transport that last answered.
	mu      sync.RWMutex
	working Transport
}

// New builds a client for one device.
func New(cfg Config) (*Client, error) {
	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return nil, errors.New("device: Config.Host is required")
	}
	// An IPv6 literal may arrive bracketed; net.JoinHostPort adds the
	// brackets itself, so a second pair has to come off first.
	host = strings.TrimPrefix(host, "[")
	host = strings.TrimSuffix(host, "]")
	if host == "" {
		return nil, errors.New("device: Config.Host is required")
	}

	scheme := strings.TrimSpace(cfg.Scheme)
	if scheme == "" {
		scheme = "http"
	}
	switch scheme {
	case "http", "https":
	default:
		return nil, fmt.Errorf("device: unsupported scheme %q", scheme)
	}

	port := cfg.Port
	if port == 0 {
		port = DefaultManagementPort
	}
	gatewayPort := cfg.GatewayPort
	if gatewayPort == 0 {
		gatewayPort = DefaultGatewayPort
	}
	discoveryPort := cfg.DiscoveryPort
	if discoveryPort == 0 {
		discoveryPort = DefaultDiscoveryPort
	}

	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody == 0 {
		maxBody = DefaultMaxBodyBytes
	}
	if maxBody < 0 {
		return nil, errors.New("device: Config.MaxBodyBytes cannot be negative")
	}

	userAgent := strings.TrimSpace(cfg.UserAgent)
	if userAgent == "" {
		userAgent = defaultUserAgent
	}

	switch cfg.Transport {
	case TransportAuto, TransportDirect, TransportVirtualHost:
	default:
		return nil, fmt.Errorf("device: unknown transport %d", cfg.Transport)
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}

	return &Client{
		httpClient:    httpClient,
		scheme:        scheme,
		host:          host,
		port:          port,
		gatewayPort:   gatewayPort,
		discoveryPort: discoveryPort,
		key:           cfg.Key, keyProvider: cfg.KeyProvider,
		timeout:   timeout,
		maxBody:   maxBody,
		userAgent: userAgent,
		transport: cfg.Transport,
	}, nil
}

// BaseURL is the management plane's address, for display and for the network
// page of the console.
func (c *Client) BaseURL() string {
	return c.baseURL(c.port)
}

// GatewayRoute describes how the gateway is being addressed right now.
type GatewayRoute struct {
	// Mode is the transport mode the client was configured with.
	Mode Transport
	// Working is the transport that last answered, or TransportAuto when
	// nothing has answered yet.
	Working Transport
}

// Label describes the route in a sentence, for display.
func (r GatewayRoute) Label() string {
	switch r.Working {
	case TransportDirect:
		return "direct on port " + strconv.Itoa(DefaultGatewayPort)
	case TransportVirtualHost:
		return "host header on port " + strconv.Itoa(DefaultManagementPort)
	default:
		return "not determined yet"
	}
}

// GatewayRoute reports how the gateway is currently addressed.
func (c *Client) GatewayRoute() GatewayRoute {
	return GatewayRoute{Mode: c.transport, Working: c.remembered()}
}

// route is one way to address a surface.
type route struct {
	url string
	// host is a virtual host override. Empty means the URL's own host is
	// used, which is what the management plane and the discovery service
	// want.
	host string
	// transport records which gateway transport this route is, so the client
	// can remember it when it answers.
	transport Transport
}

// routes lists the ways this surface can be reached, best first.
func (c *Client) routes(s surface) []route {
	switch s {
	case surfaceGateway:
		direct := route{url: c.baseURL(c.gatewayPort), transport: TransportDirect}
		vhost := route{
			url:       c.baseURL(c.port),
			host:      GatewayVirtualHost,
			transport: TransportVirtualHost,
		}
		switch c.transport {
		case TransportDirect:
			return []route{direct}
		case TransportVirtualHost:
			return []route{vhost}
		}
		// Auto: try whatever answered last, then the other one.
		if c.remembered() == TransportVirtualHost {
			return []route{vhost, direct}
		}
		return []route{direct, vhost}
	case surfaceApps:
		return []route{{url: c.baseURL(c.port), host: AppsVirtualHost}}
	case surfaceDiscovery:
		return []route{{url: c.baseURL(c.discoveryPort)}}
	default:
		return []route{{url: c.baseURL(c.port)}}
	}
}

// baseURL is the scheme, host and port of one address.
func (c *Client) baseURL(port int) string {
	return c.scheme + "://" + net.JoinHostPort(c.host, strconv.Itoa(port))
}

// remembered reports the gateway transport that last answered.
func (c *Client) remembered() Transport {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.working
}

// remember records the gateway transport that answered.
func (c *Client) remember(t Transport) {
	c.mu.Lock()
	c.working = t
	c.mu.Unlock()
}

// do makes one read-only call and decodes the answer into out.
//
// The gateway surface may be reached two ways. The second is only tried when
// the first failed in a way that means the device never answered: a refused
// connection, or a timeout with no status. An HTTP status of any kind means
// something is listening, so a 401 or a 503 is an answer, not a reason to go
// looking for another route.
func (c *Client) do(ctx context.Context, op string, s surface, path string, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	routes := c.routes(s)
	var last error
	for i, r := range routes {
		final := i == len(routes)-1
		err := c.attempt(ctx, op, r, path, out, !final)
		if err == nil {
			if s == surfaceGateway {
				c.remember(r.transport)
			}
			return nil
		}
		last = err
		var de *Error
		if errors.As(err, &de) && de.Retryable() {
			continue
		}
		return err
	}
	return last
}

// attempt makes one request and decodes the answer into out.
//
// probe says another transport is still available, which caps this attempt so
// a filtered port cannot hold the call for the whole budget.
func (c *Client) attempt(ctx context.Context, op string, r route, path string, out any, probe bool) error {
	actx := ctx
	cancel := func() {}
	if c.timeout > 0 {
		budget := c.timeout
		if probe && budget > probeTimeout {
			budget = probeTimeout
		}
		actx, cancel = context.WithTimeout(ctx, budget)
	}
	defer cancel()

	// Only ever a GET. This package has no mutating call, and building the
	// request here rather than through a helper that takes a method keeps it
	// that way.
	req, err := http.NewRequestWithContext(actx, http.MethodGet, r.url+path, nil)
	if err != nil {
		return &Error{Op: op, Kind: KindUnreachable, Message: "could not build the request", Err: err}
	}
	if r.host != "" {
		// net/http ignores a "Host" header and sends req.Host instead, so a
		// virtual host has to be set there to take effect.
		req.Host = r.host
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	key := c.key
	if c.keyProvider != nil {
		var e error
		key, e = c.keyProvider()
		if e != nil || key == "" || strings.ContainsAny(key, "\r\n") {
			return &Error{Op: op, Kind: KindDecode, Message: "the private device credential is unavailable"}
		}
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return c.transportError(op, ctx, err)
	}
	defer resp.Body.Close()

	raw, err := c.readBody(op, resp)
	if err != nil {
		return err
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return c.httpError(op, resp, raw)
	}

	// The device can put an error in the body of a successful response. The
	// NPU busy code is the recorded case: HTTP 200 with a body that says
	// nothing worked.
	if env := readEnvelope(raw); env != nil {
		kind := KindAPI
		if env.Code == busyCode {
			kind = KindBusy
		}
		return &Error{
			Op:      op,
			Kind:    kind,
			Status:  resp.StatusCode,
			Code:    env.Code,
			Message: c.redact(env.Message),
		}
	}

	if out == nil {
		return nil
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return &Error{
			Op:      op,
			Kind:    KindDecode,
			Status:  resp.StatusCode,
			Message: "the device sent an empty body",
		}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &Error{
			Op:      op,
			Kind:    KindDecode,
			Status:  resp.StatusCode,
			Message: c.redact(truncate(raw, 160)),
			Err:     err,
		}
	}
	return nil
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
func (c *Client) httpError(op string, resp *http.Response, raw []byte) *Error {
	e := &Error{Op: op, Kind: KindHTTP, Status: resp.StatusCode}
	if env := readEnvelope(raw); env != nil {
		e.Code = env.Code
		e.Message = c.redact(env.Message)
	} else {
		e.Message = c.redact(truncate(raw, 200))
	}
	if e.Message == "" {
		e.Message = resp.Status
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
	return &Error{Op: op, Kind: KindUnreachable, Message: c.redact(truncate([]byte(err.Error()), 200)), Err: err}
}

// redact takes the bearer key out of a piece of text.
//
// The device quotes the request that produced an error, and that request
// carries the key, so device text is not safe to log until the key is gone.
func (c *Client) redact(text string) string {
	if c.keyProvider != nil {
		if key, e := c.keyProvider(); e == nil && key != "" {
			text = strings.ReplaceAll(text, key, "[redacted]")
		}
	}
	if c.key == "" || text == "" {
		return text
	}
	return strings.ReplaceAll(text, c.key, "[redacted]")
}

// envelope is a device error found in a response body.
type envelope struct {
	// Code is the device's own code, or 0 when it sent none.
	Code int
	// Message is the device's own text.
	Message string
}

// readEnvelope finds a device error in a response body.
//
// Three shapes are recorded, and all three are in the wild:
//
//	{"code": 150004, "message": "The operation failed to complete."}
//	{"code": 400, "msg": "Error starting model.", "detail": "..."}
//	{"error": {"code": 404, "message": "\"x\" is not loaded."}}
//
// and the app manager has its own:
//
//	{"detail": "compose file invalid"}
//
// Two shapes look like errors and are not:
//
//	{"code": 0, "msg": "ok"}     a success envelope: code 0 means success
//	{"choices": [...]}          a chat answer
//
// A body that is not a JSON object, such as the bare array the app manager
// returns, has no envelope.
func readEnvelope(raw []byte) *envelope {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil
	}

	// The nested shape, {"error": {"code": ...}}.
	if inner, ok := fields["error"]; ok {
		var detail map[string]json.RawMessage
		if err := json.Unmarshal(inner, &detail); err == nil {
			if code, ok := intOf(detail["code"]); ok {
				return &envelope{Code: code, Message: textOf(detail, "message", "msg", "detail")}
			}
		}
	}

	// The flat shape, {"code": ...}.
	if rawCode, ok := fields["code"]; ok {
		code, ok := intOf(rawCode)
		if ok && code != 0 {
			if _, hasChoices := fields["choices"]; !hasChoices {
				return &envelope{Code: code, Message: textOf(fields, "message", "msg", "detail")}
			}
		}
	}

	// The app manager's shape, {"detail": ...}, which carries no code.
	if _, hasCode := fields["code"]; !hasCode {
		if msg := textOf(fields, "detail"); msg != "" {
			return &envelope{Message: msg}
		}
	}

	return nil
}

// intOf reads an integer out of a raw JSON value, accepting a number or a
// numeric string. A value that is neither is not a code.
func intOf(raw json.RawMessage) (int, bool) {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return 0, false
	}
	if strings.HasPrefix(text, `"`) {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return 0, false
		}
		text = strings.TrimSpace(s)
	}
	if text == "" {
		return 0, false
	}
	if n, err := strconv.Atoi(text); err == nil {
		return n, true
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0, false
	}
	return int(f), true
}

// textOf returns the first of the named fields that holds a non-empty string.
func textOf(fields map[string]json.RawMessage, names ...string) string {
	for _, name := range names {
		raw, ok := fields[name]
		if !ok {
			continue
		}
		var s string
		if err := json.Unmarshal(raw, &s); err == nil && s != "" {
			return s
		}
	}
	return ""
}

// truncate shortens a body for an error message.
func truncate(raw []byte, limit int) string {
	text := strings.TrimSpace(string(raw))
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "..."
}

// DeviceJSON reads the device's own identity from the discovery service.
//
// Served on the discovery port and accepted without a key, which makes it the
// one surface that can be read before a key is known.
func (c *Client) DeviceJSON(ctx context.Context) (*DeviceIdentity, error) {
	out := &DeviceIdentity{}
	if err := c.do(ctx, "DeviceJSON", surfaceDiscovery, pathDeviceJSON, out); err != nil {
		return nil, err
	}
	return out, nil
}

// DeviceInfo reads the device's identity and hardware description.
//
// Served by the management plane, with no virtual host header.
func (c *Client) DeviceInfo(ctx context.Context) (*DeviceInfo, error) {
	out := &DeviceInfo{}
	if err := c.do(ctx, "DeviceInfo", surfaceManagement, pathDeviceInfo, out); err != nil {
		return nil, err
	}
	return out, nil
}

// SystemStatus reads the device's telemetry: processor, memory, storage and
// the NPU list.
//
// Served by the management plane, with no virtual host header.
func (c *Client) SystemStatus(ctx context.Context) (*SystemStatus, error) {
	out := &SystemStatus{}
	if err := c.do(ctx, "SystemStatus", surfaceManagement, pathSystemStatus, out); err != nil {
		return nil, err
	}
	return out, nil
}

// Models reads the models installed on the device.
//
// Served by the AI gateway.
func (c *Client) Models(ctx context.Context) (*ModelList, error) {
	out := &ModelList{}
	if err := c.do(ctx, "Models", surfaceGateway, pathModels, out); err != nil {
		return nil, err
	}
	return out, nil
}

// RunningModels reads the models the NPU currently holds.
//
// Served by the AI gateway.
func (c *Client) RunningModels(ctx context.Context) (*RunningModels, error) {
	out := &RunningModels{}
	if err := c.do(ctx, "RunningModels", surfaceGateway, pathModelsRunning, out); err != nil {
		return nil, err
	}
	return out, nil
}

// NPUUnits reads the NPU budget and what is charged against it.
//
// Served by the AI gateway.
//
// One behaviour worth knowing: reading this endpoint is what advances a load
// the device has accepted but is still starting. A model that was going to be
// rolled back is visible here and nowhere else.
func (c *Client) NPUUnits(ctx context.Context) (*NPUUnits, error) {
	out := &NPUUnits{}
	if err := c.do(ctx, "NPUUnits", surfaceGateway, pathNPUUnits, out); err != nil {
		return nil, err
	}
	return out, nil
}

// NPUStatus reads the NPU's own status: the devices, the memory, the
// occupants.
//
// Served by the AI gateway.
func (c *Client) NPUStatus(ctx context.Context) (*NPUStatusResponse, error) {
	out := &NPUStatusResponse{}
	if err := c.do(ctx, "NPUStatus", surfaceGateway, pathNPUStatus, out); err != nil {
		return nil, err
	}
	return out, nil
}

// Apps reads the device's Docker service registry.
//
// Served by the app manager, behind the agent-services virtual host.
func (c *Client) Apps(ctx context.Context) ([]AppService, error) {
	var out []AppService
	if err := c.do(ctx, "Apps", surfaceApps, pathAppServices, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// AppResourceUsage reads the per-service CPU and memory snapshot.
//
// Served by the app manager, behind the agent-services virtual host.
//
// The snapshot is allowed to be incomplete: a service that is not running has
// no row, so a missing row means "no numbers", never "no such service".
func (c *Client) AppResourceUsage(ctx context.Context) ([]AppResourceUsage, error) {
	var out AppUsageList
	if err := c.do(ctx, "AppResourceUsage", surfaceApps, pathAppResourceUsage, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// WeeklyUsage reads one of the two fixed TiinyOS reporting endpoints.
func (c *Client) WeeklyUsage(ctx context.Context, start string, agents bool) (json.RawMessage, error) {
	day, err := time.Parse("2006-01-02", start)
	if err != nil || day.Weekday() != time.Monday {
		return nil, errors.New("invalid reporting week")
	}
	path := "/api/v1/statistics/week_usage"
	if agents {
		path = "/api/v1/statistics/app_week_usage"
	}
	var result json.RawMessage
	err = c.attempt(ctx, "WeeklyUsage", route{url: c.baseURL(c.port), host: "api.tiiny"}, path+"?start_date="+start, &result, false)
	return result, err
}

// DesktopReport exposes only the fields consumed by the TiinyOS preload.
// The section is an enum, never a device path or hostname.
func (c *Client) DesktopReport(ctx context.Context, section string) (any, error) {
	host := "api.tiiny"
	path := ""
	switch section {
	case "catalog":
		var rows json.RawMessage
		err := c.attempt(ctx, "DesktopCatalog", route{url: c.baseURL(c.port), host: "api.tiiny"}, "/api/v1/models/online_models", &rows, false)
		return rows, err
	case "wifi":
		var wifi struct {
			Enabled   *bool    `json:"enabled"`
			Connected *bool    `json:"is_connected"`
			Name      string   `json:"connected_wifi_name"`
			Signal    *float64 `json:"signal_strength"`
		}
		err := c.attempt(ctx, "DesktopWiFi", route{url: c.baseURL(c.port), host: "wifi.api.tiiny"}, "/api/v1/sys/wifi/connection_status", &wifi, false)
		if err != nil || wifi.Enabled == nil || wifi.Connected == nil {
			return nil, errors.New("Wi-Fi status unavailable")
		}
		return wifi, nil
	case "models":
		path = "/api/v1/models/storage"
	case "overview":
		path = "/api/v1/sys/storage"
	case "agents":
		path = "/api/v1/sys/storage/agent"
	default:
		return nil, errors.New("invalid report")
	}
	type item struct {
		Name    string `json:"name,omitempty"`
		ModelID string `json:"model_id,omitempty"`
		Size    *int64 `json:"size_bytes"`
	}
	var reply struct {
		Status  string `json:"status"`
		Success bool   `json:"success"`
		Data    *struct {
			Total      *int64  `json:"total_bytes,omitempty"`
			Used       *int64  `json:"used_bytes,omitempty"`
			Free       *int64  `json:"remaining_bytes,omitempty"`
			Details    *[]item `json:"details,omitempty"`
			ModelTotal *int64  `json:"total_size_bytes,omitempty"`
			Models     *[]item `json:"models,omitempty"`
			AgentTotal *int64  `json:"total_size,omitempty"`
			Apps       *[]item `json:"apps,omitempty"`
		} `json:"data"`
	}
	err := c.attempt(ctx, "DesktopStorage", route{url: c.baseURL(c.port), host: host}, path, &reply, false)
	if err != nil || reply.Data == nil || (section == "models" && !reply.Success) || (section != "models" && reply.Status != "ok" && reply.Status != "warn") {
		return nil, errors.New("storage report unavailable")
	}
	return map[string]any{"section": section, "value": reply.Data, "partial": reply.Status == "warn"}, nil
}

// DesktopDirectory only serves the two fixed vendor list operations. The
// original main bundle projects these records before anything reaches the UI.
func (c *Client) DesktopDirectory(ctx context.Context, op string, arg json.RawMessage) (json.RawMessage, error) {
	host, path := AppsVirtualHost, "/api/services/apps/metadata"
	if op == "vault" {
		var q struct {
			Offset     int
			Collection string
			Filter     struct{ Since, Until string }
		}
		if json.Unmarshal(arg, &q) != nil || q.Offset < 0 || q.Offset > 1000000 || (q.Collection != "" && q.Collection != "conversations") || len(q.Filter.Since) > 32 || len(q.Filter.Until) > 32 {
			return nil, errors.New("invalid vault request")
		}
		host, path = "api.tiiny", "/kb/sources/files"
		if q.Collection == "conversations" {
			path = "/kb/sources/conversations"
		}
		params := url.Values{"limit": {"100"}, "offset": {strconv.Itoa(q.Offset)}}
		if q.Filter.Since != "" {
			params.Set("since", q.Filter.Since)
		}
		if q.Filter.Until != "" {
			params.Set("until", q.Filter.Until)
		}
		path += "?" + params.Encode()
	} else if op != "agents" {
		return nil, errors.New("invalid directory")
	}
	var data json.RawMessage
	err := c.attempt(ctx, "DesktopDirectory", route{url: c.baseURL(c.port), host: host}, path, &data, false)
	return data, err
}
