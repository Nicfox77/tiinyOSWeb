package bootgateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"pocket-console/internal/adminauth"
)

type fakeDevice struct {
	mu       sync.Mutex
	state    string
	err      error
	unlock   func()
	calls    int
	password string
}

func (f *fakeDevice) State(context.Context) (State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return State{Storage: f.state, DeviceID: "test-device"}, nil
}
func (f *fakeDevice) Unlock(_ context.Context, password, id string) error {
	f.mu.Lock()
	f.calls++
	f.password = password
	err, hook := f.err, f.unlock
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	return err
}

func newGateway(t *testing.T, device Device, backend string) *Gateway {
	t.Helper()
	g, err := New(Config{Device: device, Backend: backend, AllowedHost: func(h string) bool { return h == "pocket.test:8090" }})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func browserForm(t *testing.T, g *Gateway) (*http.Cookie, string) {
	t.Helper()
	r := httptest.NewRequest("GET", "http://pocket.test:8090/unlock", nil)
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	match := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(w.Body.String())
	if len(match) != 2 {
		t.Fatalf("no CSRF form: %s", w.Body.String())
	}
	return w.Result().Cookies()[0], match[1]
}

func submit(g *Gateway, cookie *http.Cookie, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "http://pocket.test:8090/unlock/submit", strings.NewReader(url.Values{"csrf": {token}, "password": {"secret-password"}}.Encode()))
	r.Header.Set("Origin", "http://pocket.test:8090")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	return w
}

func TestLockedPageDoesNotNeedDocker(t *testing.T) {
	g := newGateway(t, &fakeDevice{state: "locked"}, "http://127.0.0.1:1")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, httptest.NewRequest("GET", "http://pocket.test:8090/", nil))
	if w.Code != 503 || !strings.Contains(w.Body.String(), "Tiiny device password") || w.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("locked page: %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/unlock/state", "/unlock/style.css", "/unlock/app.js", "/unlock/healthz"} {
		w = httptest.NewRecorder()
		g.ServeHTTP(w, httptest.NewRequest("GET", "http://pocket.test:8090"+path, nil))
		if w.Code != 200 {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
}

func TestUnlockAcceptedOrUnknownIsNotRepeated(t *testing.T) {
	for _, result := range []error{nil, ErrUnknown} {
		t.Run(map[bool]string{true: "unknown", false: "accepted"}[result != nil], func(t *testing.T) {
			d := &fakeDevice{state: "locked", err: result}
			g := newGateway(t, d, "http://127.0.0.1:1")
			cookie, token := browserForm(t, g)
			w := submit(g, cookie, token)
			if (result == nil && w.Code != 202) || (result != nil && w.Code != 502) {
				t.Fatalf("initial status %d", w.Code)
			}
			if strings.Contains(w.Body.String(), "secret-password") || strings.Contains(w.Body.String(), "auth_key") {
				t.Fatal("secret in response")
			}
			if got := submit(g, cookie, token).Code; got != 409 {
				t.Fatalf("duplicate status %d", got)
			}
			if d.calls != 1 || d.password != "secret-password" {
				t.Fatalf("unlock calls %d", d.calls)
			}
			w = httptest.NewRecorder()
			g.ServeHTTP(w, httptest.NewRequest("GET", "http://pocket.test:8090/unlock/state", nil))
			if !strings.Contains(w.Body.String(), `"storage":"pending"`) || strings.Contains(w.Body.String(), "test-device") {
				t.Fatalf("pending state: %s", w.Body.String())
			}
		})
	}
}

func TestWrongPasswordHasRateLimitAndExplicitRetry(t *testing.T) {
	d := &fakeDevice{state: "locked", err: ErrPassword}
	g := newGateway(t, d, "http://127.0.0.1:1")
	cookie, token := browserForm(t, g)
	for i := 0; i < 5; i++ {
		if got := submit(g, cookie, token).Code; got != 401 {
			t.Fatalf("attempt %d: %d", i, got)
		}
	}
	if got := submit(g, cookie, token).Code; got != 429 || d.calls != 5 {
		t.Fatalf("limit status %d; calls %d", got, d.calls)
	}
}

func TestConcurrentSubmissionsSendPasswordOnce(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	d := &fakeDevice{state: "locked", unlock: func() { close(entered); <-release }}
	g := newGateway(t, d, "http://127.0.0.1:1")
	cookie, token := browserForm(t, g)
	done := make(chan int, 1)
	go func() { done <- submit(g, cookie, token).Code }()
	<-entered
	if got := submit(g, cookie, token).Code; got != 409 {
		t.Fatalf("parallel request: %d", got)
	}
	close(release)
	if got := <-done; got != 202 {
		t.Fatalf("first request: %d", got)
	}
}

func TestInvalidRequestsNeverUnlockOrReachConsole(t *testing.T) {
	var proxyCalls atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { proxyCalls.Add(1) }))
	defer backend.Close()
	d := &fakeDevice{state: "locked"}
	g := newGateway(t, d, backend.URL)
	cookie, token := browserForm(t, g)
	for _, tc := range []struct{ method, path, host, origin, csrf string }{
		{"GET", "/unlock/submit", "pocket.test:8090", "", token},
		{"POST", "/unlock/submit", "evil.test:8090", "http://evil.test:8090", token},
		{"POST", "/unlock/submit", "pocket.test:8090", "http://evil.test:8090", token},
		{"POST", "/unlock/submit", "pocket.test:8090", "", token},
		{"POST", "/unlock/submit", "pocket.test:8090", "http://pocket.test:8090", "invalid"},
		{"POST", "/apps/action", "pocket.test:8090", "http://pocket.test:8090", token},
	} {
		r := httptest.NewRequest(tc.method, "http://"+tc.host+tc.path, strings.NewReader(url.Values{"csrf": {tc.csrf}, "password": {"secret-password"}}.Encode()))
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code < 400 {
			t.Fatalf("accepted invalid request: %+v", tc)
		}
	}
	if d.calls != 0 || proxyCalls.Load() != 0 {
		t.Fatal("invalid request had a side effect")
	}
}

