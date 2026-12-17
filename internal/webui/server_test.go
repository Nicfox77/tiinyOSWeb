package webui

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// failingProvider is a Provider that always fails, used to check the error
// path of the pages.
type failingProvider struct{}

func (failingProvider) Describe() string { return "unavailable" }

func (failingProvider) Snapshot(context.Context) (Snapshot, error) {
	return Snapshot{}, context.DeadlineExceeded
}

func newTestServer(t *testing.T) http.Handler {
	t.Helper()
	server, err := New(Options{Provider: NewSampleProvider(), Version: "test"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return server.Handler()
}

func request(t *testing.T, handler http.Handler, method, path string, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestPagesRender(t *testing.T) {
	handler := newTestServer(t)

	cases := []struct {
		path    string
		title   string
		nav     string
		markers []string
	}{
		{
			path:  "/",
			title: "Overview · Pocket Console",
			nav:   "overview",
			markers: []string{
				"Tiiny Pocket",
				"Online",
				"198.51.100.7",
				"Uptime",
				"Models loaded",
				"Apps running",
				"Storage used",
				"Device info",
				"Quick actions",
				"Open Chat",
				"Upload Model",
				"Install App",
				"Check Updates",
				"Recent models",
				"Installed apps",
			},
		},
		{
			path:  "/models",
			title: "Models · Pocket Console",
			nav:   "models",
			markers: []string{
				"Model library",
				"qwen2.5-1.5b-instruct",
				"llama3.2-3b-instruct",
				"Model store",
			},
		},
		{
			path:  "/apps",
			title: "Apps · Pocket Console",
			nav:   "apps",
			markers: []string{
				"Installed apps",
				"Open WebUI",
				"ComfyUI",
				"Catalogue",
			},
		},
		{
			path:  "/network",
			title: "Network · Pocket Console",
			nav:   "network",
			markers: []string{
				"Interfaces",
				"usb0",
				"wlan0",
				"Reaching the device",
				"Default gateway",
				"Resolvers",
			},
		},
		{
			path:  "/settings",
			title: "Settings · Pocket Console",
			nav:   "settings",
			markers: []string{
				"Appearance",
				"System",
				"Light",
				"Dark",
				"Device identity",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			rec := request(t, handler, http.MethodGet, tc.path, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
			}
			if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
				t.Errorf("Content-Type = %q, want text/html", got)
			}
			body := rec.Body.String()
			if !strings.Contains(body, "<title>"+tc.title) {
				t.Errorf("body does not contain title %q", tc.title)
			}
			for _, marker := range tc.markers {
				if !strings.Contains(body, marker) {
					t.Errorf("body does not contain %q", marker)
				}
			}
			if !strings.Contains(body, `aria-current="page"`) {
				t.Error("body has no aria-current marker for the active navigation item")
			}
			if !strings.Contains(body, "Preview build") {
				t.Error("body does not mark the page as a preview build")
			}
			if !strings.Contains(body, "sample data") {
				t.Error("body does not state that the values are sample data")
			}
		})
	}
}

func TestNavigationHasFiveItems(t *testing.T) {
	handler := newTestServer(t)
	for _, path := range []string{"/", "/models", "/apps", "/network", "/settings"} {
		rec := request(t, handler, http.MethodGet, path, "")
		body := rec.Body.String()
		if got := strings.Count(body, `class="nav-link"`); got != 5 {
			t.Errorf("%s: nav-link count = %d, want 5", path, got)
		}
		for _, label := range []string{">Overview<", ">Models<", ">Apps<", ">Network<", ">Settings<"} {
			if !strings.Contains(body, label) {
				t.Errorf("%s: navigation is missing %s", path, label)
			}
		}
	}
}

func TestActiveNavigationItem(t *testing.T) {
	handler := newTestServer(t)
	cases := map[string]string{
		"/":         `href="/" aria-current="page"`,
		"/models":   `href="/models" aria-current="page"`,
		"/apps":     `href="/apps" aria-current="page"`,
		"/network":  `href="/network" aria-current="page"`,
		"/settings": `href="/settings" aria-current="page"`,
	}
	for path, want := range cases {
		rec := request(t, handler, http.MethodGet, path, "")
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: body does not contain %q", path, want)
		}
	}
}

func TestNotFoundPage(t *testing.T) {
	handler := newTestServer(t)
	rec := request(t, handler, http.MethodGet, "/does-not-exist", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Page not found") {
		t.Error("body does not contain the not found heading")
	}
	if !strings.Contains(body, "/does-not-exist") {
		t.Error("body does not echo the requested path")
	}
}

func TestHealthEndpoint(t *testing.T) {
	handler := newTestServer(t)
	rec := request(t, handler, http.MethodGet, "/healthz", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	body := rec.Body.String()
	for _, want := range []string{`"status":"ok"`, `"mode":"preview"`, `"source"`} {
		if !strings.Contains(body, want) {
			t.Errorf("health body %q does not contain %q", body, want)
		}
	}
}

func TestStaticAssetsAreServed(t *testing.T) {
	handler := newTestServer(t)
	cases := []struct {
		path        string
		contentType string
		minLength   int
	}{
		{"/static/css/app.css", "text/css", 1000},
		{"/static/js/app.js", "javascript", 1000},
		{"/static/js/htmx.min.js", "javascript", 1000},
		{"/static/img/favicon.svg", "image/svg+xml", 100},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			rec := request(t, handler, http.MethodGet, tc.path, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
			}
			if got := rec.Header().Get("Content-Type"); !strings.Contains(got, tc.contentType) {
				t.Errorf("Content-Type = %q, want it to contain %q", got, tc.contentType)
			}
			if rec.Body.Len() < tc.minLength {
				t.Errorf("body length = %d, want at least %d", rec.Body.Len(), tc.minLength)
			}
		})
	}
}

