package devicectl

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNewRejectsUnusableConfiguration(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
	}{
		{"a scheme that is not http", Config{BaseURL: "ftp://127.0.0.1"}},
		{"an address without a host", Config{BaseURL: "http://"}},
		{"a negative read budget", Config{BaseURL: "http://127.0.0.1", Timeout: -time.Second}},
		{"a negative command budget", Config{BaseURL: "http://127.0.0.1", MutationTimeout: -time.Second}},
		{"a negative body cap", Config{BaseURL: "http://127.0.0.1", MaxBodyBytes: -1}},
		{"a poll interval that is negative", Config{BaseURL: "http://127.0.0.1", PollInterval: -time.Second}},
		{"a firmware port that is not a port", Config{BaseURL: "http://127.0.0.1", FirmwarePort: 70000}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if _, err := New(test.cfg); err == nil {
				t.Fatal("New accepted a configuration it should have refused")
			}
		})
	}
}

func TestNewUsesTheDefaults(t *testing.T) {
	client, err := New(Config{BaseURL: "http://127.0.0.1:80"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if client.BaseURL() != "http://127.0.0.1:80" {
		t.Fatalf("the base address is %q", client.BaseURL())
	}
	if client.timeout != DefaultTimeout {
		t.Fatalf("the read budget is %s", client.timeout)
	}
	if client.mutationTimeout != DefaultMutationTimeout {
		t.Fatalf("the command budget is %s", client.mutationTimeout)
	}
	if client.firmwarePort != DefaultFirmwarePort {
		t.Fatalf("the firmware port is %d", client.firmwarePort)
	}
	if client.maxBody != DefaultMaxBodyBytes {
		t.Fatalf("the body cap is %d", client.maxBody)
	}
}

func TestTheVirtualHostIsSentAsTheHostHeader(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": true})
	})
	client := newTestClient(t, ts, nil)

	if _, err := client.WiFiStatus(context.Background()); err != nil {
		t.Fatalf("WiFiStatus: %v", err)
	}

	requests := ts.requests()
	if len(requests) != 1 {
		t.Fatalf("the server saw %d requests", len(requests))
	}
	if requests[0].Host != WiFiVirtualHost {
		t.Fatalf("the host header is %q, want %q", requests[0].Host, WiFiVirtualHost)
	}
	if requests[0].Method != http.MethodGet {
		t.Fatalf("the method is %q", requests[0].Method)
	}
}

func TestTheFirmwareServiceIsCalledOnItsOwnPort(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, firmwareReply("idle", "0.1.33", "0.1.35"))
	})
	// The base address is on another port on purpose: the firmware service
	// is addressed on its own port, and the call has to land there.
	client := newTestClient(t, ts, func(cfg *Config) {
		cfg.BaseURL = "http://127.0.0.1:1"
		cfg.FirmwarePort = portOf(t, ts.URL)
	})

	if _, err := client.FirmwareStatus(context.Background()); err != nil {
		t.Fatalf("FirmwareStatus: %v", err)
	}
	requests := ts.requests()
	if len(requests) != 1 {
		t.Fatalf("the server saw %d requests", len(requests))
	}
	if requests[0].Host != FirmwareVirtualHost {
		t.Fatalf("the host header is %q, want %q", requests[0].Host, FirmwareVirtualHost)
	}
}

func TestTheDeviceKeyIsSentAsABearerAndNeverAppearsInAMessage(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeRaw(w, http.StatusInternalServerError, `{"message":"failed for device-secret"}`)
	})
	client := newTestClient(t, ts, nil)

	_, err := client.WiFiStatus(context.Background())
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if containsSecret(err.Error(), "device-secret") {
		t.Fatalf("the error message holds the device key: %v", err)
	}
	if !strings.Contains(err.Error(), "[redacted]") {
		t.Fatalf("the key was not taken out of the message: %v", err)
	}

	requests := ts.requests()
	if got := requests[0].Header.Get("Authorization"); got != "Bearer device-secret" {
		t.Fatalf("the authorization header is %q", got)
	}
}

func TestAnInvalidManagementResponseIsADeviceError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeRaw(w, http.StatusOK, "not JSON")
	})
	client := newTestClient(t, ts, nil)

	_, err := client.WiFiStatus(context.Background())
	if err == nil {
		t.Fatal("the call did not fail")
	}
	var de *Error
	if !errors.As(err, &de) || de.Kind != KindDecode {
		t.Fatalf("the error is %v, want a decode error", err)
	}
	if !strings.Contains(de.Message, "invalid management response") {
		t.Fatalf("the message is %q", de.Message)
	}
}

