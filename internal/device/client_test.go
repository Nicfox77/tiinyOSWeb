package device

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// recordedRequest is one request the test server saw.
type recordedRequest struct {
	Method string
	Path   string
	// Host is the Host header the client actually sent, which is what a
	// virtual host override changes.
	Host   string
	Header http.Header
}

// testServer is an httptest server that records what it was asked for.
type testServer struct {
	*httptest.Server
	mu   sync.Mutex
	seen []recordedRequest
}

func newTestServer(t *testing.T, handler http.HandlerFunc) *testServer {
	t.Helper()
	ts := &testServer{}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ts.mu.Lock()
		ts.seen = append(ts.seen, recordedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Host:   r.Host,
			Header: r.Header.Clone(),
		})
		ts.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts
}

// requests returns the requests the server has served so far.
func (ts *testServer) requests() []recordedRequest {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	out := make([]recordedRequest, len(ts.seen))
	copy(out, ts.seen)
	return out
}

// newTestClient builds a client pointed at the test server.
func newTestClient(t *testing.T, ts *testServer, cfg Config) *Client {
	t.Helper()
	u, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatalf("parsing the test server URL: %v", err)
	}
	host, portText, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatalf("splitting the test server address: %v", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("parsing the test server port: %v", err)
	}
	cfg.Host = host
	cfg.Port = port
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = ts.Server.Client()
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("building the client: %v", err)
	}
	return c
}

// writeJSON answers with a JSON body.
func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

// serveFixture answers with the contents of a testdata file.
func serveFixture(t *testing.T, w http.ResponseWriter, name string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("reading the %s fixture: %v", name, err)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

// closedPort returns a port nothing is listening on, so a connection to it is
// refused straight away.
func closedPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("opening a listener: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("closing the listener: %v", err)
	}
	return port
}

// ---------------------------------------------------------------- construction

func TestNewNeedsAHost(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("a client with no host must be refused")
	}
}

func TestNewRefusesAnUnknownScheme(t *testing.T) {
	if _, err := New(Config{Host: "192.0.2.1", Scheme: "ftp"}); err == nil {
		t.Fatal("an unsupported scheme must be refused")
	}
}

func TestNewRefusesAnUnknownTransport(t *testing.T) {
	if _, err := New(Config{Host: "192.0.2.1", Transport: Transport(42)}); err == nil {
		t.Fatal("an unknown transport must be refused")
	}
}

func TestDefaultsAreApplied(t *testing.T) {
	c, err := New(Config{Host: "192.0.2.1"})
	if err != nil {
		t.Fatalf("building the client: %v", err)
	}
	if got, want := c.timeout, DefaultTimeout; got != want {
		t.Errorf("timeout = %v, want %v", got, want)
	}
	if got, want := c.maxBody, int64(DefaultMaxBodyBytes); got != want {
		t.Errorf("max body = %d, want %d", got, want)
	}
	if got, want := c.port, DefaultManagementPort; got != want {
		t.Errorf("management port = %d, want %d", got, want)
	}
	if got, want := c.gatewayPort, DefaultGatewayPort; got != want {
		t.Errorf("gateway port = %d, want %d", got, want)
	}
	if got, want := c.discoveryPort, DefaultDiscoveryPort; got != want {
		t.Errorf("discovery port = %d, want %d", got, want)
	}
}

func TestIPv6HostsAreBracketedOnce(t *testing.T) {
	c, err := New(Config{Host: "[2001:db8::1]", Port: 8080})
	if err != nil {
		t.Fatalf("building the client: %v", err)
	}
	if got, want := c.BaseURL(), "http://[2001:db8::1]:8080"; got != want {
		t.Errorf("base URL = %q, want %q", got, want)
	}
}

// ------------------------------------------------------------------- routing

