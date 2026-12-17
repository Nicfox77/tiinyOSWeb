package appadmin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// recordedRequest is one request the test server saw.
type recordedRequest struct {
	Method string
	Path   string
	// Host is the Host header the client actually sent, which is what the
	// virtual host override changes.
	Host string
	// Header is the request's headers.
	Header http.Header
	// Body is the request body, read as text.
	Body string
}

// testServer is an httptest server that records what it was asked for.
type testServer struct {
	*httptest.Server
	mu   sync.Mutex
	seen []recordedRequest
}

// newTestServer starts a server that answers with the given handler and
// records every request.
func newTestServer(t *testing.T, handler http.HandlerFunc) *testServer {
	t.Helper()
	ts := &testServer{}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := make([]byte, 0)
		if r.Body != nil {
			buf := new(strings.Builder)
			_, _ = copyTo(buf, r)
			body = []byte(buf.String())
		}
		ts.mu.Lock()
		ts.seen = append(ts.seen, recordedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Host:   r.Host,
			Header: r.Header.Clone(),
			Body:   string(body),
		})
		ts.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts
}

// copyTo reads a request body into a builder.
func copyTo(b *strings.Builder, r *http.Request) (int64, error) {
	buf := make([]byte, 4096)
	var total int64
	for {
		n, err := r.Body.Read(buf)
		if n > 0 {
			b.Write(buf[:n])
			total += int64(n)
		}
		if err != nil {
			return total, nil
		}
	}
}

// requests returns the requests the server has served so far.
func (ts *testServer) requests() []recordedRequest {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	out := make([]recordedRequest, len(ts.seen))
	copy(out, ts.seen)
	return out
}

// last returns the most recent request.
func (ts *testServer) last(t *testing.T) recordedRequest {
	t.Helper()
	seen := ts.requests()
	if len(seen) == 0 {
		t.Fatal("the server was never asked for anything")
	}
	return seen[len(seen)-1]
}

// newTestClient builds a client pointed at the test server.
func newTestClient(t *testing.T, ts *testServer, cfg Config) *Client {
	t.Helper()
	cfg.BaseURL = ts.URL
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = ts.Client()
	}
	client, err := New(cfg)
	if err != nil {
		t.Fatalf("building the client: %v", err)
	}
	return client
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

// ---------------------------------------------------------------- addressing

func TestEveryCallCarriesTheAppManagerVirtualHost(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/status") {
			writeJSON(w, http.StatusOK, `{"status":"running"}`)
			return
		}
		writeJSON(w, http.StatusOK, "[]")
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	ctx := context.Background()
	if _, err := client.List(ctx); err != nil {
		t.Fatalf("listing: %v", err)
	}
	if _, err := client.ResourceUsage(ctx); err != nil {
		t.Fatalf("reading usage: %v", err)
	}
	if _, err := client.Status(ctx, "open-webui"); err != nil {
		t.Fatalf("reading status: %v", err)
	}

	seen := ts.requests()
	if len(seen) != 3 {
		t.Fatalf("the server saw %d requests, want 3", len(seen))
	}
	for _, request := range seen {
		if request.Host != AppsVirtualHost {
			t.Errorf("the request to %s carried Host %q, want %q",
				request.Path, request.Host, AppsVirtualHost)
		}
	}
}

func TestTheVirtualHostIsConfigurableButDefaultsToTheAppManager(t *testing.T) {
	client, err := New(Config{})
	if err != nil {
		t.Fatalf("building the client: %v", err)
	}
	if client.VirtualHost() != AppsVirtualHost {
		t.Errorf("the default virtual host is %q, want %q", client.VirtualHost(), AppsVirtualHost)
	}
	if client.BaseURL() != DefaultBaseURL {
		t.Errorf("the default base URL is %q, want %q", client.BaseURL(), DefaultBaseURL)
	}
}

