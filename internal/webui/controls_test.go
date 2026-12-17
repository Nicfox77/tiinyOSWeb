package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"pocket-console/internal/adminauth"
)

type controlFake struct{ writes, checks int }

const fixtureControlID = "Org/A%2FB +模型?x#z"

func (*controlFake) Models(context.Context) ModelCatalog {
	zero := 0.0
	return ModelCatalog{BudgetUsed: &zero, Installed: []ControlModel{{ID: fixtureControlID, Name: "Fixture <script>", Kind: "Embedding", Capabilities: "embedding", Cost: "30", Action: "load", Status: "absent"}}, Budget: "0 / 100 used"}
}
func (m *controlFake) ModelAction(_ context.Context, id, action string) error {
	if id != fixtureControlID || action != "load" {
		panic("confirmation target changed")
	}
	m.writes++
	return nil
}
func (*controlFake) Settings(context.Context) DeviceSettings {
	return DeviceSettings{WiFi: []Field{{Label: "Network", Value: "Simulated test network"}, {Label: "Status", Value: "Connected (simulated)"}}, Firmware: []Field{{Label: "Installed (device information)", Value: "fixture-1"}, {Label: "Available", Value: "fixture-2"}, {Label: "Prepared version", Value: "Not reported"}}, Account: []Field{{Label: "Storage state", Value: "unlocked (simulated)"}}}
}
func (m *controlFake) CheckUpdates(context.Context) error { m.checks++; return nil }
func TestControlRoutesRequireSessionFreshTicketAndCSRF(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	path := filepath.Join(dir, "admin.json")
	const password = "control-fixture-password-only"
	if err := adminauth.Provision(path, password); err != nil {
		t.Fatal(err)
	}
	auth, err := adminauth.New(path, []string{"http://console.test"})
	if err != nil {
		t.Fatal(err)
	}
	m := &controlFake{}
	renderer := t.TempDir()
	if err := os.WriteFile(filepath.Join(renderer, "index.html"), []byte("<head></head>"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{ModelStoreDir: renderer, Auth: auth, Provider: NewLiveProvider(liveFake{}, "127.0.0.1"), ModelManager: m, SettingsManager: m})
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	call := func(method, path string, form url.Values, cookie *http.Cookie, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://console.test"+path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	login := func() (*http.Cookie, string) {
		w := call("GET", "/login", nil, nil, "")
		csrf := csrfPattern.FindStringSubmatch(w.Body.String())[1]
		w = call("POST", "/login", url.Values{"password": {password}, "csrf": {csrf}}, w.Result().Cookies()[0], "http://console.test")
		for _, c := range w.Result().Cookies() {
			if c.Name == "pc-session" {
				w = call("GET", "/models", nil, c, "")
				return c, csrfPattern.FindStringSubmatch(w.Body.String())[1]
			}
		}
		t.Fatal("login failed")
		return nil, ""
	}
	for _, path := range []string{"/models", "/models/store/", "/models/store/state", "/models/store/assets/private.js", "/settings", "/partials/model-controls", "/controls/confirm?area=models"} {
		if w := call("GET", path, nil, nil, ""); w.Code != 303 {
			t.Fatal("anonymous control read", path, w.Code)
		}
	}
	cookie, csrf := login()
	cookie2, csrf2 := login()
	if w := call("GET", "/models/store/", nil, cookie, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "/static/js/model-store.js") {
		t.Fatal("renderer bootstrap", w.Code)
	}
	if w := call("GET", "/models/store/state", nil, cookie, ""); w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"action":"load"`) {
		t.Fatal("state contract", w.Code, w.Body.String())
	}
	confirmPath := "/controls/confirm?area=models&action=load&id=" + url.QueryEscape(fixtureControlID)
	ticketPattern := regexp.MustCompile(`name="ticket" value="([^"]+)"`)
	getForm := func() url.Values {
		w := call("GET", confirmPath, nil, cookie, "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		ticket := ticketPattern.FindStringSubmatch(w.Body.String())[1]
		return url.Values{"id": {fixtureControlID}, "action": {"load"}, "area": {"models"}, "csrf": {csrf}, "ticket": {ticket}}
	}
	form := getForm()
	s.observe = true
	if w := call("POST", "/controls/action", form, cookie, "http://console.test"); w.Code != 403 || m.writes != 0 || !strings.Contains(w.Body.String(), "Observation mode") {
		t.Fatal("observe mode allowed a confirmed change", w.Code)
	}
	s.observe = false
	for _, origin := range []string{"", "http://evil.test", "null"} {
		if w := call("POST", "/controls/action", form, cookie, origin); w.Code != 403 {
			t.Fatal("origin bypass", w.Code)
		}
	}
	form.Set("csrf", "wrong")
	if w := call("POST", "/controls/action", form, cookie, "http://console.test"); w.Code != 403 {
		t.Fatal("CSRF bypass")
	}
	form.Set("csrf", csrf)
	if w := call("POST", "/controls/action", form, nil, "http://console.test"); w.Code != 401 {
		t.Fatal("anonymous mutation")
	}
	if w := call("POST", "/controls/action", form, cookie, "http://console.test"); w.Code != 303 || m.writes != 1 {
		t.Fatal("confirmed mutation", w.Code, m.writes)
	}
	if w := call("POST", "/controls/action", form, cookie, "http://console.test"); w.Code != 400 || m.writes != 1 {
		t.Fatal("ticket replay")
	}
	form = getForm()
	form.Set("id", "another")
	if call("POST", "/controls/action", form, cookie, "http://console.test").Code != 400 {
		t.Fatal("target substitution")
	}
	form = getForm()
	form.Set("csrf", csrf2)
	if call("POST", "/controls/action", form, cookie2, "http://console.test").Code != 400 {
		t.Fatal("session substitution")
	}
	form = getForm()
	entry := s.confirmations.entries[form.Get("ticket")]
	entry.Expires = time.Now().Add(-time.Second)
	s.confirmations.entries[form.Get("ticket")] = entry
	if call("POST", "/controls/action", form, cookie, "http://console.test").Code != 400 {
		t.Fatal("expired confirmation")
	}
	for _, area := range []string{"models", "settings"} {
		for _, action := range []string{"install", "prepare", "wifi", "password", "download", "delete"} {
			if call("GET", "/controls/confirm?area="+area+"&action="+action+"&id=firmware", nil, cookie, "").Code != 403 {
				t.Fatal("disabled action exposed")
			}
		}
	}
	w := call("GET", "/controls/confirm?area=settings&action=check&id=firmware", nil, cookie, "")
	ticket := ticketPattern.FindStringSubmatch(w.Body.String())[1]
	f := url.Values{"area": {"settings"}, "action": {"check"}, "id": {"firmware"}, "csrf": {csrf}, "ticket": {ticket}, "confirmed": {"yes"}}
	if call("POST", "/controls/action", f, cookie, "http://console.test").Code != 303 || m.checks != 1 {
		t.Fatal("confirmed check")
	}
	if call("POST", "/controls/action", f, cookie, "http://console.test").Code != 400 || m.checks != 1 {
		t.Fatal("check replay")
	}
	w = call("GET", "/models", nil, cookie, "")
	if strings.Contains(w.Body.String(), "Fixture <script>") {
		t.Fatal("device metadata not escaped")
	}
	// JSON admission supports a single click without a confirmation page or
	// checkbox. It must remain read-only and preserve all ticket boundaries.
	r := httptest.NewRequest("GET", "http://console.test"+confirmPath, nil)
	r.Header.Set("Accept", "application/json")
	r.AddCookie(cookie)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var admission map[string]string
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &admission) != nil || admission["ticket"] == "" || admission["id"] != fixtureControlID || m.writes != 1 {
		t.Fatal("JSON admission changed state or omitted the exact target", w.Code)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("operation admission must not be cached")
	}
	f = url.Values{}
	for k, value := range admission {
		f.Set(k, value)
	}
	if w = call("POST", "/controls/action", f, cookie, "http://console.test"); w.Code != 303 || m.writes != 2 {
		t.Fatal("single-click operation failed", w.Code)
	}
	if w = call("POST", "/controls/action", f, cookie, "http://console.test"); w.Code != 400 || m.writes != 2 {
		t.Fatal("single-click operation replayed", w.Code)
	}
	form = getForm()
	postJSON := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://console.test/controls/action", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "http://console.test")
		r.Header.Set("Accept", "application/json")
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	form.Set("csrf", "invalid")
	if w := postJSON(); w.Code != 403 || m.writes != 2 {
		t.Fatal("preview CSRF bypass", w.Code)
	}
	form.Set("csrf", csrf)
	if w := postJSON(); w.Code != 202 || !strings.Contains(w.Body.String(), `"accepted":true`) || m.writes != 3 {
		t.Fatal("preview action", w.Code, w.Body.String())
	}
	if w := postJSON(); w.Code != 400 || m.writes != 3 {
		t.Fatal("preview replay", w.Code)
	}
	for _, path := range []string{"/models/speech", "/speech/voices", "/speech/results", "/static/js/speech.js"} {
		if w = call("GET", path, nil, cookie, ""); w.Code != 404 {
			t.Fatal("speech remains in management console", path, w.Code)
		}
	}
	if w = call("POST", "/speech/generate", url.Values{"csrf": {csrf}}, cookie, "http://console.test"); w.Code != 404 {
		t.Fatal("retired speech action remains", w.Code)
	}
}
func TestControlDemoAndUnauthenticatedInjectionCannotWrite(t *testing.T) {
	m := &controlFake{}
	s, err := New(Options{ModelManager: m, SettingsManager: m})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ method, path string }{{"GET", "/controls/confirm?area=models&action=load&id=x"}, {"POST", "/controls/action"}, {"GET", "/partials/model-controls"}} {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != 403 {
			t.Fatal("demo administration exposed", w.Code)
		}
	}
	if m.writes != 0 || m.checks != 0 {
		t.Fatal("demo device write")
	}
}