func TestManagementCallsUseTheirOwnPathsAndNoVirtualHost(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pathDeviceInfo:
			serveFixture(t, w, "device_info.json")
		case pathSystemStatus:
			serveFixture(t, w, "system_status.json")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	c := newTestClient(t, ts, Config{Key: "example-key"})

	if _, err := c.DeviceInfo(context.Background()); err != nil {
		t.Fatalf("reading the device info: %v", err)
	}
	if _, err := c.SystemStatus(context.Background()); err != nil {
		t.Fatalf("reading the system status: %v", err)
	}

	requests := ts.requests()
	if len(requests) != 2 {
		t.Fatalf("served %d requests, want 2", len(requests))
	}
	if requests[0].Path != pathDeviceInfo {
		t.Errorf("device info path = %q, want %q", requests[0].Path, pathDeviceInfo)
	}
	if requests[1].Path != pathSystemStatus {
		t.Errorf("status path = %q, want %q", requests[1].Path, pathSystemStatus)
	}
	for _, req := range requests {
		if req.Method != http.MethodGet {
			t.Errorf("method = %q, want GET", req.Method)
		}
		if req.Host == GatewayVirtualHost || req.Host == AppsVirtualHost {
			t.Errorf("the management plane must not be addressed by virtual host, got %q", req.Host)
		}
		if got, want := req.Header.Get("Authorization"), "Bearer example-key"; got != want {
			t.Errorf("authorization = %q, want %q", got, want)
		}
		if got, want := req.Header.Get("Accept"), "application/json"; got != want {
			t.Errorf("accept = %q, want %q", got, want)
		}
		if req.Header.Get("User-Agent") == "" {
			t.Error("the user agent header must be set")
		}
	}
}

func TestModelsUseThePathWithItsTrailingSlash(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		serveFixture(t, w, "models.json")
	})
	c := newTestClient(t, ts, Config{Transport: TransportVirtualHost})

	if _, err := c.Models(context.Background()); err != nil {
		t.Fatalf("reading the models: %v", err)
	}
	requests := ts.requests()
	if len(requests) != 1 {
		t.Fatalf("served %d requests, want 1", len(requests))
	}
	if got, want := requests[0].Path, "/api/v1/models/"; got != want {
		t.Errorf("models path = %q, want %q", got, want)
	}
}

func TestGatewayCallsCarryTheGatewayVirtualHost(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pathModelsRunning:
			serveFixture(t, w, "running_models.json")
		case pathNPUUnits:
			serveFixture(t, w, "npu_units.json")
		case pathNPUStatus:
			serveFixture(t, w, "npu_status.json")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	c := newTestClient(t, ts, Config{Transport: TransportVirtualHost})

	if _, err := c.RunningModels(context.Background()); err != nil {
		t.Fatalf("reading the running models: %v", err)
	}
	if _, err := c.NPUUnits(context.Background()); err != nil {
		t.Fatalf("reading the NPU units: %v", err)
	}
	if _, err := c.NPUStatus(context.Background()); err != nil {
		t.Fatalf("reading the NPU status: %v", err)
	}

	requests := ts.requests()
	if len(requests) != 3 {
		t.Fatalf("served %d requests, want 3", len(requests))
	}
	wantPaths := []string{pathModelsRunning, pathNPUUnits, pathNPUStatus}
	for i, req := range requests {
		if req.Host != GatewayVirtualHost {
			t.Errorf("request %d host = %q, want %q", i, req.Host, GatewayVirtualHost)
		}
		if req.Path != wantPaths[i] {
			t.Errorf("request %d path = %q, want %q", i, req.Path, wantPaths[i])
		}
	}
}

func TestAppCallsCarryTheAppsVirtualHost(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pathAppServices:
			serveFixture(t, w, "apps.json")
		case pathAppResourceUsage:
			serveFixture(t, w, "app_resource_usage.json")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	c := newTestClient(t, ts, Config{})

	if _, err := c.Apps(context.Background()); err != nil {
		t.Fatalf("reading the apps: %v", err)
	}
	if _, err := c.AppResourceUsage(context.Background()); err != nil {
		t.Fatalf("reading the app resource usage: %v", err)
	}

	requests := ts.requests()
	if len(requests) != 2 {
		t.Fatalf("served %d requests, want 2", len(requests))
	}
	if requests[0].Path != pathAppServices {
		t.Errorf("apps path = %q, want %q", requests[0].Path, pathAppServices)
	}
	if requests[1].Path != pathAppResourceUsage {
		t.Errorf("usage path = %q, want %q", requests[1].Path, pathAppResourceUsage)
	}
	for i, req := range requests {
		if req.Host != AppsVirtualHost {
			t.Errorf("request %d host = %q, want %q", i, req.Host, AppsVirtualHost)
		}
	}
}

