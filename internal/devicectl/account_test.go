package devicectl

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// accountReply is the device's answer to the account route.
func accountReply() map[string]any {
	return map[string]any{
		"data_state": "unlocked",
		"auth_key":   "account-key-secret",
		"auth_token": "account-token-secret",
		"user_info": map[string]any{
			"user_name":   "example-owner",
			"device_name": "pocket",
			"avatar_id":   4,
			"region":      "US",
		},
	}
}

func TestAccountInfoNeverCarriesTheAccountTokens(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, accountReply())
	})
	client := newTestClient(t, ts, nil)

	info, err := client.AccountInfo(context.Background())
	if err != nil {
		t.Fatalf("AccountInfo: %v", err)
	}
	if info.Username != "example-owner" {
		t.Fatalf("the user name is %q", info.Username)
	}
	if info.DataState != "unlocked" {
		t.Fatalf("the data state is %q", info.DataState)
	}
	if info.DeviceName != "pocket" {
		t.Fatalf("the device name is %q", info.DeviceName)
	}

	// The tokens are in the device's answer, and they are not in the
	// reading this package hands back.
	text := info.Username + info.DeviceName + info.DataState
	if containsSecret(text, "account-key-secret") || containsSecret(text, "account-token-secret") {
		t.Fatalf("the reading holds an account token: %s", text)
	}

	requests := ts.requests()
	if requests[0].Host != AccountVirtualHost {
		t.Fatalf("the host header is %q", requests[0].Host)
	}
	if requests[0].Path != pathAccountConnect {
		t.Fatalf("the path is %q", requests[0].Path)
	}
}

func TestTheAccountRouteIsNotReadAsARefusal(t *testing.T) {
	// The account route describes the account's state with codes of its
	// own. A code on it is information, not a refusal.
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"data_state": "locked",
			"error_code": 140001,
		})
	})
	client := newTestClient(t, ts, nil)

	info, err := client.AccountInfo(context.Background())
	if err != nil {
		t.Fatalf("AccountInfo: %v", err)
	}
	if info.DataState != "locked" {
		t.Fatalf("the data state is %q", info.DataState)
	}
}

func TestSetDisplayNameKeepsTheAvatarAndTheRegion(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pathAccountConnect:
			writeJSON(w, http.StatusOK, accountReply())
		case pathAccountInfo:
			writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "unknown"})
		}
	})
	client := newTestClient(t, ts, nil)

	result, err := client.SetDisplayName(context.Background(), "New name", ConfirmDisplayName())
	if err != nil {
		t.Fatalf("SetDisplayName: %v", err)
	}
	if result.Username != "New name" {
		t.Fatalf("the user name is %q", result.Username)
	}

	requests := ts.requests()
	if len(requests) != 2 {
		t.Fatalf("the server saw %d requests", len(requests))
	}
	body := requests[1].Body
	if got := bodyField(t, body, "user_name"); got != "New name" {
		t.Fatalf("the user name is %v", got)
	}
	if got := bodyField(t, body, "avatar_id"); got != float64(4) {
		t.Fatalf("the avatar is %v", got)
	}
	if got := bodyField(t, body, "region"); got != "US" {
		t.Fatalf("the region is %v", got)
	}
}

func TestSetDisplayNameNeedsItsConfirmation(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, accountReply())
	})
	client := newTestClient(t, ts, nil)

	_, err := client.SetDisplayName(context.Background(), "New name", ConfirmPasswordChange())
	if err == nil {
		t.Fatal("the call did not fail")
	}
	var de *Error
	if !errors.As(err, &de) || de.Kind != KindUnconfirmed {
		t.Fatalf("the error is %v, want an unconfirmed error", err)
	}
	if ts.count() != 0 {
		t.Fatalf("the server saw %d requests", ts.count())
	}
}

func TestSetDisplayNameRefusesAnEmptyName(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, accountReply())
	})
	client := newTestClient(t, ts, nil)

	for _, name := range []string{"", "   ", strings.Repeat("x", 65)} {
		_, err := client.SetDisplayName(context.Background(), name, ConfirmDisplayName())
		if err == nil {
			t.Fatalf("the name %q was accepted", name)
		}
	}
	if ts.count() != 0 {
		t.Fatalf("the server saw %d requests", ts.count())
	}
}

