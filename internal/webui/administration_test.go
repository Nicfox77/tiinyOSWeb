package webui

import (
	"context"
	"errors"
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

type failedAdministrationProvider struct{}

func (failedAdministrationProvider) Snapshot(context.Context) (Snapshot, error) {
	return Snapshot{}, errors.New("credential unavailable")
}
func (failedAdministrationProvider) Describe() string { return "Unavailable" }

type administrationRecoveryFake struct{ repairs int }

func (*administrationRecoveryFake) Administration(_ context.Context, section string, _ bool) Administration {
	return Administration{Section: section, PasswordReady: true}
}
func (*administrationRecoveryFake) GatewayKey() (string, error) {
	return "fixture-application-key", nil
}
func (f *administrationRecoveryFake) AdminAction(_ context.Context, r AdminRequest) (string, error) {
	if r.Action != "device-repair" || r.Current != "working-fixture-password" {
		return "", errors.New("bad action")
	}
	f.repairs++
	return "paired", nil
}
func TestRepairIsAccessibleWithoutDeviceSnapshotAndCannotReplay(t *testing.T) {
	dir := t.TempDir()
	_ = os.Chmod(dir, 0700)
	path := filepath.Join(dir, "admin.json")
	password := "administration-test-password"
	if e := adminauth.Provision(path, password); e != nil {
		t.Fatal(e)
	}
	auth, e := adminauth.New(path, []string{"http://console.test"})
	if e != nil {
		t.Fatal(e)
	}
	manager := &administrationRecoveryFake{}
	ui, e := New(Options{Auth: auth, Provider: failedAdministrationProvider{}, AdministrationManager: manager})
	if e != nil {
		t.Fatal(e)
	}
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
		ui.Handler().ServeHTTP(w, r)
		return w
	}
	w := call("GET", "/login", nil, nil)
	csrf := csrfPattern.FindStringSubmatch(w.Body.String())[1]
	w = call("POST", "/login", url.Values{"csrf": {csrf}, "password": {password}}, w.Result().Cookies()[0])
	var cookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "pc-session" {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("login failed")
	}
	w = call("GET", "/settings/account", nil, cookie)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Re-pair managed device access") || !strings.Contains(w.Body.String(), "Device status is unavailable") {
		t.Fatal("repair hidden by invalid device access", w.Code)
	}
	csrf = csrfPattern.FindStringSubmatch(w.Body.String())[1]
	ticket := regexp.MustCompile(`name="action" value="device-repair"><input type="hidden" name="ticket" value="([^"]+)"`).FindStringSubmatch(w.Body.String())
	if len(ticket) != 2 {
		t.Fatal("repair ticket missing")
	}
	if strings.Contains(w.Body.String(), `type="checkbox" name="confirmed"`) {
		t.Fatal("redundant confirmation checkbox returned")
	}
	form := url.Values{"section": {"account"}, "action": {"device-repair"}, "ticket": {ticket[1]}, "csrf": {csrf}, "current": {"working-fixture-password"}}
	if w = call("POST", "/administration/action", form, cookie); w.Code != 303 || manager.repairs != 1 {
		t.Fatal("repair unavailable", w.Code)
	}
	if w = call("POST", "/administration/action", form, cookie); w.Code != 400 || manager.repairs != 1 {
		t.Fatal("repair was replayed", w.Code)
	}
}