func TestDiscoveryCallUsesItsOwnPort(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		serveFixture(t, w, "device.json")
	})
	c := newTestClient(t, ts, Config{})
	c.discoveryPort = ts.Listener.Addr().(*net.TCPAddr).Port

	if _, err := c.DeviceJSON(context.Background()); err != nil {
		t.Fatalf("reading the device identity: %v", err)
	}
	requests := ts.requests()
	if len(requests) != 1 {
		t.Fatalf("served %d requests, want 1", len(requests))
	}
	if requests[0].Path != pathDeviceJSON {
		t.Errorf("path = %q, want %q", requests[0].Path, pathDeviceJSON)
	}
	// The discovery surface is unauthenticated, so the client sends no key
	// when it has none.
	if got := requests[0].Header.Get("Authorization"); got != "" {
		t.Errorf("authorization = %q, want no header at all", got)
	}
}

func TestNoKeyMeansNoAuthorizationHeader(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		serveFixture(t, w, "device_info.json")
	})
	c := newTestClient(t, ts, Config{})

	if _, err := c.DeviceInfo(context.Background()); err != nil {
		t.Fatalf("reading the device info: %v", err)
	}
	if got := ts.requests()[0].Header.Get("Authorization"); got != "" {
		t.Errorf("authorization = %q, want no header at all", got)
	}
}

// ----------------------------------------------------------------- transport

func TestGatewayFallsBackToTheVirtualHostWhenThePortIsClosed(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		serveFixture(t, w, "npu_units.json")
	})
	c := newTestClient(t, ts, Config{GatewayPort: closedPort(t)})

	units, err := c.NPUUnits(context.Background())
	if err != nil {
		t.Fatalf("reading the NPU units: %v", err)
	}
	if units.Total != 100 {
		t.Errorf("npu total = %d, want 100", units.Total)
	}

	requests := ts.requests()
	if len(requests) != 1 {
		t.Fatalf("served %d requests, want 1", len(requests))
	}
	if requests[0].Host != GatewayVirtualHost {
		t.Errorf("host = %q, want %q", requests[0].Host, GatewayVirtualHost)
	}
	if got, want := c.GatewayRoute().Working, TransportVirtualHost; got != want {
		t.Errorf("remembered transport = %v, want %v", got, want)
	}
}

func TestAnHTTPStatusNeverTriggersTheFallback(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusUnauthorized, `{"code": 401, "msg": "Not authenticated"}`)
	})
	c := newTestClient(t, ts, Config{GatewayPort: closedPort(t)})

	_, err := c.NPUUnits(context.Background())
	if err == nil {
		t.Fatal("a 401 must be an error")
	}
	// The closed direct port is tried first and refused, so the one request
	// the server saw is the fallback. What matters is that the 401 itself
	// was not answered by trying yet another route.
	requests := ts.requests()
	if len(requests) != 1 {
		t.Fatalf("served %d requests, want 1", len(requests))
	}
	var de *Error
	if !errors.As(err, &de) {
		t.Fatalf("the error is not a *device.Error: %v", err)
	}
	if de.Kind != KindHTTP {
		t.Errorf("kind = %v, want %v", de.Kind, KindHTTP)
	}
	if de.Status != http.StatusUnauthorized {
		t.Errorf("status = %d, want %d", de.Status, http.StatusUnauthorized)
	}
	if de.Code != 401 {
		t.Errorf("code = %d, want 401", de.Code)
	}
	if got, want := de.Message, "Not authenticated"; got != want {
		t.Errorf("message = %q, want %q", got, want)
	}
}

