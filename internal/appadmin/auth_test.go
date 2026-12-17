package appadmin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The password used here is a test double. It is the shape of a device
// password and nothing more, and it never leaves this file.
const testPassword = "correct horse battery staple"

func TestAuthenticateObtainsTheDeviceKey(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"status":"ok","data_state":"unlocked","auth_key":"the-real-key"}`)
	})

	key, err := Authenticate(context.Background(), AuthConfig{
		BaseURL:    ts.URL,
		HTTPClient: ts.Client(),
	}, "TNYM000", testPassword)
	if err != nil {
		t.Fatalf("authenticating: %v", err)
	}
	if key != "the-real-key" {
		t.Errorf("the key is %q, want the-real-key", key)
	}
}

func TestAuthenticateSendsTheDeviceRequestTheDeviceExpects(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"status":"ok","auth_key":"the-real-key"}`)
	})

	_, err := Authenticate(context.Background(), AuthConfig{
		BaseURL:    ts.URL,
		HTTPClient: ts.Client(),
	}, "TNYM000", testPassword)
	if err != nil {
		t.Fatalf("authenticating: %v", err)
	}

	request := ts.last(t)
	if request.Method != http.MethodPost {
		t.Errorf("the request was %s, want POST", request.Method)
	}
	if request.Path != "/api/v1/account/auth" {
		t.Errorf("the request went to %q, want /api/v1/account/auth", request.Path)
	}
	if request.Host != AuthVirtualHost {
		t.Errorf("the request carried Host %q, want %q", request.Host, AuthVirtualHost)
	}
	if got := request.Header.Get("x-device-id"); got != "TNYM000" {
		t.Errorf("the device id header is %q, want TNYM000", got)
	}
	if got := request.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("the content type is %q, want application/json", got)
	}

	var body map[string]string
	if err := json.Unmarshal([]byte(request.Body), &body); err != nil {
		t.Fatalf("the request body is not JSON: %v", err)
	}
	if body["device_id"] != "TNYM000" {
		t.Errorf("the body carries the device id %q, want TNYM000", body["device_id"])
	}
	if body["password"] != testPassword {
		t.Error("the body must carry the password")
	}
}

func TestAWrongPasswordIsRefusedWithoutThePasswordInTheError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusForbidden, `{"error":"main_password_wrong"}`)
	})

	_, err := Authenticate(context.Background(), AuthConfig{
		BaseURL:    ts.URL,
		HTTPClient: ts.Client(),
	}, "TNYM000", "the wrong password")
	if err == nil {
		t.Fatal("a wrong password must be refused")
	}
	if !strings.Contains(err.Error(), "main_password_wrong") {
		t.Errorf("the error %q must carry the device's own reason", err.Error())
	}
	if strings.Contains(err.Error(), "the wrong password") {
		t.Errorf("the error %q carries the password", err.Error())
	}
}

func TestADeviceThatQuotesTheRequestDoesNotLeakThePassword(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := json.Marshal(map[string]string{
			"detail": `the request with password "s3cr3t-device-password" was refused`,
		})
		if err != nil {
			t.Fatalf("encoding the answer: %v", err)
		}
		writeJSON(w, http.StatusBadRequest, string(body))
	})

	_, err := Authenticate(context.Background(), AuthConfig{
		BaseURL:    ts.URL,
		HTTPClient: ts.Client(),
	}, "TNYM000", "s3cr3t-device-password")
	if err == nil {
		t.Fatal("the device's refusal must be reported")
	}
	if strings.Contains(err.Error(), "s3cr3t-device-password") {
		t.Errorf("the error %q carries the password", err.Error())
	}
}

func TestAnUnreachableDeviceIsReportedWithoutThePassword(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {})
	ts.Close()

	_, err := Authenticate(context.Background(), AuthConfig{
		BaseURL:    ts.URL,
		HTTPClient: ts.Client(),
	}, "TNYM000", testPassword)
	if err == nil {
		t.Fatal("an unreachable device must be reported")
	}
	if !errors.Is(err, ErrUnreachable) {
		t.Errorf("the error is %v, want an unreachable error", err)
	}
	if strings.Contains(err.Error(), testPassword) {
		t.Errorf("the error %q carries the password", err.Error())
	}
}

