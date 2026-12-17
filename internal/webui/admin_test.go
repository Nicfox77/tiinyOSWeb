package webui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"pocket-console/internal/adminauth"
)

type managerFake struct{ calls []string }

func (*managerFake) Catalog() []GalleryApp {
	return []GalleryApp{{ID: "open-webui", Name: "Open WebUI"}, {ID: "tailscale", Name: "Tailscale"}}
}
func (m *managerFake) Action(_ context.Context, id, action string) (AppResult, error) {
	m.calls = append(m.calls, action+":"+id)
	return AppResult{Message: "Operation accepted; status checked."}, nil
}

var csrfPattern = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func TestAdministrativeUIRequiresSessionCSRFAndConfirmation(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	path := filepath.Join(dir, "admin.json")
	const password = "only-a-test-password-not-a-secret"
	if e := adminauth.Provision(path, password); e != nil {
		t.Fatal(e)
	}
	auth, e := adminauth.New(path, []string{"http://console.test"})
	if e != nil {
		t.Fatal(e)
	}
	manager := &managerFake{}
	s, e := New(Options{Provider: NewLiveProvider(liveFake{}, "127.0.0.1"), Auth: auth, AppManager: manager})
	if e != nil {
		t.Fatal(e)
	}
	h := s.Handler()
	call := func(method, path string, form url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://console.test"+path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if method == "POST" {
			r.Header.Set("Origin", "http://console.test")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := call("POST", "/apps/action", url.Values{"id": {"open-webui"}, "action": {"remove"}, "confirm": {"remove:open-webui"}}, nil); w.Code != 401 {
		t.Fatalf("unauthenticated action: %d", w.Code)
	}
	w := call("GET", "/login", nil, nil)
	cookie := w.Result().Cookies()[0]
	csrf := csrfPattern.FindStringSubmatch(w.Body.String())[1]
	w = call("POST", "/login", url.Values{"password": {password}, "csrf": {csrf}}, cookie)
	if w.Code != 303 {
		t.Fatal("login failed", w.Code)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == "pc-session" {
			cookie = c
		}
	}
	w = call("GET", "/apps/confirm?id=open-webui&action=remove", nil, cookie)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	csrf = csrfPattern.FindStringSubmatch(w.Body.String())[1]
	if !strings.Contains(w.Body.String(), "persistent data directory and named volumes must be preserved") {
		t.Fatal("missing preservation warning")
	}
	for _, id := range []string{"pocket-console", "ainode-local-models", "ainode-pocket", "ainode-job-123"} {
		if w := call("GET", "/apps/confirm?id="+id+"&action=remove", nil, cookie); w.Code != 403 {
			t.Errorf("core/self not protected: %s %d", id, w.Code)
		}
	}
	for _, f := range []url.Values{
		{"id": {"open-webui"}, "action": {"remove"}, "confirm": {"remove:open-webui"}},
		{"id": {"open-webui"}, "action": {"remove"}, "csrf": {csrf}},
		{"id": {"open-webui"}, "action": {"remove"}, "csrf": {csrf}, "confirm": {"stop:open-webui"}},
	} {
		w = call("POST", "/apps/action", f, cookie)
		if w.Code < 400 {
			t.Fatal("mutation bypassed explicit protection")
		}
	}
	if len(manager.calls) != 0 {
		t.Fatal("unconfirmed action executed")
	}
	w = call("POST", "/apps/action", url.Values{"id": {"open-webui"}, "action": {"remove"}, "csrf": {csrf}, "confirm": {"remove:open-webui"}}, cookie)
	if w.Code != 200 || len(manager.calls) != 1 || manager.calls[0] != "remove:open-webui" {
		t.Fatal("confirmed action failed", w.Code, manager.calls)
	}
}
func TestAppAdminUnavailableByDefault(t *testing.T) {
	s, e := New(Options{})
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct{ method, path string }{{"GET", "/apps/confirm?id=open-webui&action=install"}, {"POST", "/apps/action"}} {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != 403 {
			t.Fatalf("administration not denied: %d", w.Code)
		}
	}
}