func TestAnAnsweringDirectPortIsNotAbandoned(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		serveFixture(t, w, "npu_units.json")
	})
	c := newTestClient(t, ts, Config{GatewayPort: ts.Listener.Addr().(*net.TCPAddr).Port})

	if _, err := c.NPUUnits(context.Background()); err != nil {
		t.Fatalf("reading the NPU units: %v", err)
	}
	requests := ts.requests()
	if len(requests) != 1 {
		t.Fatalf("served %d requests, want 1", len(requests))
	}
	if requests[0].Host == GatewayVirtualHost {
		t.Error("the direct port answered, so no virtual host was needed")
	}
	if got, want := c.GatewayRoute().Working, TransportDirect; got != want {
		t.Errorf("remembered transport = %v, want %v", got, want)
	}
}

func TestTheWorkingTransportIsRememberedForTheNextCall(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		serveFixture(t, w, "npu_units.json")
	})
	c := newTestClient(t, ts, Config{GatewayPort: closedPort(t)})

	for i := 0; i < 3; i++ {
		if _, err := c.NPUUnits(context.Background()); err != nil {
			t.Fatalf("reading the NPU units: %v", err)
		}
	}
	requests := ts.requests()
	if len(requests) != 3 {
		t.Fatalf("served %d requests, want 3", len(requests))
	}
	for i, req := range requests {
		if req.Host != GatewayVirtualHost {
			t.Errorf("request %d host = %q, want %q", i, req.Host, GatewayVirtualHost)
		}
	}
}

func TestTransportDirectNeverUsesAVirtualHost(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		serveFixture(t, w, "npu_units.json")
	})
	c := newTestClient(t, ts, Config{
		GatewayPort: ts.Listener.Addr().(*net.TCPAddr).Port,
		Transport:   TransportDirect,
	})

	if _, err := c.NPUUnits(context.Background()); err != nil {
		t.Fatalf("reading the NPU units: %v", err)
	}
	requests := ts.requests()
	if len(requests) != 1 {
		t.Fatalf("served %d requests, want 1", len(requests))
	}
	if requests[0].Host == GatewayVirtualHost {
		t.Error("a direct transport must not send a virtual host")
	}
}

// ------------------------------------------------------------- error shapes