func TestAnAnswerWithoutAKeyIsAnError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"status":"ok","data_state":"locked"}`)
	})

	_, err := Authenticate(context.Background(), AuthConfig{
		BaseURL:    ts.URL,
		HTTPClient: ts.Client(),
	}, "TNYM000", testPassword)
	if err == nil {
		t.Fatal("an answer without a key must be refused")
	}
	if !errors.Is(err, ErrAPI) {
		t.Errorf("the error is %v, want an api error", err)
	}
}

func TestAMalformedAccountAnswerIsADecodeError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, "not json")
	})

	_, err := Authenticate(context.Background(), AuthConfig{
		BaseURL:    ts.URL,
		HTTPClient: ts.Client(),
	}, "TNYM000", testPassword)
	if err == nil {
		t.Fatal("a malformed answer must be refused")
	}
	if !errors.Is(err, ErrDecode) {
		t.Errorf("the error is %v, want a decode error", err)
	}
}

func TestAnEmptyPasswordIsRefusedWithoutAskingTheDevice(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"auth_key":"the-real-key"}`)
	})

	_, err := Authenticate(context.Background(), AuthConfig{
		BaseURL:    ts.URL,
		HTTPClient: ts.Client(),
	}, "TNYM000", "")
	if err == nil {
		t.Fatal("an empty password must be refused")
	}
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("the error is %v, want an invalid request error", err)
	}
	if len(ts.requests()) != 0 {
		t.Error("the device must not be asked with an empty password")
	}
}

func TestAnEmptyDeviceIDIsRefusedWithoutAskingTheDevice(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"auth_key":"the-real-key"}`)
	})

	_, err := Authenticate(context.Background(), AuthConfig{
		BaseURL:    ts.URL,
		HTTPClient: ts.Client(),
	}, "  ", testPassword)
	if err == nil {
		t.Fatal("an empty device id must be refused")
	}
	if len(ts.requests()) != 0 {
		t.Error("the device must not be asked with an empty device id")
	}
}

func TestTheAccountVirtualHostCanBeChosen(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"auth_key":"the-real-key"}`)
	})

	_, err := Authenticate(context.Background(), AuthConfig{
		BaseURL:     ts.URL,
		VirtualHost: AuthVirtualHostLocal,
		HTTPClient:  ts.Client(),
	}, "TNYM000", testPassword)
	if err != nil {
		t.Fatalf("authenticating: %v", err)
	}
	if got := ts.last(t).Host; got != AuthVirtualHostLocal {
		t.Errorf("the request carried Host %q, want %q", got, AuthVirtualHostLocal)
	}
}

func TestTheAccountCallIsBoundedInTime(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})

	_, err := Authenticate(context.Background(), AuthConfig{
		BaseURL:    ts.URL,
		Timeout:    50 * time.Millisecond,
		HTTPClient: ts.Client(),
	}, "TNYM000", testPassword)
	if err == nil {
		t.Fatal("a call that runs out of time must be reported")
	}
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("the error is %v, want a timeout error", err)
	}
}

func TestTheAdminKeyNeverAppearsInAnError(t *testing.T) {
	// The device can quote the answer back, key and all. The key is an
	// administrative credential, so it must not reach a message that the
	// package calls safe to log.
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"status":"error","auth_key":"SECRET-ADMIN-KEY","error":"could not verify key SECRET-ADMIN-KEY"}`)
	})

	_, err := Authenticate(context.Background(), AuthConfig{
		BaseURL:    ts.URL,
		HTTPClient: ts.Client(),
	}, "TNYM000", testPassword)
	if err == nil {
		t.Fatal("the refusal must be reported")
	}
	if strings.Contains(err.Error(), "SECRET-ADMIN-KEY") {
		t.Errorf("the error %q carries the admin key", err.Error())
	}
	if !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("the error %q does not show the key as redacted", err.Error())
	}
}

func TestTheAdminKeyNeverAppearsInAMalformedAnswer(t *testing.T) {
	// A body that is not JSON cannot be decoded, so the key is taken out of
	// the raw text instead.
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `not json, but "auth_key": "SECRET-ADMIN-KEY" is in here`)
	})

	_, err := Authenticate(context.Background(), AuthConfig{
		BaseURL:    ts.URL,
		HTTPClient: ts.Client(),
	}, "TNYM000", testPassword)
	if err == nil {
		t.Fatal("a malformed answer must be refused")
	}
	if strings.Contains(err.Error(), "SECRET-ADMIN-KEY") {
		t.Errorf("the error %q carries the admin key", err.Error())
	}
}

func TestTheAdminKeyNeverAppearsInARefusal(t *testing.T) {
	// The device's key is a UUID, so a UUID in the account API's own text
	// is taken out even when the console has not seen the key itself.
	const key = "5f2b9c1e-7a3d-4f8b-9c2e-1d6a4b8e0f37"
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusBadRequest, `{"detail":"the key `+key+` was not accepted"}`)
	})

	_, err := Authenticate(context.Background(), AuthConfig{
		BaseURL:    ts.URL,
		HTTPClient: ts.Client(),
	}, "TNYM000", testPassword)
	if err == nil {
		t.Fatal("the refusal must be reported")
	}
	if strings.Contains(err.Error(), key) {
		t.Errorf("the error %q carries the admin key", err.Error())
	}
	if !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("the error %q does not show the key as redacted", err.Error())
	}
}
