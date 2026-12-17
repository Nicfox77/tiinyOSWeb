package adminauth

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestOneShotPairing(t *testing.T) {
	c := testAuth(t).credential
	for _, tc := range []struct {
		name, remote, origin, key string
		want                      int
	}{
		{"valid", "192.0.2.2:1234", "", "private-test-key", 200},
		{"wrong-key", "192.0.2.2:1234", "", "wrong-key", 401},
		{"wifi", "192.168.1.2:1234", "", "private-test-key", 403},
		{"browser", "192.0.2.2:1234", "http://console.test", "private-test-key", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "private")
			done := make(chan struct{})
			h := pairingHandler(dir, "192.0.2.2", func(_ context.Context, key string) bool { return key == "private-test-key" }, done)
			raw, _ := json.Marshal(PairingPayload{Admin: c, OpenWebUI: map[string]string{"openai_api_key": "test-gateway-key", "webui_secret_key": "test-webui-secret"}})
			r := httptest.NewRequest("POST", "http://device/provision", bytes.NewReader(raw))
			r.RemoteAddr = tc.remote
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("Authorization", "Bearer "+tc.key)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status=%d body=%s", w.Code, w.Body)
			}
			if bytes.Contains(w.Body.Bytes(), []byte(tc.key)) {
				t.Fatal("key leaked in response")
			}
			if tc.want != 200 {
				if _, e := os.Stat(dir); !os.IsNotExist(e) {
					t.Fatal("failed auth wrote private files")
				}
				return
			}
			b, e := ReadPrivate(filepath.Join(dir, "device-key"))
			if e != nil || string(b) != tc.key {
				t.Fatal("key not provisioned privately", e)
			}
			if _, e := ReadPrivate(filepath.Join(dir, "open-webui.json")); e != nil {
				t.Fatal("app credentials not private", e)
			}
			if _, e = New(filepath.Join(dir, "admin.json"), []string{"http://device"}); e != nil {
				t.Fatal(e)
			}
			select {
			case <-done:
			default:
				t.Fatal("pairing did not complete")
			}
			if e = writePair(dir, c, "replacement"); e == nil {
				t.Fatal("existing private files overwritten")
			}
			b, _ = os.ReadFile(filepath.Join(dir, "device-key"))
			if string(b) != tc.key {
				t.Fatal("key changed")
			}
		})
	}
}
func TestPairingRequiresVerifierAndRegisteredConsole(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	h := pairingHandler(dir, "127.0.0.1", func(context.Context, string) bool { t.Fatal("uncredentialed request reached API"); return false }, make(chan struct{}))
	r := httptest.NewRequest("POST", "http://device/provision", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatal(w.Code)
	}
}