func TestCallsUseTheDevicePaths(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/resource-usage") {
			writeJSON(w, http.StatusOK, "[]")
			return
		}
		writeJSON(w, http.StatusOK, "{}")
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	ctx := context.Background()
	if _, err := client.Get(ctx, "open-webui"); err != nil {
		t.Fatalf("getting: %v", err)
	}
	if _, err := client.Status(ctx, "open-webui"); err != nil {
		t.Fatalf("statusing: %v", err)
	}
	if _, err := client.ResourceUsage(ctx); err != nil {
		t.Fatalf("reading usage: %v", err)
	}
	if _, err := client.Start(ctx, "open-webui"); err != nil {
		t.Fatalf("starting: %v", err)
	}
	if _, err := client.Stop(ctx, "open-webui"); err != nil {
		t.Fatalf("stopping: %v", err)
	}
	if _, err := client.Remove(ctx, "open-webui"); err != nil {
		t.Fatalf("removing: %v", err)
	}

	want := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/services/open-webui"},
		{http.MethodGet, "/api/services/open-webui/status"},
		{http.MethodGet, "/api/services/resource-usage"},
		{http.MethodPost, "/api/services/open-webui/start"},
		{http.MethodPost, "/api/services/open-webui/stop"},
		{http.MethodDelete, "/api/services/open-webui"},
	}
	seen := ts.requests()
	if len(seen) != len(want) {
		t.Fatalf("the server saw %d requests, want %d", len(seen), len(want))
	}
	for i, expected := range want {
		if seen[i].Method != expected.method || seen[i].Path != expected.path {
			t.Errorf("request %d was %s %s, want %s %s",
				i, seen[i].Method, seen[i].Path, expected.method, expected.path)
		}
	}
}

func TestTheBearerKeyIsSentAndTheAuthorizationHeaderIsAbsentWithoutOne(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, "[]")
	})

	withKey := newTestClient(t, ts, Config{Key: "secret-key"})
	if _, err := withKey.List(context.Background()); err != nil {
		t.Fatalf("listing: %v", err)
	}
	if got := ts.last(t).Header.Get("Authorization"); got != "Bearer secret-key" {
		t.Errorf("the Authorization header is %q, want %q", got, "Bearer secret-key")
	}

	withoutKey := newTestClient(t, ts, Config{})
	if _, err := withoutKey.List(context.Background()); err != nil {
		t.Fatalf("listing: %v", err)
	}
	if got := ts.last(t).Header.Get("Authorization"); got != "" {
		t.Errorf("the Authorization header is %q, want it to be absent", got)
	}
}

// ------------------------------------------------------------------- reads

func TestListReadsTheServiceRegistry(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		serveFixture(t, w, "services.json")
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	services, err := client.List(context.Background())
	if err != nil {
		t.Fatalf("listing: %v", err)
	}
	if len(services) != 3 {
		t.Fatalf("the registry holds %d services, want 3", len(services))
	}
	if services[0].ID != "open-webui" || services[0].Status != "running" {
		t.Errorf("the first service is %+v, want the open-webui service", services[0])
	}
}

func TestListAcceptsTheDataWrapperShape(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"data":[{"id":"open-webui","status":"running"}]}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	services, err := client.List(context.Background())
	if err != nil {
		t.Fatalf("listing: %v", err)
	}
	if len(services) != 1 || services[0].ID != "open-webui" {
		t.Fatalf("the registry holds %+v, want one open-webui service", services)
	}
}

func TestGetReadsOneServiceWithItsComposeFile(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		serveFixture(t, w, "service_detail.json")
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	detail, err := client.Get(context.Background(), "open-webui")
	if err != nil {
		t.Fatalf("getting: %v", err)
	}
	if detail.ID != "open-webui" {
		t.Errorf("the service is %q, want open-webui", detail.ID)
	}
	if !strings.Contains(detail.ComposeFile, "open-webui") {
		t.Errorf("the compose file does not mention the service: %q", detail.ComposeFile)
	}
}

func TestStatusReadsTheRuntimeState(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		serveFixture(t, w, "service_status.json")
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	status, err := client.Status(context.Background(), "open-webui")
	if err != nil {
		t.Fatalf("reading status: %v", err)
	}
	if status.Status != "running" {
		t.Errorf("the status is %q, want running", status.Status)
	}
	if !status.Running() {
		t.Error("a running service must report itself as running")
	}
	if len(status.Raw()) == 0 {
		t.Error("the whole answer must be kept")
	}
}