func TestInBandBusyEnvelopeBecomesABusyError(t *testing.T) {
	// The device sends this as HTTP 200, so the code has to be read out of
	// the body.
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"code": 150004, "message": "The operation failed to complete."}`)
	})
	c := newTestClient(t, ts, Config{Transport: TransportVirtualHost})

	_, err := c.NPUUnits(context.Background())
	if err == nil {
		t.Fatal("a busy envelope must be an error")
	}
	var de *Error
	if !errors.As(err, &de) {
		t.Fatalf("the error is not a *device.Error: %v", err)
	}
	if de.Kind != KindBusy {
		t.Errorf("kind = %v, want %v", de.Kind, KindBusy)
	}
	if de.Code != busyCode {
		t.Errorf("code = %d, want %d", de.Code, busyCode)
	}
	if !errors.Is(err, ErrBusy) {
		t.Error("the error must match ErrBusy")
	}
	if got, want := de.Message, "The operation failed to complete."; got != want {
		t.Errorf("message = %q, want %q", got, want)
	}
}

func TestErrorEnvelopesAreRecognised(t *testing.T) {
	cases := []struct {
		name string
		body string
		code int
		text string
	}{
		{
			name: "flat code and message",
			body: `{"code": 400, "msg": "Error starting model."}`,
			code: 400,
			text: "Error starting model.",
		},
		{
			name: "nested error object",
			body: `{"error": {"code": 404, "message": "\"x\" is not loaded.", "type": "model_not_found"}}`,
			code: 404,
			text: "\"x\" is not loaded.",
		},
		{
			name: "app manager detail",
			body: `{"detail": "compose file invalid"}`,
			code: 0,
			text: "compose file invalid",
		},
		{
			name: "numeric string code",
			body: `{"code": "409", "message": "already loaded"}`,
			code: 409,
			text: "already loaded",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, http.StatusOK, tc.body)
			})
			c := newTestClient(t, ts, Config{Transport: TransportVirtualHost})

			_, err := c.NPUUnits(context.Background())
			if err == nil {
				t.Fatal("the envelope must be an error")
			}
			var de *Error
			if !errors.As(err, &de) {
				t.Fatalf("the error is not a *device.Error: %v", err)
			}
			if de.Kind != KindAPI {
				t.Errorf("kind = %v, want %v", de.Kind, KindAPI)
			}
			if de.Code != tc.code {
				t.Errorf("code = %d, want %d", de.Code, tc.code)
			}
			if de.Message != tc.text {
				t.Errorf("message = %q, want %q", de.Message, tc.text)
			}
			if !errors.Is(err, ErrAPI) {
				t.Error("the error must match ErrAPI")
			}
		})
	}
}

func TestSuccessEnvelopesAreNotErrors(t *testing.T) {
	// A code of zero means success, and a chat answer carries choices.
	for _, body := range []string{
		`{"code": 0, "msg": "ok", "log_id": "abc"}`,
		`{"choices": [{"message": {"content": "hi"}}]}`,
		`{"message": "start loading x", "progress": 0}`,
	} {
		ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, body)
		})
		c := newTestClient(t, ts, Config{Transport: TransportVirtualHost})

		if _, err := c.NPUUnits(context.Background()); err != nil {
			t.Errorf("the body %s must not be an error, got %v", body, err)
		}
	}
}

func TestMalformedJSONIsADecodeError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{not json at all"))
	})
	c := newTestClient(t, ts, Config{Transport: TransportVirtualHost})

	_, err := c.NPUUnits(context.Background())
	if err == nil {
		t.Fatal("a malformed body must be an error")
	}
	if !errors.Is(err, ErrDecode) {
		t.Errorf("the error must match ErrDecode, got %v", err)
	}
	var de *Error
	if errors.As(err, &de) && de.Kind != KindDecode {
		t.Errorf("kind = %v, want %v", de.Kind, KindDecode)
	}
}

func TestANonJSONBodyIsADecodeError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>not the device</html>"))
	})
	c := newTestClient(t, ts, Config{Transport: TransportVirtualHost})

	_, err := c.NPUUnits(context.Background())
	if !errors.Is(err, ErrDecode) {
		t.Errorf("the error must match ErrDecode, got %v", err)
	}
}

func TestAnEmptyBodyIsADecodeError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	c := newTestClient(t, ts, Config{Transport: TransportVirtualHost})

	_, err := c.NPUUnits(context.Background())
	if !errors.Is(err, ErrDecode) {
		t.Errorf("the error must match ErrDecode, got %v", err)
	}
}

func TestATypeChangeIsADecodeErrorRatherThanAWrongNumber(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"npu_total": "one hundred"}`)
	})
	c := newTestClient(t, ts, Config{Transport: TransportVirtualHost})

	_, err := c.NPUUnits(context.Background())
	if !errors.Is(err, ErrDecode) {
		t.Errorf("the error must match ErrDecode, got %v", err)
	}
}

func TestAnOversizedBodyIsRefused(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		blob := strings.Repeat("x", 4096)
		writeJSON(w, http.StatusOK, `{"pad":"`+blob+`"}`)
	})
	c := newTestClient(t, ts, Config{Transport: TransportVirtualHost, MaxBodyBytes: 512})

	_, err := c.NPUUnits(context.Background())
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("the error must match ErrTooLarge, got %v", err)
	}
	var de *Error
	if errors.As(err, &de) && de.Kind != KindTooLarge {
		t.Errorf("kind = %v, want %v", de.Kind, KindTooLarge)
	}
}

func TestTheBearerKeyNeverAppearsInAnError(t *testing.T) {
	const key = "example-secret-key"
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		// The device quotes the request that produced the error, and that
		// request carries the key.
		writeJSON(w, http.StatusBadRequest, `{"detail": "key `+key+` rejected"}`)
	})
	c := newTestClient(t, ts, Config{Key: key, Transport: TransportVirtualHost})

	_, err := c.NPUUnits(context.Background())
	if err == nil {
		t.Fatal("a 400 must be an error")
	}
	if strings.Contains(err.Error(), key) {
		t.Errorf("the error leaks the key: %v", err)
	}
	if !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("the error does not show the key was redacted: %v", err)
	}
}