func TestLockedUnlockingAndReadyState(t *testing.T) {
	var ready atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ready.Load() {
			w.WriteHeader(503)
			return
		}
		writeJSON(w, 200, map[string]string{"status": "ok", "mode": "live"})
	}))
	defer backend.Close()
	d := &fakeDevice{state: "locked"}
	g := newGateway(t, d, backend.URL)
	for _, tc := range []struct {
		state string
		ready bool
	}{{"locked", false}, {"unlocking", false}, {"unlocked", false}, {"unlocked", true}} {
		d.state = tc.state
		ready.Store(tc.ready)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, httptest.NewRequest("GET", "http://pocket.test:8090/unlock/state", nil))
		var answer struct {
			Storage string
			Ready   bool
		}
		if json.Unmarshal(w.Body.Bytes(), &answer) != nil || answer.Storage != tc.state || answer.Ready != tc.ready {
			t.Fatalf("transition %+v: %s", tc, w.Body.String())
		}
	}
}

func TestProxyPreservesConsoleLoginCSRFAndSessions(t *testing.T) {
	const password = "console-admin-fixture-password"
	file := filepath.Join(t.TempDir(), "private", "admin.json")
	if err := adminauth.Provision(file, password); err != nil {
		t.Fatal(err)
	}
	var protected http.Handler
	var mutations atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			writeJSON(w, 200, map[string]string{"status": "ok", "mode": "live"})
			return
		}
		protected.ServeHTTP(w, r)
	}))
	defer backend.Close()
	auth, err := adminauth.New(file, []string{backend.URL})
	if err != nil {
		t.Fatal(err)
	}
	protected = auth.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			mutations.Add(1)
		}
		if r.Header.Get("X-Forwarded-Host") != "" || r.Header.Get("Forwarded") != "" {
			t.Error("untrusted forwarded headers reached console")
		}
		writeJSON(w, 200, map[string]string{"csrf": auth.CSRF(r), "page": "console"})
	}))
	var publicHost string
	g, err := New(Config{Device: &fakeDevice{state: "unlocked"}, Backend: backend.URL, AllowedHost: func(h string) bool { return h == publicHost }})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(g)
	defer server.Close()
	u, _ := url.Parse(server.URL)
	publicHost = u.Host
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Get(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 303 || res.Header.Get("Location") != "/login" {
		t.Fatal("anonymous console access was not protected")
	}
	res, err = client.Get(server.URL + "/login")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	match := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindSubmatch(body)
	if len(match) != 2 {
		t.Fatalf("login page missing token: %s", body)
	}
	post := func(path, origin string, form url.Values) *http.Response {
		req, _ := http.NewRequest("POST", server.URL+path, strings.NewReader(form.Encode()))
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-Host", "evil.test")
		req.Header.Set("Forwarded", "host=evil.test")
		r, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	res = post("/login", server.URL, url.Values{"csrf": {string(match[1])}, "password": {password}})
	res.Body.Close()
	if res.StatusCode != 303 {
		t.Fatalf("proxied login status %d", res.StatusCode)
	}
	res, err = client.Get(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	var data struct{ CSRF, Page string }
	_ = json.NewDecoder(res.Body).Decode(&data)
	res.Body.Close()
	if res.StatusCode != 200 || data.CSRF == "" || data.Page != "console" {
		t.Fatal("authenticated session lost")
	}
	for _, tc := range []struct {
		origin, csrf string
		want         int
	}{{"http://evil.test", data.CSRF, 403}, {server.URL, "bad", 403}, {server.URL, data.CSRF, 200}} {
		res = post("/action", tc.origin, url.Values{"csrf": {tc.csrf}})
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Fatalf("action status %d want %d", res.StatusCode, tc.want)
		}
	}
	if mutations.Load() != 1 {
		t.Fatalf("console mutation count %d", mutations.Load())
	}
}

func TestLocalHostPolicyRejectsDNSRebindingAndWrongPorts(t *testing.T) {
	allow := LocalHostPolicy("8090", []string{"tiinyhost.local"})
	for host, want := range map[string]bool{"127.0.0.1:8090": true, "[::1]:8090": true, "tiinyhost.local:8090": true, "evil.test:8090": false, "127.0.0.1:80": false, "0.0.0.0:8090": false, "": false} {
		if allow(host) != want {
			t.Fatalf("host %q", host)
		}
	}
}

func TestAuthenticatedStartupWaitsForDeviceDataWithoutReplayingMutations(t *testing.T) {
	var ready atomic.Bool
	var mutations atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			writeJSON(w, 200, map[string]string{"status": "ok", "mode": "live"})
			return
		}
		if r.Method == http.MethodPost {
			mutations.Add(1)
			w.WriteHeader(503)
			return
		}
		if !ready.Load() {
			w.WriteHeader(503)
			_, _ = w.Write([]byte("device data unavailable"))
			return
		}
		_, _ = w.Write([]byte("overview ready"))
	}))
	defer backend.Close()
	g := newGateway(t, &fakeDevice{state: "unlocked"}, backend.URL)
	r := httptest.NewRequest("GET", "http://pocket.test:8090/", nil)
	r.Header.Set("Accept", "text/html")
	r.AddCookie(&http.Cookie{Name: "pc-session", Value: "fixture-session"})
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "/unlock/app.js") || strings.Contains(w.Body.String(), "device data unavailable") {
		t.Fatalf("startup page: %d %s", w.Code, w.Body.String())
	}
	for _, value := range []bool{false, true} {
		ready.Store(value)
		r = httptest.NewRequest("GET", "http://pocket.test:8090/unlock/state", nil)
		r.AddCookie(&http.Cookie{Name: "pc-session", Value: "fixture-session"})
		w = httptest.NewRecorder()
		g.ServeHTTP(w, r)
		var state struct{ Ready bool }
		_ = json.Unmarshal(w.Body.Bytes(), &state)
		if state.Ready != value {
			t.Fatalf("readiness did not follow actual overview: %s", w.Body.String())
		}
	}
	r = httptest.NewRequest("POST", "http://pocket.test:8090/action", strings.NewReader("csrf=fixture"))
	r.Header.Set("Origin", "http://pocket.test:8090")
	r.Header.Set("Accept", "text/html")
	w = httptest.NewRecorder()
	g.ServeHTTP(w, r)
	if w.Code != 503 || mutations.Load() != 1 || strings.Contains(w.Body.String(), "/unlock/app.js") {
		t.Fatalf("mutation was replaced or repeated: %d, %d", w.Code, mutations.Load())
	}
}