func TestResourceUsageReadsTheSnapshot(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		serveFixture(t, w, "resource_usage.json")
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	usage, err := client.ResourceUsage(context.Background())
	if err != nil {
		t.Fatalf("reading usage: %v", err)
	}
	if len(usage) != 2 {
		t.Fatalf("the snapshot holds %d rows, want 2", len(usage))
	}
	if usage[0].TotalMemoryUsageBytes != 104857600 {
		t.Errorf("the first row uses %d bytes, want 104857600", usage[0].TotalMemoryUsageBytes)
	}
}

func TestSummaryMergesTheUsageIntoEveryService(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/services/resource-usage":
			serveFixture(t, w, "resource_usage.json")
		default:
			serveFixture(t, w, "services.json")
		}
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	rows, err := client.Summary(context.Background())
	if err != nil {
		t.Fatalf("summarising: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("the summary holds %d rows, want 3", len(rows))
	}
	if rows[0].MemoryBytes != 104857600 {
		t.Errorf("the first row uses %d bytes, want 104857600", rows[0].MemoryBytes)
	}
	// A service with no usage row still gets a row.
	if rows[1].Status != "stopped" {
		t.Errorf("the second row is %q, want stopped", rows[1].Status)
	}
	// A protected service is marked, so an interface can withhold the
	// destructive controls.
	if !rows[2].Reserved {
		t.Error("the vendor service must be marked as reserved")
	}
}

// ------------------------------------------------------------------ errors

func TestADeviceErrorSurfacesItsDetail(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusBadRequest, `{"detail":"compose file invalid"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	_, err := client.List(context.Background())
	if err == nil {
		t.Fatal("a device error must be reported")
	}
	var ae *Error
	if !errors.As(err, &ae) {
		t.Fatalf("the error is %T, want an *Error", err)
	}
	if ae.Kind != KindHTTP || ae.Status != http.StatusBadRequest {
		t.Errorf("the error is %+v, want an http error with status 400", ae)
	}
	if !strings.Contains(ae.Message, "compose file invalid") {
		t.Errorf("the message is %q, want the device's own text", ae.Message)
	}
}

func TestAnUnknownServiceIsANotFoundError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, `{"detail":"no such service"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	_, err := client.Get(context.Background(), "open-webui")
	if err == nil {
		t.Fatal("an unknown service must be reported")
	}
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("the error is %v, want a not found error", err)
	}
}

func TestARefusalInASuccessfulAnswerIsAnError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"success":false,"message":"the service is locked"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	result, err := client.Start(context.Background(), "open-webui")
	if err == nil {
		t.Fatal("a refusal must be reported")
	}
	if result != nil {
		t.Errorf("the result is %+v, want none", result)
	}
	if !strings.Contains(err.Error(), "the service is locked") {
		t.Errorf("the error is %q, want the device's own text", err.Error())
	}
}

func TestAMalformedAnswerIsADecodeError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, "not json at all")
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	_, err := client.List(context.Background())
	if err == nil {
		t.Fatal("a malformed answer must be reported")
	}
	if !errors.Is(err, ErrDecode) {
		t.Errorf("the error is %v, want a decode error", err)
	}
}

func TestAnOversizedAnswerIsRefused(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `["`+strings.Repeat("x", 4096)+`"]`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key", MaxBodyBytes: 128})

	_, err := client.List(context.Background())
	if err == nil {
		t.Fatal("an oversized answer must be refused")
	}
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("the error is %v, want a too large error", err)
	}
}

func TestAnUnreachableDeviceIsItsOwnError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {})
	client := newTestClient(t, ts, Config{Key: "secret-key"})
	ts.Close()

	_, err := client.List(context.Background())
	if err == nil {
		t.Fatal("an unreachable device must be reported")
	}
	if !errors.Is(err, ErrUnreachable) {
		t.Errorf("the error is %v, want an unreachable error", err)
	}
}

// ---------------------------------------------------------------- redaction