// TestNoExternalAssetReferences guards the offline promise: the console must
// never point a browser at a CDN or any other third party host.
func TestNoExternalAssetReferences(t *testing.T) {
	handler := newTestServer(t)
	paths := []string{"/", "/models", "/apps", "/network", "/settings"}
	paths = append(paths, "/static/css/app.css", "/static/js/app.js", "/static/js/htmx.min.js", "/static/img/favicon.svg")

	for _, path := range paths {
		rec := request(t, handler, http.MethodGet, path, "")
		body := rec.Body.String()
		// The SVG namespace declaration is a URI, not a network reference.
		body = strings.ReplaceAll(body, "http://www.w3.org/2000/svg", "")
		body = strings.ReplaceAll(body, "https://www.w3.org/2000/svg", "")
		for _, marker := range []string{"http://", "https://", "//unpkg.com", "//cdn.", "integrity="} {
			if strings.Contains(body, marker) {
				t.Errorf("%s references the external marker %q", path, marker)
			}
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	handler := newTestServer(t)
	rec := request(t, handler, http.MethodGet, "/", "")
	headers := rec.Header()

	csp := headers.Get("Content-Security-Policy")
	if csp == "" {
		t.Fatal("no Content-Security-Policy header")
	}
	for _, want := range []string{"default-src 'none'", "script-src 'self' 'nonce-", "style-src 'self'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("Content-Security-Policy %q does not contain %q", csp, want)
		}
	}
	if strings.Contains(csp, "'unsafe-eval'") || strings.Contains(csp, "'unsafe-inline'") {
		t.Errorf("Content-Security-Policy is too permissive: %q", csp)
	}

	if got := headers.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := headers.Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options = %q, want DENY", got)
	}
	if got := headers.Get("Referrer-Policy"); got != "same-origin" {
		t.Errorf("Referrer-Policy = %q, want same-origin", got)
	}

	// The inline theme bootstrap must carry the nonce from the header.
	nonce := ""
	for _, field := range strings.Split(csp, ";") {
		field = strings.TrimSpace(field)
		if strings.HasPrefix(field, "script-src") {
			parts := strings.Fields(field)
			for _, part := range parts {
				if strings.HasPrefix(part, "'nonce-") {
					nonce = strings.Trim(part, "'")
					nonce = strings.TrimPrefix(nonce, "nonce-")
				}
			}
		}
	}
	if nonce == "" {
		t.Fatal("no nonce in the content security policy")
	}
	// The document is compared after unescaping, so the check holds even if a
	// nonce ever needs an HTML escape to be written into the attribute.
	if !strings.Contains(html.UnescapeString(rec.Body.String()), `nonce="`+nonce+`"`) {
		t.Error("the inline script does not use the nonce from the header")
	}
}