func TestConfigurationRejectsCredentialURLs(t *testing.T) {
	if _, err := NewNative("http://password@127.0.0.1:6666"); err == nil {
		t.Fatal("credential URL accepted")
	}
	if _, err := ListenPort("0.0.0.0:0"); err == nil {
		t.Fatal("zero port accepted")
	}
	if _, err := New(Config{}); err == nil {
		t.Fatal("empty config accepted")
	}
}

func TestHTTPSUnlockUsesSecureCookieAndExactOrigin(t *testing.T) {
	d := &fakeDevice{state: "locked"}
	g, err := New(Config{Device: d, Backend: "http://127.0.0.1:1", AllowedHost: LocalHostPolicy("443", []string{"tiiny-pocket.nodes.example.dev"})})
	if err != nil {
		t.Fatal(err)
	}
	base := "https://tiiny-pocket.nodes.example.dev"
	w := httptest.NewRecorder()
	g.ServeHTTP(w, httptest.NewRequest("GET", base+"/unlock", nil))
	if w.Code != 200 || len(w.Result().Cookies()) != 1 || !w.Result().Cookies()[0].Secure {
		t.Fatal("HTTPS unlock requires a secure cookie")
	}
	cookie := w.Result().Cookies()[0]
	match := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(w.Body.String())
	if len(match) != 2 {
		t.Fatal("missing CSRF token")
	}
	for _, origin := range []string{"http://tiiny-pocket.nodes.example.dev", "https://evil.example.dev", base} {
		r := httptest.NewRequest("POST", base+"/unlock/submit", strings.NewReader(url.Values{"csrf": {match[1]}, "password": {"fixture"}}.Encode()))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(cookie)
		w = httptest.NewRecorder()
		g.ServeHTTP(w, r)
		want := 403
		if origin == base {
			want = 202
		}
		if w.Code != want {
			t.Fatalf("origin %s: %d", origin, w.Code)
		}
	}
	if d.calls != 1 {
		t.Fatal("unexpected unlock calls")
	}
	policy := LocalHostPolicy("443", []string{"tiiny-pocket.nodes.example.dev"})
	if policy("tiiny-pocket.nodes.example.dev:8090") || policy("evil.example.dev") {
		t.Fatal("unconfigured origin accepted")
	}
}