func TestTheBearerKeyNeverAppearsInAnError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusBadRequest, `{"detail":"key secret-key rejected"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	_, err := client.List(context.Background())
	if err == nil {
		t.Fatal("a device error must be reported")
	}
	if strings.Contains(err.Error(), "secret-key") {
		t.Errorf("the error %q carries the bearer key", err.Error())
	}
	if !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("the error %q does not show the key as redacted", err.Error())
	}
}

func TestTheBearerKeyNeverAppearsInATransportError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {})
	client := newTestClient(t, ts, Config{Key: "secret-key"})
	ts.Close()

	_, err := client.List(context.Background())
	if err == nil {
		t.Fatal("an unreachable device must be reported")
	}
	if strings.Contains(err.Error(), "secret-key") {
		t.Errorf("the error %q carries the bearer key", err.Error())
	}
}

func TestAnAppCredentialNeverAppearsInAnError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusBadRequest, `{"detail":"the compose file with tskey-auth-0123456789 is invalid"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	_, err := client.Install(context.Background(), InstallRequest{
		AppID:       "tailscale",
		ServiceID:   "tailscale",
		Credentials: map[string]string{CredentialTailscaleAuthKey: "tskey-auth-0123456789"},
	})
	if err == nil {
		t.Fatal("a device error must be reported")
	}
	if strings.Contains(err.Error(), "tskey-auth-0123456789") {
		t.Errorf("the error %q carries the app's own credential", err.Error())
	}
	if !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("the error %q does not show the credential as redacted", err.Error())
	}
}

// -------------------------------------------------------------- the timeout

// blockingHandler answers nothing until the request is abandoned.
func blockingHandler(w http.ResponseWriter, r *http.Request) {
	<-r.Context().Done()
}

func TestAStartThatRunsOutOfTimeIsAmbiguousAndNotAFailure(t *testing.T) {
	ts := newTestServer(t, blockingHandler)
	client := newTestClient(t, ts, Config{Key: "secret-key", StartTimeout: 50 * time.Millisecond})

	result, err := client.Start(context.Background(), "open-webui")
	if err != nil {
		t.Fatalf("a start that times out is not a failure: %v", err)
	}
	if !result.Ambiguous() {
		t.Errorf("the outcome is %v, want ambiguous", result.Outcome)
	}
	if result.Status != "unknown" {
		t.Errorf("the status is %q, want unknown", result.Status)
	}
	if !strings.Contains(strings.ToLower(result.Message), "status") {
		t.Errorf("the message %q must tell the caller to check the status", result.Message)
	}
}

func TestARemoveThatRunsOutOfTimeIsAmbiguous(t *testing.T) {
	ts := newTestServer(t, blockingHandler)
	client := newTestClient(t, ts, Config{
		Key:             "secret-key",
		MutationTimeout: 50 * time.Millisecond,
	})

	result, err := client.Remove(context.Background(), "open-webui")
	if err != nil {
		t.Fatalf("a removal that times out is not a failure: %v", err)
	}
	if !result.Ambiguous() {
		t.Errorf("the outcome is %v, want ambiguous", result.Outcome)
	}
}

func TestAnInstallThatRunsOutOfTimeIsAmbiguous(t *testing.T) {
	ts := newTestServer(t, blockingHandler)
	client := newTestClient(t, ts, Config{
		Key:             "secret-key",
		MutationTimeout: 50 * time.Millisecond,
	})

	result, err := client.Install(context.Background(), InstallRequest{
		AppID:       "tailscale",
		ServiceID:   "tailscale",
		Credentials: map[string]string{CredentialTailscaleAuthKey: "tskey-auth-0123456789"},
	})
	if err != nil {
		t.Fatalf("an install that times out is not a failure: %v", err)
	}
	if !result.Ambiguous() {
		t.Errorf("the outcome is %v, want ambiguous", result.Outcome)
	}
	if result.AppID != "tailscale" {
		t.Errorf("the result names the app %q, want tailscale", result.AppID)
	}
}