func TestSetDisplayNameRefusesWhenTheProfileHasNoAvatar(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"data_state": "unlocked",
			"user_info":  map[string]any{"user_name": "example-owner"},
		})
	})
	client := newTestClient(t, ts, nil)

	_, err := client.SetDisplayName(context.Background(), "New name", ConfirmDisplayName())
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if !strings.Contains(err.Error(), "profile is unavailable") {
		t.Fatalf("the error is %v", err)
	}
	// Only the profile was read. Nothing was sent to change anything.
	if ts.count() != 1 {
		t.Fatalf("the server saw %d requests", ts.count())
	}
}

func TestThePasswordChangeNeedsAVerifiedCurrentPassword(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "error"})
	})
	client := newTestClient(t, ts, nil)

	_, err := client.ChangePassword(context.Background(), "wrong", "NewPassword123", ConfirmPasswordChange())
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if !strings.Contains(err.Error(), "verify") {
		t.Fatalf("the error is %v", err)
	}
	// The password was checked and refused. It was never changed.
	if ts.count() != 1 {
		t.Fatalf("the server saw %d requests", ts.count())
	}
}

func TestThePasswordChangeUsesTheOneTimeTokenWithoutExposingIt(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pathAccountCheck:
			writeJSON(w, http.StatusOK, map[string]any{"auth_token": "one-time-secret"})
		case pathAccountChange:
			writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "unknown"})
		}
	})
	client := newTestClient(t, ts, nil)

	result, err := client.ChangePassword(context.Background(), "old", "NewPassword123", ConfirmPasswordChange())
	if err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	if !result.PasswordChanged {
		t.Fatal("the password was not reported as changed")
	}
	if containsSecret(result.Message, "one-time-secret") {
		t.Fatalf("the message holds the token: %s", result.Message)
	}

	requests := ts.requests()
	if len(requests) != 2 {
		t.Fatalf("the server saw %d requests", len(requests))
	}
	if got := bodyField(t, requests[1].Body, "auth_token"); got != "one-time-secret" {
		t.Fatalf("the token sent to the device is %v", got)
	}
	if got := bodyField(t, requests[1].Body, "password"); got != "NewPassword123" {
		t.Fatalf("the password sent to the device is %v", got)
	}
}

func TestAnInvalidNewPasswordNeverReachesTheDevice(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, accountReply())
	})
	client := newTestClient(t, ts, nil)

	for _, password := range []string{"short1", "lettersOnly", "123456789", "TooLongPassword123456789"} {
		_, err := client.ChangePassword(context.Background(), "current", password, ConfirmPasswordChange())
		if err == nil {
			t.Fatalf("the password %q was accepted", password)
		}
		var de *Error
		if !errors.As(err, &de) || de.Kind != KindInvalid {
			t.Fatalf("the error for %q is %v, want an invalid request error", password, err)
		}
	}
	if ts.count() != 0 {
		t.Fatalf("the server saw %d requests", ts.count())
	}
}

func TestThePasswordsAreNeverInAMessage(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		// The device quotes the request that produced the error, and the
		// request carries the password.
		writeRaw(w, http.StatusOK, `{"error_code":140001,"message":"could not check current-secret"}`)
	})
	client := newTestClient(t, ts, nil)

	_, err := client.ChangePassword(context.Background(), "current-secret", "NewPassword123", ConfirmPasswordChange())
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if containsSecret(err.Error(), "current-secret") {
		t.Fatalf("the message holds the password: %v", err)
	}
}

func TestThePasswordChangeNeedsItsConfirmation(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, accountReply())
	})
	client := newTestClient(t, ts, nil)

	_, err := client.ChangePassword(context.Background(), "old", "NewPassword123", ConfirmDisplayName())
	if err == nil {
		t.Fatal("the call did not fail")
	}
	var de *Error
	if !errors.As(err, &de) || de.Kind != KindUnconfirmed {
		t.Fatalf("the error is %v, want an unconfirmed error", err)
	}
	if ts.count() != 0 {
		t.Fatalf("the server saw %d requests", ts.count())
	}
}
