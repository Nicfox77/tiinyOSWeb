package adminauth

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testPassword = "test-only-password-32-characters!"

func TestUploadBudgetIsScopedToOneAuthenticatedRoute(t *testing.T) {
	a := testAuth(t)
	a.FormLimit("/speech/generate", 8<<20)
	cookie, csrf := login(t, a)
	h := a.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	form := url.Values{"csrf": {csrf}, "text": {strings.Repeat("x", 30000)}}
	if w := request(h, "POST", "/speech/generate", form, cookie); w.Code != 204 {
		t.Fatal("speech budget unavailable", w.Code)
	}
	if w := request(h, "POST", "/administration/action", form, cookie); w.Code != 400 {
		t.Fatal("upload budget widened ordinary administration", w.Code)
	}
	form.Set("csrf", "wrong")
	if w := request(h, "POST", "/speech/generate", form, cookie); w.Code != 403 {
		t.Fatal("large form bypassed CSRF", w.Code)
	}
	if w := request(h, "POST", "/speech/generate", form); w.Code != 401 {
		t.Fatal("anonymous upload accepted", w.Code)
	}
}

func testAuth(t *testing.T) *Auth {
	t.Helper()
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	p := filepath.Join(dir, "admin.json")
	if e := Provision(p, testPassword); e != nil {
		t.Fatal(e)
	}
	a, e := New(p, []string{"http://console.test"})
	if e != nil {
		t.Fatal(e)
	}
	return a
}
func request(h http.Handler, method, path string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	var body string
	if form != nil {
		body = form.Encode()
	}
	r := httptest.NewRequest(method, "http://console.test"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if method == "POST" {
		r.Header.Set("Origin", "http://console.test")
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func login(t *testing.T, a *Auth) (*http.Cookie, string) {
	t.Helper()
	h := a.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	w := request(h, "GET", "/login", nil)
	c := w.Result().Cookies()[0]
	w = request(h, "POST", "/login", url.Values{"csrf": {c.Value}, "password": {testPassword}}, c)
	if w.Code != 303 {
		t.Fatalf("login: %d", w.Code)
	}
	var s *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookie {
			s = c
		}
	}
	if s == nil {
		t.Fatal("missing session")
	}
	r := httptest.NewRequest("GET", "http://console.test/", nil)
	r.AddCookie(s)
	return s, a.CSRF(r)
}
func TestProtection(t *testing.T) {
	a := testAuth(t)
	calls := 0
	h := a.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(204) }))
	for _, path := range []string{"/", "/apps", "/admin/future", "/partials/models"} {
		w := request(h, "GET", path, nil)
		if w.Code != 303 {
			t.Fatalf("unguarded %s: %d", path, w.Code)
		}
	}
	if calls != 0 {
		t.Fatal("unauthenticated request reached UI")
	}
	s, csrf := login(t, a)
	if !s.HttpOnly || s.SameSite != http.SameSiteStrictMode || s.MaxAge != 28800 {
		t.Fatal("weak session cookie")
	}
	for _, tc := range []struct {
		token, origin, host string
		status              int
	}{
		{csrf, "http://console.test", "console.test", 204},
		{"", "http://console.test", "console.test", 403},
		{"incorrect", "http://console.test", "console.test", 403},
		{csrf, "http://evil.test", "console.test", 403},
		{csrf, "", "console.test", 403},
		{csrf, "http://console.test", "evil.test", 403},
	} {
		r := httptest.NewRequest("POST", "http://console.test/apps/action", strings.NewReader(url.Values{"csrf": {tc.token}}.Encode()))
		r.Host = tc.host
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(s)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("origin=%q host=%q token=%q: %d", tc.origin, tc.host, tc.token, w.Code)
		}
	}
	w := request(h, "POST", "/logout", url.Values{"csrf": {csrf}}, s)
	if w.Code != 303 {
		t.Fatal(w.Code)
	}
	if w = request(h, "GET", "/apps", nil, s); w.Code != 303 {
		t.Fatal("logout did not revoke session")
	}
}
func TestLoginRateLimitAndExpiry(t *testing.T) {
	a := testAuth(t)
	h := a.Handler(http.NotFoundHandler())
	w := request(h, "GET", "/login", nil)
	c := w.Result().Cookies()[0]
	for i := 0; i < 6; i++ {
		w = request(h, "POST", "/login", url.Values{"csrf": {c.Value}, "password": {"wrong"}}, c)
		want := 401
		if i == 5 {
			want = 429
		}
		if w.Code != want {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	a.attempts = map[string]attempts{}
	s, _ := login(t, a)
	a.sessions[digest(s.Value)] = session{expires: time.Now().Add(-time.Second)}
	if w = request(h, "GET", "/", nil, s); w.Code != 303 {
		t.Fatal("expired session accepted")
	}
}
func TestProvisionPrivateAndExclusive(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	p := filepath.Join(dir, "admin.json")
	if e := Provision(p, "short"); e == nil {
		t.Fatal("short password accepted")
	}
	if e := Provision(p, testPassword); e != nil {
		t.Fatal(e)
	}
	raw, _ := os.ReadFile(p)
	if strings.Contains(string(raw), testPassword) {
		t.Fatal("plaintext password saved")
	}
	if e := Provision(p, testPassword); e == nil {
		t.Fatal("overwrote credentials")
	}
	os.Chmod(p, 0644)
	if _, e := New(p, []string{"http://console.test"}); e == nil {
		t.Fatal("public credential accepted")
	}
	os.Chmod(p, 0600)
	link := filepath.Join(dir, "symlink")
	os.Symlink(p, link)
	if _, e := ReadPrivate(link); e == nil {
		t.Fatal("symlink accepted")
	}
}
func TestHTTPSAndOriginValidation(t *testing.T) {
	a := testAuth(t)
	a.secure = true
	w := httptest.NewRecorder()
	a.setCookie(w, sessionCookie, "test", 60)
	if !w.Result().Cookies()[0].Secure {
		t.Fatal("HTTPS cookie lacks Secure")
	}
	for _, o := range []string{"", "http://" + "user:secret@console.test", "http://console.test/path", "http://console.test?q=x", "https://console.test#x"} {
		dir := t.TempDir()
		os.Chmod(dir, 0700)
		p := filepath.Join(dir, "admin")
		Provision(p, testPassword)
		if _, e := New(p, []string{o}); e == nil {
			t.Errorf("invalid origin accepted %q", o)
		}
	}
}