func TestAStartThatFailsForAnotherReasonIsStillAnError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusInternalServerError, `{"detail":"no such service"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	_, err := client.Start(context.Background(), "open-webui")
	if err == nil {
		t.Fatal("a refused start must be reported")
	}
	if errors.Is(err, ErrTimeout) {
		t.Errorf("the error is %v, want a refusal rather than a timeout", err)
	}
}

// -------------------------------------------------------------- installation

func TestAnInstallSendsTheCatalogComposeFile(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"id":"tailscale","name":"Tailscale","status":"stopped"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	result, err := client.Install(context.Background(), InstallRequest{
		AppID:       "tailscale",
		ServiceID:   "tailscale",
		Credentials: map[string]string{CredentialTailscaleAuthKey: "tskey-auth-0123456789"},
	})
	if err != nil {
		t.Fatalf("installing: %v", err)
	}
	if !result.Confirmed() {
		t.Errorf("the outcome is %v, want confirmed", result.Outcome)
	}

	request := ts.last(t)
	if request.Method != http.MethodPost || request.Path != "/api/services" {
		t.Fatalf("the install was %s %s, want POST /api/services", request.Method, request.Path)
	}

	var body map[string]any
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		t.Fatalf("the request body is not JSON: %v", err)
	}
	if body["id"] != "tailscale" {
		t.Errorf("the body names the service %v, want tailscale", body["id"])
	}
	if body["name"] != "Tailscale" {
		t.Errorf("the body names the service %v, want Tailscale", body["name"])
	}
	if _, ok := body["description"]; !ok {
		t.Error("the body must carry a description")
	}
	compose, ok := body["compose_file"].(string)
	if !ok {
		t.Fatalf("the body carries no compose file: %v", body)
	}
	if !strings.Contains(compose, "image: \"tailscale/tailscale:latest\"") {
		t.Errorf("the compose file does not name the image:\n%s", compose)
	}
	if !strings.Contains(compose, "container_name: \"wa-tailscale\"") {
		t.Errorf("the compose file does not name the container:\n%s", compose)
	}
	if !strings.Contains(compose, "/data/backend/ainode-apps/tailscale:/var/lib/tailscale") {
		t.Errorf("the compose file does not keep the state under the data root:\n%s", compose)
	}
}

func TestTheDeviceKeyNeverReachesTheComposeFile(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"id":"open-webui","status":"stopped"}`)
	})
	client := newTestClient(t, ts, Config{Key: "the-device-admin-key"})

	_, err := client.Install(context.Background(), InstallRequest{
		AppID:     "open-webui",
		ServiceID: "open-webui",
		Credentials: map[string]string{
			CredentialOpenAIKey:   "sk-live-abcdef",
			CredentialWebUISecret: "webui-secret-value",
		},
	})
	if err != nil {
		t.Fatalf("installing: %v", err)
	}

	request := ts.last(t)
	if strings.Contains(request.Body, "the-device-admin-key") {
		t.Errorf("the request body carries the device key:\n%s", request.Body)
	}
	if strings.Contains(request.Body, "Bearer") {
		t.Errorf("the request body carries an authorization header:\n%s", request.Body)
	}
}

func TestAnInstallDoesNotStartTheServiceOnItsOwn(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"id":"tailscale","status":"stopped"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	result, err := client.Install(context.Background(), InstallRequest{
		AppID:       "tailscale",
		ServiceID:   "tailscale",
		Credentials: map[string]string{CredentialTailscaleAuthKey: "tskey-auth-0123456789"},
	})
	if err != nil {
		t.Fatalf("installing: %v", err)
	}
	if result.Started {
		t.Error("an install must not start the service on its own")
	}
	for _, request := range ts.requests() {
		if strings.HasSuffix(request.Path, "/start") {
			t.Errorf("the install asked for a start: %s %s", request.Method, request.Path)
		}
	}
}

func TestAnInstallThatAsksForAStartAlsoStarts(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/start"):
			writeJSON(w, http.StatusOK, `{"success":true,"status":"running"}`)
		default:
			writeJSON(w, http.StatusOK, `{"id":"tailscale","status":"stopped"}`)
		}
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	result, err := client.Install(context.Background(), InstallRequest{
		AppID:       "tailscale",
		ServiceID:   "tailscale",
		Credentials: map[string]string{CredentialTailscaleAuthKey: "tskey-auth-0123456789"},
		Start:       true,
	})
	if err != nil {
		t.Fatalf("installing: %v", err)
	}
	if !result.Started {
		t.Errorf("the result is %+v, want the service started", result)
	}
	if result.Status != "running" {
		t.Errorf("the status is %q, want running", result.Status)
	}
}

