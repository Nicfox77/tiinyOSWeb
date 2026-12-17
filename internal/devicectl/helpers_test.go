package devicectl

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	// Query is the raw query string of the request.
	Query string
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
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		ts.mu.Lock()
		ts.seen = append(ts.seen, recordedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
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

// requests returns the requests the server saw.
func (ts *testServer) requests() []recordedRequest {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return append([]recordedRequest(nil), ts.seen...)
}

// count returns how many requests the server saw.
func (ts *testServer) count() int {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return len(ts.seen)
}

// paths returns the paths of the requests the server saw.
func (ts *testServer) paths() []string {
	out := []string{}
	for _, request := range ts.requests() {
		out = append(out, request.Path)
	}
	return out
}

// writeJSON answers with a JSON body.
func writeJSON(w http.ResponseWriter, status int, payload any) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, "encode", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(encoded)
}

// writeRaw answers with a body that is not JSON.
func writeRaw(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

// newTestClient builds a client that talks to the given server.
func newTestClient(t *testing.T, ts *testServer, mutate func(*Config)) *Client {
	t.Helper()
	cfg := Config{
		BaseURL:      ts.URL,
		Key:          "device-secret",
		Timeout:      2 * time.Second,
		MaxBodyBytes: 1 << 20,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	client, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return client
}

// firmwareReply is a firmware status answer in the shape the device sends.
func firmwareReply(state, current, target string) map[string]any {
	return map[string]any{
		"error_code": "0",
		"data": map[string]any{
			"current_version":   current,
			"available_version": target,
			"update_available":  current != target,
			"state_machine": map[string]any{
				"global_status": map[string]any{
					"current_status": state,
					"target_version": target,
				},
				"prepare_version":  preparedVersionFor(state, target),
				"overall_progress": 0,
				"error_message":    "",
				"versions":         map[string]any{},
			},
		},
	}
}

// preparedVersionFor names the version a prepared state holds.
func preparedVersionFor(state, target string) string {
	if state == "prepared" {
		return target
	}
	return ""
}

// bodyField reads one field of a JSON body that was recorded.
func bodyField(t *testing.T, body, name string) any {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal([]byte(body), &fields); err != nil {
		t.Fatalf("the request body is not JSON: %v (%s)", err, body)
	}
	return fields[name]
}

// containsSecret reports whether a text holds a secret.
func containsSecret(text, secret string) bool {
	return secret != "" && strings.Contains(text, secret)
}

// portOf reads the port of an address.
func portOf(t *testing.T, raw string) int {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("the address %q is not an address: %v", raw, err)
	}
	port := parsed.Port()
	if port == "" {
		t.Fatalf("the address %q has no port", raw)
	}
	number, err := strconv.Atoi(port)
	if err != nil {
		t.Fatalf("the port %q is not a number: %v", port, err)
	}
	return number
}
