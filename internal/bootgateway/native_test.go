package bootgateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeUsesAuthdVirtualHostsAndDiscardsKey(t *testing.T) {
	var unlocks atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Error("native request was not POST")
		}
		switch r.URL.Path {
		case "/api/v1/connect":
			if r.Host != "auth.api.tiiny.local" {
				t.Error("wrong state virtual host")
			}
			writeJSON(w, 200, map[string]string{"data_state": "locked", "device_id": "serial-123", "private": "not-for-browser"})
		case "/api/v1/account/auth":
			unlocks.Add(1)
			if r.Host != "auth.api.tiiny" || r.Header.Get("x-device-id") != "serial-123" {
				t.Error("wrong unlock address")
			}
			var data map[string]string
			_ = json.NewDecoder(r.Body).Decode(&data)
			if data["password"] != "secret-password" || data["device_id"] != "serial-123" {
				t.Error("wrong unlock payload")
			}
			writeJSON(w, 200, map[string]string{"auth_key": "secret-administrative-key"})
		default:
			t.Error("unexpected native route")
		}
	}))
	defer server.Close()
	n, _ := NewNative(server.URL)
	s, err := n.State(context.Background())
	if err != nil || s.Storage != "locked" {
		t.Fatal("state failed")
	}
	if err = n.Unlock(context.Background(), "secret-password", s.DeviceID); err != nil {
		t.Fatal(err)
	}
	if unlocks.Load() != 1 {
		t.Fatal("unlock repeated")
	}
}

func TestNativeRefusalsAndUnexpectedBodiesNeverLeakSecrets(t *testing.T) {
	for _, tc := range []struct {
		code     int
		body     string
		password bool
	}{{403, `{"detail":"secret-password"}`, true}, {200, `{"auth_key":"secret-key",broken`, false}, {500, `secret-password secret-key`, false}, {200, strings.Repeat("s", 65537), false}} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.code); _, _ = w.Write([]byte(tc.body)) }))
		n, _ := NewNative(s.URL)
		err := n.Unlock(context.Background(), "secret-password", "serial")
		s.Close()
		if err == nil || errors.Is(err, ErrPassword) != tc.password {
			t.Fatalf("unexpected error %v", err)
		}
		if strings.Contains(err.Error(), "secret-") {
			t.Fatal("native error leaked a secret")
		}
	}
}

func TestNativeDoesNotFollowRedirectsOrRetryTimeouts(t *testing.T) {
	var destinationCalls atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { destinationCalls.Add(1) }))
	defer destination.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, destination.URL, 307) }))
	n, _ := NewNative(redirect.URL)
	if n.Unlock(context.Background(), "secret", "serial") == nil {
		t.Fatal("redirect accepted")
	}
	redirect.Close()
	if destinationCalls.Load() != 0 {
		t.Fatal("password was redirected")
	}
	var calls atomic.Int32
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); time.Sleep(100 * time.Millisecond) }))
	defer slow.Close()
	n, _ = NewNative(slow.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if n.Unlock(ctx, "secret", "serial") == nil {
		t.Fatal("timeout accepted")
	}
	if calls.Load() != 1 {
		t.Fatal("timed out mutation repeated")
	}
}
