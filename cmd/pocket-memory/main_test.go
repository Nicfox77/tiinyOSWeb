package main

import (
	"net/http"
	"net/http/httptest"
	"pocket-console/internal/site"
	"strings"
	"testing"
)

func TestAgentScope(t *testing.T) {
	for _, pair := range []struct {
		path  string
		allow bool
	}{
		{"/memories", true}, {"/memories/recall", true}, {"/reflect", true}, {"/files/retain", false}, {"/memories/../config", false}, {"/memories?bank=x", false}, {"/%6demories", false}} {
		req := httptest.NewRequest("POST", "/v1/default/banks/pocket"+pair.path, nil)
		req.Header.Set("Content-Type", "application/json")
		if agentRequest(req) != pair.allow {
			t.Error(pair.path)
		}
		req.Method = "DELETE"
		if agentRequest(req) {
			t.Fatal("deletion allowed")
		}
	}
}
func TestPrivate(t *testing.T) {
	location = site.Config{Host: "box.example.org", Address: "100.86.0.2", Network: "100.86.0.0/16", Guest: "10.42.0.1", GuestNetwork: "10.42.0.0/24"}
	host := location.Host
	for _, peer := range []string{"192.168.1.2:1234", "100.86.0.4:1234", "10.42.0.2:9999"} {
		r := httptest.NewRequest("GET", "https://"+host+":9443/", nil)
		r.RemoteAddr = peer
		w := httptest.NewRecorder()
		access(w, r)
		if w.Code != 401 && w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
	resp := &http.Response{Header: http.Header{}}
	resp.Header.Set("Set-Cookie", "pc-session=other")
	resp.Header.Set("Access-Control-Allow-Origin", "*")
	filter(resp)
	if resp.Header.Get("Set-Cookie") != "" || resp.Header.Get("Access-Control-Allow-Origin") != "" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors") {
		t.Fatal("headers")
	}
}