func TestAnInstallOfAnUnknownAppIsRefusedLocally(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, "{}")
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	_, err := client.Install(context.Background(), InstallRequest{AppID: "something-else"})
	if err == nil {
		t.Fatal("an unknown app must be refused")
	}
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("the error is %v, want an invalid request error", err)
	}
	if len(ts.requests()) != 0 {
		t.Error("the device must not be asked for an unknown app")
	}
}

// ------------------------------------------------------------------ confirm

func TestConfirmInstalledWaitsForTheServiceToAppear(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		count := calls
		mu.Unlock()
		if count < 3 {
			writeJSON(w, http.StatusNotFound, `{"detail":"no such service"}`)
			return
		}
		writeJSON(w, http.StatusOK, `{"id":"open-webui","status":"running"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key", PollInterval: time.Millisecond})

	detail, err := client.ConfirmInstalled(context.Background(), "open-webui")
	if err != nil {
		t.Fatalf("confirming: %v", err)
	}
	if detail.ID != "open-webui" {
		t.Errorf("the service is %q, want open-webui", detail.ID)
	}
}

func TestConfirmAbsentWaitsForTheServiceToGo(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		count := calls
		mu.Unlock()
		if count < 3 {
			writeJSON(w, http.StatusOK, `{"id":"open-webui","status":"running"}`)
			return
		}
		writeJSON(w, http.StatusNotFound, `{"detail":"no such service"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key", PollInterval: time.Millisecond})

	gone, err := client.ConfirmAbsent(context.Background(), "open-webui")
	if err != nil {
		t.Fatalf("confirming: %v", err)
	}
	if !gone {
		t.Error("the service must be reported as gone")
	}
}

func TestConfirmRunningWaitsForTheServiceToRun(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		count := calls
		mu.Unlock()
		if count < 2 {
			writeJSON(w, http.StatusOK, `{"status":"created"}`)
			return
		}
		writeJSON(w, http.StatusOK, `{"status":"running","success":true}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key", PollInterval: time.Millisecond})

	status, err := client.ConfirmRunning(context.Background(), "open-webui")
	if err != nil {
		t.Fatalf("confirming: %v", err)
	}
	if !status.Running() {
		t.Errorf("the status is %q, want running", status.Status)
	}
}

func TestConfirmRunningGivesUpWhenTheContextEnds(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"status":"created"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key", PollInterval: time.Millisecond})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	_, err := client.ConfirmRunning(ctx, "open-webui")
	if err == nil {
		t.Fatal("a wait that ends must be reported")
	}
}

// ------------------------------------------------------------------ general

func TestNoReadEverUsesAMutatingMethod(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/status"):
			writeJSON(w, http.StatusOK, `{"status":"running"}`)
		case strings.HasSuffix(r.URL.Path, "/open-webui"):
			writeJSON(w, http.StatusOK, `{"id":"open-webui"}`)
		default:
			writeJSON(w, http.StatusOK, "[]")
		}
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	ctx := context.Background()
	if _, err := client.List(ctx); err != nil {
		t.Fatalf("listing: %v", err)
	}
	if _, err := client.ResourceUsage(ctx); err != nil {
		t.Fatalf("reading usage: %v", err)
	}
	if _, err := client.Status(ctx, "open-webui"); err != nil {
		t.Fatalf("reading status: %v", err)
	}
	if _, err := client.Get(ctx, "open-webui"); err != nil {
		t.Fatalf("getting: %v", err)
	}

	for _, request := range ts.requests() {
		if request.Method != http.MethodGet {
			t.Errorf("a read used %s", request.Method)
		}
	}
}

func TestTheClientIsSafeForConcurrentUse(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, "[]")
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := client.List(context.Background()); err != nil {
				t.Errorf("listing: %v", err)
			}
		}()
	}
	wg.Wait()
}

func TestANilContextDoesNotPanic(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, "[]")
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	//lint:ignore SA1012 the nil context is the case under test.
	if _, err := client.List(nil); err != nil {
		t.Fatalf("listing: %v", err)
	}
}

func TestTheFixtureFilesAreValidJSON(t *testing.T) {
	entries, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatalf("reading the fixtures: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("testdata", entry.Name()))
		if err != nil {
			t.Fatalf("reading %s: %v", entry.Name(), err)
		}
		if !json.Valid(raw) {
			t.Errorf("the fixture %s is not valid JSON", entry.Name())
		}
	}
}
