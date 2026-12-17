package main

import (
	"net/http"
	"net/http/httptest"
	"pocket-console/internal/site"
	"testing"
)

func TestPrivateComfy(t *testing.T) {
	location = site.Config{Host: "box.example.org", Address: "100.86.0.2", Network: "100.86.0.0/16"}
	authority := location.Host + ":9444"
	origin := location.Origin("9444")
	for _, tc := range []struct {
		ip, host, method, source string
		code                     int
	}{
		{"192.168.1.2", authority, "GET", "", 403},
		{"100.86.0.1", "other.example", "GET", "", 403},
		{"100.86.0.1", authority, "POST", "https://other.example", 403},
		{"100.86.0.1", authority, "GET", "", 401},
		{"100.86.0.1", authority, "POST", origin, 401},
	} {
		r := httptest.NewRequest(tc.method, origin+"/prompt", nil)
		r.RemoteAddr = tc.ip + ":1000"
		r.Host = tc.host
		r.Header.Set("Origin", tc.source)
		w := httptest.NewRecorder()
		browser(w, r)
		if w.Code != tc.code {
			t.Errorf("%+v got %d", tc, w.Code)
		}
	}
}
func TestImageOnly(t *testing.T) {
	for _, path := range []string{"/v1/chat/completions", "/v1/video/generate", "/v1/image/generate?foo=1", "/v1/models"} {
		r := httptest.NewRequest("POST", path, nil)
		r.RemoteAddr = appIP + ":8329"
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		relay(w, r)
		if w.Code != 403 {
			t.Fatal(path, w.Code)
		}
	}
}
func TestCookieIsolation(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("credential passed to app")
		}
		w.Header().Set("Set-Cookie", "pc-session=bad")
		w.Header().Set("Access-Control-Allow-Origin", "*")
	}))
	defer s.Close()
	r := httptest.NewRequest("GET", "/api/system_stats", nil)
	r.Header.Set("Authorization", "Bearer sample")
	r.Header.Set("Cookie", "pc-session=test")
	w := httptest.NewRecorder()
	forward(w, r, s.URL, "")
	if w.Code != 200 || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal(w.Code)
	}
}
