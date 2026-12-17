package bootgateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAppProxyPreservesWebUIAuthButStripsConsoleCookies(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, c := range r.Cookies() {
			if strings.HasPrefix(c.Name, "pc-") || strings.HasPrefix(c.Name, "maintenance-pc-") {
				t.Error("Console cookie forwarded")
			}
		}
		if c, e := r.Cookie("token"); e != nil || c.Value != "webui-session" {
			t.Error("WebUI session missing")
		}
		if r.Host != "pocket.test:8443" || r.Header.Get("X-Forwarded-Proto") != "https" {
			t.Error("external origin lost")
		}
		http.SetCookie(w, &http.Cookie{Name: "maintenance-pc-session", Value: "forged-fixture-session", Path: "/maintenance"})
		http.SetCookie(w, &http.Cookie{Name: "token", Value: "fresh-webui-session", Path: "/"})
		w.Write([]byte("webui"))
	}))
	defer target.Close()
	proxy, e := NewAppProxy(target.URL, func(h string) bool { return h == "pocket.test:8443" })
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("GET", "https://pocket.test:8443/", nil)
	r.Header.Set("Cookie", "pc-session=console-secret; pc-login=form-secret; maintenance-pc-session=fixture-maintenance-secret; maintenance-pc-login=fixture-form; token=webui-session")
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, r)
	body, _ := io.ReadAll(w.Result().Body)
	if w.Code != 200 || string(body) != "webui" {
		t.Fatal("proxy failed")
	}
	for _, c := range w.Result().Cookies() {
		if privateBrowserCookie(c.Name) {
			t.Fatal("WebUI can overwrite an administrative session cookie")
		}
	}
	if cookies := w.Result().Cookies(); len(cookies) != 1 || cookies[0].Name != "token" {
		t.Fatal("WebUI login cookie was not preserved")
	}
	for _, url := range []string{"http://evil.example", "http://127.0.0.1:8080/path", "http://" + "user:secret@127.0.0.1:8080"} {
		if _, e := NewAppProxy(url, func(string) bool { return true }); e == nil {
			t.Fatal("non-local origin accepted")
		}
	}
}

func TestAudioProxyKeepsOnlyItsIndependentCookieNamespace(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cookies := r.Cookies(); len(cookies) != 1 || cookies[0].Name != "pa-session" {
			t.Error("foreign cookies reached audio app")
		}
		for _, name := range []string{"pa-session", "pc-session", "maintenance-pc-session", "token"} {
			http.SetCookie(w, &http.Cookie{Name: name, Value: "fixture-value", Path: "/"})
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: fixture\n\n"))
	}))
	defer target.Close()
	h, e := NewAudioProxy(target.URL, func(host string) bool { return host == "pocket.test:8444" })
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("GET", "https://pocket.test:8444/speech/stream", nil)
	r.Header.Set("Cookie", "pc-session=console; maintenance-pc-session=recovery; token=webui; pa-session=audio")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || w.Body.String() != "data: fixture\n\n" {
		t.Fatal("stream was not forwarded")
	}
	if c := w.Result().Cookies(); len(c) != 1 || c[0].Name != "pa-session" {
		t.Fatal("audio could replace another application's cookie")
	}
}
