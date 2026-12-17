package importsvc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrivateBridgeCredentialsAndNoRedirect(t *testing.T) {
	calls := 0
	key := strings.Repeat("k", 40)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("credentials followed redirect") }))
	defer remote.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer "+key || r.URL.Path != "/api/console-imports" {
			t.Error("incorrect private request")
		}
		if r.Method == "GET" {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"available":true}`))
			return
		}
		var body struct {
			Action string `json:"action"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if body.Action == "redirect" {
			http.Redirect(w, r, remote.URL, 302)
			return
		}
		w.WriteHeader(400)
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": "Refused " + key}})
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "imports.json")
	write := func(endpoint string, mode os.FileMode) {
		raw, _ := json.Marshal(map[string]string{"url": endpoint, "key": key})
		os.WriteFile(path, raw, 0600)
		os.Chmod(path, mode)
	}
	write(server.URL, 0600)
	c, e := FromFile(path)
	if e != nil {
		t.Fatal(e)
	}
	if raw, e := c.Snapshot(context.Background()); e != nil || !strings.Contains(string(raw), "true") {
		t.Fatal(e, string(raw))
	}
	if _, e := c.Call(context.Background(), "refuse", nil); e == nil || strings.Contains(e.Error(), key) {
		t.Fatal("error leaked credentials", e)
	}
	if _, e := c.Call(context.Background(), "redirect", nil); e == nil {
		t.Fatal("redirect accepted")
	}
	if calls != 3 {
		t.Fatal(calls)
	}
	write(server.URL, 0644)
	if _, e := FromFile(path); e == nil {
		t.Fatal("public configuration accepted")
	}
	for _, endpoint := range []string{"https://127.0.0.1", "http://example.com", "http://127.0.0.1/path", "http://user@127.0.0.1"} {
		write(endpoint, 0600)
		if _, e := FromFile(path); e == nil {
			t.Fatal(endpoint)
		}
	}
}