func TestAnUnreachableDeviceIsItsOwnError(t *testing.T) {
	c, err := New(Config{
		Host:        "127.0.0.1",
		Port:        closedPort(t),
		GatewayPort: closedPort(t),
		Timeout:     2 * time.Second,
	})
	if err != nil {
		t.Fatalf("building the client: %v", err)
	}
	_, err = c.DeviceInfo(context.Background())
	if !errors.Is(err, ErrUnreachable) {
		t.Errorf("the error must match ErrUnreachable, got %v", err)
	}
	var de *Error
	if errors.As(err, &de) && !de.Retryable() {
		t.Error("an unreachable device must be retryable")
	}
}

// ----------------------------------------------------------------- lifecycle

func TestCancellationStopsAnInFlightRequest(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-r.Context().Done()
	})
	c := newTestClient(t, ts, Config{Timeout: 10 * time.Second})

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()

	_, err := c.DeviceInfo(ctx)
	if err == nil {
		t.Fatal("a canceled call must be an error")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("the error must match context.Canceled, got %v", err)
	}
	if !errors.Is(err, ErrCanceled) {
		t.Errorf("the error must match ErrCanceled, got %v", err)
	}
	var de *Error
	if errors.As(err, &de) && de.Kind != KindCanceled {
		t.Errorf("kind = %v, want %v", de.Kind, KindCanceled)
	}
}

func TestACallOutlivesItsTimeout(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		// Answer only once the client has given up, so the test does not
		// wait for a slow handler to finish.
		<-r.Context().Done()
	})
	c := newTestClient(t, ts, Config{Timeout: 40 * time.Millisecond})

	_, err := c.DeviceInfo(context.Background())
	if err == nil {
		t.Fatal("a call that ran out of time must be an error")
	}
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("the error must match ErrTimeout, got %v", err)
	}
	var de *Error
	if errors.As(err, &de) && de.Kind != KindTimeout {
		t.Errorf("kind = %v, want %v", de.Kind, KindTimeout)
	}
}

func TestACallerDeadlineIsHonoured(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	c := newTestClient(t, ts, Config{Timeout: 10 * time.Second})

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	_, err := c.DeviceInfo(ctx)
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("the error must match ErrTimeout, got %v", err)
	}
}

func TestTheInjectedHTTPClientIsUsed(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		serveFixture(t, w, "device_info.json")
	})
	injected := &http.Client{Timeout: 5 * time.Second}
	c := newTestClient(t, ts, Config{HTTPClient: injected})

	if _, err := c.DeviceInfo(context.Background()); err != nil {
		t.Fatalf("reading the device info: %v", err)
	}
	if c.httpClient != injected {
		t.Error("the injected client must be the one that is used")
	}
}

func TestANilContextDoesNotPanic(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		serveFixture(t, w, "device_info.json")
	})
	c := newTestClient(t, ts, Config{})

	//lint:ignore SA1012 the point of the test is that a nil context is tolerated
	if _, err := c.DeviceInfo(nil); err != nil { //nolint:staticcheck
		t.Fatalf("reading the device info: %v", err)
	}
}

// -------------------------------------------------------------- read only