func TestAnInBandRefusalIsNotReportedAsSuccess(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":     "error",
			"error_code": 140001,
			"message":    "Connection failed",
		})
	})
	client := newTestClient(t, ts, nil)

	_, err := client.ApplyWiFi(context.Background(), WiFiRequest{
		Action:  WiFiActionConnect,
		SSID:    "Home",
		Confirm: ConfirmWiFiChange(WiFiActionConnect),
	})
	if err == nil {
		t.Fatal("the call did not fail")
	}
	var de *Error
	if !errors.As(err, &de) || de.Kind != KindAPI {
		t.Fatalf("the error is %v, want an api error", err)
	}
	if de.Code != 140001 {
		t.Fatalf("the device code is %d", de.Code)
	}
	if !strings.Contains(de.Message, "Connection failed") {
		t.Fatalf("the message is %q", de.Message)
	}
}

func TestAResponseOverTheCapIsRefused(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeRaw(w, http.StatusOK, strings.Repeat("x", 4096))
	})
	client := newTestClient(t, ts, func(cfg *Config) {
		cfg.MaxBodyBytes = 128
	})

	_, err := client.WiFiStatus(context.Background())
	if err == nil {
		t.Fatal("the call did not fail")
	}
	var de *Error
	if !errors.As(err, &de) || de.Kind != KindTooLarge {
		t.Fatalf("the error is %v, want a too large error", err)
	}
}

func TestATimeoutIsATimeoutAndACancelIsACancel(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		writeJSON(w, http.StatusOK, map[string]any{})
	})
	client := newTestClient(t, ts, func(cfg *Config) {
		cfg.Timeout = 20 * time.Millisecond
	})

	_, err := client.WiFiStatus(context.Background())
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("the error is %v, want a timeout", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = client.WiFiStatus(ctx)
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("the error is %v, want a cancellation", err)
	}
}

func TestAnHTTPStatusIsAnAnswerAndNotARetry(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "no such route"})
	})
	client := newTestClient(t, ts, nil)

	_, err := client.WiFiStatus(context.Background())
	if err == nil {
		t.Fatal("the call did not fail")
	}
	var de *Error
	if !errors.As(err, &de) || de.Kind != KindNotFound {
		t.Fatalf("the error is %v, want a not found error", err)
	}
	if de.Retryable() {
		t.Fatal("an answer was reported as retryable")
	}
}

func TestAReadFallsBackToTheSecondAddressButACommandDoesNot(t *testing.T) {
	var second *testServer
	second = newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": true})
	})

	// The first address refuses every connection, so nothing answers there.
	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	refusedURL := refused.URL
	refused.Close()

	client := newTestClient(t, second, func(cfg *Config) {
		cfg.BaseURL = refusedURL
		cfg.FallbackURLs = []string{second.URL}
	})

	if _, err := client.WiFiStatus(context.Background()); err != nil {
		t.Fatalf("WiFiStatus: %v", err)
	}
	if second.count() != 1 {
		t.Fatalf("the second address saw %d requests", second.count())
	}

	// A command is never sent to a second address: the device may still be
	// doing the work the first call asked for.
	before := second.count()
	_, err := client.ApplyWiFi(context.Background(), WiFiRequest{
		Action:  WiFiActionSwitch,
		Enabled: boolPtr(true),
		Confirm: ConfirmWiFiChange(WiFiActionSwitch),
	})
	if err == nil {
		t.Fatal("the command did not fail")
	}
	if second.count() != before {
		t.Fatalf("the command was sent to the second address %d times", second.count()-before)
	}
}

func TestTheFirmwarePortOverrideReplacesTheAddressPort(t *testing.T) {
	base, err := normalizeBaseURL("http://192.0.2.10:8800")
	if err != nil {
		t.Fatalf("normalizeBaseURL: %v", err)
	}
	if got := withPort(base, 80); got != "http://192.0.2.10:80" {
		t.Fatalf("the address is %q", got)
	}
	if got := withPort(base, 0); got != base {
		t.Fatalf("the address is %q, want it unchanged", got)
	}
}

func TestRedactTakesASecretOutOfAText(t *testing.T) {
	if got := Redact("hunter2", "the key is hunter2 here"); strings.Contains(got, "hunter2") {
		t.Fatalf("the secret is still there: %q", got)
	}
	if got := Redact("", "nothing to do"); got != "nothing to do" {
		t.Fatalf("the text is %q", got)
	}
}

func TestTheErrorKindsCarryTheirSentinel(t *testing.T) {
	cases := map[Kind]error{
		KindHTTP:        ErrHTTP,
		KindAPI:         ErrAPI,
		KindNotFound:    ErrNotFound,
		KindTimeout:     ErrTimeout,
		KindCanceled:    ErrCanceled,
		KindUnreachable: ErrUnreachable,
		KindDecode:      ErrDecode,
		KindTooLarge:    ErrTooLarge,
		KindInvalid:     ErrInvalid,
		KindUnconfirmed: ErrUnconfirmed,
	}
	for kind, sentinel := range cases {
		err := &Error{Op: "Test", Kind: kind}
		if !errors.Is(err, sentinel) {
			t.Fatalf("the %s error does not carry its sentinel", kind)
		}
	}
}

// boolPtr is a small helper for the tests.
func boolPtr(value bool) *bool {
	return &value
}