func TestQuickActionFragment(t *testing.T) {
	handler := newTestServer(t)
	for _, action := range []string{"open-chat", "upload-model", "install-app", "check-updates"} {
		t.Run(action, func(t *testing.T) {
			rec := request(t, handler, http.MethodPost, "/partials/action", "action="+action)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
			}
			body := rec.Body.String()
			if !strings.Contains(body, "action-result") {
				t.Error("fragment does not contain the result element")
			}
			if !strings.Contains(body, "no device connection") {
				t.Error("fragment does not state that no device is connected")
			}
		})
	}
}

func TestQuickActionRejectsUnknownAction(t *testing.T) {
	handler := newTestServer(t)
	rec := request(t, handler, http.MethodPost, "/partials/action", "action=delete-everything")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

func TestQuickActionIsPostOnly(t *testing.T) {
	handler := newTestServer(t)
	rec := request(t, handler, http.MethodGet, "/partials/action", "")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
	}
}

func TestModelsFragmentFilters(t *testing.T) {
	handler := newTestServer(t)

	rec := request(t, handler, http.MethodGet, "/partials/models?q=whisper", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "whisper-base") {
		t.Error("filtered fragment does not contain the matching model")
	}
	if strings.Contains(body, "qwen2.5") {
		t.Error("filtered fragment contains a model that does not match")
	}

	rec = request(t, handler, http.MethodGet, "/partials/models?q=nothing-matches", "")
	if !strings.Contains(rec.Body.String(), "No model matches") {
		t.Error("empty result does not explain that nothing matched")
	}
}

func TestModelsPageFiltersWithoutJavaScript(t *testing.T) {
	handler := newTestServer(t)
	rec := request(t, handler, http.MethodGet, "/models?q=whisper", "")
	body := rec.Body.String()
	if !strings.Contains(body, "whisper-base") {
		t.Error("page does not contain the matching model")
	}
	if strings.Contains(body, "qwen2.5") {
		t.Error("page contains a model that does not match the query")
	}
}

func TestThemeCookieRoundTrip(t *testing.T) {
	handler := newTestServer(t)

	rec := request(t, handler, http.MethodGet, "/settings?theme=dark", "")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	cookies := rec.Result().Cookies()
	var theme *http.Cookie
	for _, cookie := range cookies {
		if cookie.Name == themeCookie {
			theme = cookie
		}
	}
	if theme == nil {
		t.Fatalf("no %s cookie was set", themeCookie)
	}
	if theme.Value != "dark" {
		t.Errorf("cookie value = %q, want dark", theme.Value)
	}
	if !theme.HttpOnly {
		t.Error("cookie should be HttpOnly")
	}

	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	req.AddCookie(theme)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `data-theme="dark"`) {
		t.Error("the stored theme was not applied to the document")
	}
}

func TestThemeCookieIgnoresUnknownValue(t *testing.T) {
	handler := newTestServer(t)
	rec := request(t, handler, http.MethodGet, "/settings?theme=neon", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Error("an unknown theme value should not set a cookie")
	}
}

func TestDefaultThemeFollowsTheSystem(t *testing.T) {
	handler := newTestServer(t)
	rec := request(t, handler, http.MethodGet, "/", "")
	body := rec.Body.String()
	if !strings.Contains(body, `data-theme-pref="system"`) {
		t.Error("a first visit does not default to the system preference")
	}
	if !strings.Contains(body, "prefers-color-scheme: dark") {
		t.Error("the page does not read the operating system preference")
	}
	if !strings.Contains(body, "pocket-console.theme") {
		t.Error("the page does not read the stored preference")
	}
}

func TestProviderErrorRendersErrorPage(t *testing.T) {
	server, err := New(Options{Provider: failingProvider{}, Version: "test"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	handler := server.Handler()
	rec := request(t, handler, http.MethodGet, "/", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
	if !strings.Contains(rec.Body.String(), "Device data unavailable") {
		t.Error("the error page heading is missing")
	}
}

func TestMethodNotAllowedOnPages(t *testing.T) {
	handler := newTestServer(t)
	rec := request(t, handler, http.MethodPost, "/models", "")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
	}
}