func TestNoCallEverUsesAMutatingMethod(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pathDeviceJSON:
			serveFixture(t, w, "device.json")
		case pathDeviceInfo:
			serveFixture(t, w, "device_info.json")
		case pathSystemStatus:
			serveFixture(t, w, "system_status.json")
		case pathModels:
			serveFixture(t, w, "models.json")
		case pathModelsRunning:
			serveFixture(t, w, "running_models.json")
		case pathNPUUnits:
			serveFixture(t, w, "npu_units.json")
		case pathNPUStatus:
			serveFixture(t, w, "npu_status.json")
		case pathAppServices:
			serveFixture(t, w, "apps.json")
		case pathAppResourceUsage:
			serveFixture(t, w, "app_resource_usage.json")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	c := newTestClient(t, ts, Config{})
	c.discoveryPort = ts.Listener.Addr().(*net.TCPAddr).Port
	ctx := context.Background()

	if _, err := c.DeviceJSON(ctx); err != nil {
		t.Fatalf("reading the device identity: %v", err)
	}
	if _, err := c.DeviceInfo(ctx); err != nil {
		t.Fatalf("reading the device info: %v", err)
	}
	if _, err := c.SystemStatus(ctx); err != nil {
		t.Fatalf("reading the system status: %v", err)
	}
	if _, err := c.Models(ctx); err != nil {
		t.Fatalf("reading the models: %v", err)
	}
	if _, err := c.RunningModels(ctx); err != nil {
		t.Fatalf("reading the running models: %v", err)
	}
	if _, err := c.NPUUnits(ctx); err != nil {
		t.Fatalf("reading the NPU units: %v", err)
	}
	if _, err := c.NPUStatus(ctx); err != nil {
		t.Fatalf("reading the NPU status: %v", err)
	}
	if _, err := c.Apps(ctx); err != nil {
		t.Fatalf("reading the apps: %v", err)
	}
	if _, err := c.AppResourceUsage(ctx); err != nil {
		t.Fatalf("reading the app resource usage: %v", err)
	}

	requests := ts.requests()
	if len(requests) == 0 {
		t.Fatal("no request was made")
	}
	for i, req := range requests {
		if req.Method != http.MethodGet {
			t.Errorf("request %d used %q, only GET is allowed", i, req.Method)
		}
	}
}

// ----------------------------------------------------------------- decoding

func TestUnknownFieldsAreIgnored(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{
			"npu_total": 100,
			"npu_used": 20,
			"npu_available": 80,
			"models": [],
			"a_field_from_a_newer_firmware": {"nested": [1, 2, 3]},
			"another": "ignored"
		}`)
	})
	c := newTestClient(t, ts, Config{Transport: TransportVirtualHost})

	units, err := c.NPUUnits(context.Background())
	if err != nil {
		t.Fatalf("reading the NPU units: %v", err)
	}
	if units.Total != 100 || units.Used != 20 || units.Available != 80 {
		t.Errorf("the known fields were not read: %+v", units)
	}
}

func TestModelsAcceptTheBareArrayShape(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `[{"model_id": "example/one", "size": 5}]`)
	})
	c := newTestClient(t, ts, Config{Transport: TransportVirtualHost})

	models, err := c.Models(context.Background())
	if err != nil {
		t.Fatalf("reading the models: %v", err)
	}
	if len(models.Data) != 1 {
		t.Fatalf("read %d models, want 1", len(models.Data))
	}
	if models.Data[0].ModelID != "example/one" {
		t.Errorf("model id = %q, want %q", models.Data[0].ModelID, "example/one")
	}
}

func TestResourceUsageAcceptsBothRecordedShapes(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			name: "bare array",
			body: `[{"service_id": "example-chat", "total_memory_usage_bytes": 1024}]`,
		},
		{
			name: "data wrapper",
			body: `{"data": [{"service_id": "example-chat", "total_memory_usage_bytes": 1024}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, http.StatusOK, tc.body)
			})
			c := newTestClient(t, ts, Config{})

			usage, err := c.AppResourceUsage(context.Background())
			if err != nil {
				t.Fatalf("reading the resource usage: %v", err)
			}
			if len(usage) != 1 {
				t.Fatalf("read %d rows, want 1", len(usage))
			}
			if usage[0].ServiceID != "example-chat" {
				t.Errorf("service id = %q, want %q", usage[0].ServiceID, "example-chat")
			}
		})
	}
}

// --------------------------------------------------------------- concurrency

func TestTheClientIsSafeForConcurrentUse(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		serveFixture(t, w, "npu_units.json")
	})
	c := newTestClient(t, ts, Config{Transport: TransportVirtualHost})

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.NPUUnits(context.Background()); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("a concurrent call failed: %v", err)
	}
}

// ------------------------------------------------------------------- helpers

func TestErrorTextIsReadable(t *testing.T) {
	err := &Error{Op: "Models", Kind: KindHTTP, Status: 404, Code: 404, Message: "not found"}
	want := "device: Models: http (HTTP 404) (code 404): not found"
	if got := err.Error(); got != want {
		t.Errorf("error text = %q, want %q", got, want)
	}
}

func TestErrorUnwrapsToItsSentinelAndCause(t *testing.T) {
	cause := fmt.Errorf("the underlying problem")
	err := &Error{Op: "Models", Kind: KindTimeout, Err: cause}

	if !errors.Is(err, ErrTimeout) {
		t.Error("the error must match ErrTimeout")
	}
	if !errors.Is(err, cause) {
		t.Error("the error must match its cause")
	}
	if errors.Is(err, ErrHTTP) {
		t.Error("the error must not match an unrelated sentinel")
	}
}

func TestAsErrorFindsTheTypedError(t *testing.T) {
	var err error = &Error{Op: "Models", Kind: KindDecode}
	de, ok := AsError(err)
	if !ok {
		t.Fatal("AsError must find the typed error")
	}
	if de.Kind != KindDecode {
		t.Errorf("kind = %v, want %v", de.Kind, KindDecode)
	}
	if _, ok := AsError(errors.New("plain")); ok {
		t.Error("AsError must not claim a plain error")
	}
}

func TestTheEnvelopeReaderIgnoresPlainPayloads(t *testing.T) {
	for _, body := range []string{
		`[]`,
		`{"object": "list", "data": []}`,
		`{"total": 100, "used": 20}`,
		`null`,
		``,
		`not json`,
	} {
		if env := readEnvelope([]byte(body)); env != nil {
			t.Errorf("the body %s must not be read as an envelope, got %+v", body, env)
		}
	}
}

func TestFixtureFilesAreValidJSON(t *testing.T) {
	entries, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatalf("reading the fixture directory: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("there are no fixtures")
	}
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join("testdata", entry.Name()))
		if err != nil {
			t.Fatalf("reading %s: %v", entry.Name(), err)
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal(raw, &object); err != nil {
			// Some fixtures are arrays, which do not fit the map above.
			var list []json.RawMessage
			if err := json.Unmarshal(raw, &list); err != nil {
				t.Errorf("the fixture %s is not valid JSON: %v", entry.Name(), err)
			}
		}
	}
}

func TestWeeklyUsageFixedRoute(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "api.tiiny" || r.Method != "GET" || r.URL.RawQuery != "start_date=2026-12-07" {
			t.Error("wrong statistics route")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, "{}")
	})
	client := newTestClient(t, ts, Config{Key: "fixture"})
	for _, bad := range []string{"2026-12-08", "2026-12-07&x=1", "invalid"} {
		if _, err := client.WeeklyUsage(context.Background(), bad, false); err == nil {
			t.Error("accepted invalid week")
		}
	}
	for _, agents := range []bool{false, true} {
		if _, err := client.WeeklyUsage(context.Background(), "2026-12-07", agents); err != nil {
			t.Fatal(err)
		}
	}
	got := ts.requests()
	if len(got) != 2 || got[0].Path != "/api/v1/statistics/week_usage" || got[1].Path != "/api/v1/statistics/app_week_usage" {
		t.Fatal("unexpected upstream calls")
	}
}

func TestDesktopReportFiltersAndRestricts(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "api.tiiny" || r.URL.Path != "/api/v1/sys/storage" || r.Method != "GET" {
			t.Error("wrong storage route")
		}
		fmt.Fprint(w, `{"status":"warn","data":{"total_bytes":1024,"used_bytes":128,"remaining_bytes":896,"details":[{"name":"Other","size_bytes":128,"private":"omit"}],"extra":"omit"}}`)
	})
	client := newTestClient(t, ts, Config{})
	if _, err := client.DesktopReport(context.Background(), "../account"); err == nil {
		t.Fatal("invalid route accepted")
	}
	result, err := client.DesktopReport(context.Background(), "overview")
	raw, _ := json.Marshal(result)
	if err != nil || len(ts.requests()) != 1 || strings.Contains(string(raw), "omit") || !strings.Contains(string(raw), `"partial":true`) {
		t.Fatal("incorrect report", err, string(raw))
	}
}
