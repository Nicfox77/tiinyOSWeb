package devicectl

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestWiFiStatusIsReadFromTheWiFiService(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled":             true,
			"is_connected":        true,
			"connected_wifi_name": "Home",
			"ipv4_address":        "192.168.1.42",
		})
	})
	client := newTestClient(t, ts, nil)

	status, err := client.WiFiStatus(context.Background())
	if err != nil {
		t.Fatalf("WiFiStatus: %v", err)
	}
	if !status.Enabled || !status.IsConnected {
		t.Fatalf("the status is %+v", status)
	}
	if status.ConnectedWiFiName != "Home" {
		t.Fatalf("the network is %q", status.ConnectedWiFiName)
	}
	if status.Address() != "192.168.1.42" {
		t.Fatalf("the address is %q", status.Address())
	}

	requests := ts.requests()
	if requests[0].Host != WiFiVirtualHost {
		t.Fatalf("the host header is %q", requests[0].Host)
	}
	if requests[0].Path != pathWiFiStatus {
		t.Fatalf("the path is %q", requests[0].Path)
	}
}

func TestWiFiNetworksAcceptsBothShapes(t *testing.T) {
	wrapper := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"wifis": []map[string]any{
				{"wifi_name": "Home", "signal_strength": 72, "is_connected": true},
				{"wifi_name": "Guest", "signal_strength": "41", "is_connected": false},
			},
		})
	})
	bare := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, []map[string]any{
			{"wifi_name": "Home", "signal_strength": 72},
		})
	})

	for name, ts := range map[string]*testServer{"wrapper": wrapper, "bare": bare} {
		t.Run(name, func(t *testing.T) {
			client := newTestClient(t, ts, nil)
			networks, err := client.WiFiNetworks(context.Background())
			if err != nil {
				t.Fatalf("WiFiNetworks: %v", err)
			}
			if len(networks) != 2 && name == "wrapper" {
				t.Fatalf("the device reported %d networks", len(networks))
			}
			if len(networks) == 0 {
				t.Fatal("the device reported no networks")
			}
			if networks[0].Name() != "Home" {
				t.Fatalf("the first network is %q", networks[0].Name())
			}
			if networks[0].Signal() != 72 {
				t.Fatalf("the signal is %d", networks[0].Signal())
			}
		})
	}

	client := newTestClient(t, wrapper, nil)
	networks, err := client.WiFiNetworks(context.Background())
	if err != nil {
		t.Fatalf("WiFiNetworks: %v", err)
	}
	if networks[1].Signal() != 41 {
		t.Fatalf("the signal sent as a string is %d", networks[1].Signal())
	}
}

func TestApplyWiFiCallsTheRouteOfTheAction(t *testing.T) {
	cases := []struct {
		name    string
		request WiFiRequest
		path    string
		fields  map[string]any
	}{
		{
			name: "switch",
			request: WiFiRequest{
				Action:  WiFiActionSwitch,
				Enabled: boolPtr(true),
				Confirm: ConfirmWiFiChange(WiFiActionSwitch),
			},
			path:   pathWiFiSwitch,
			fields: map[string]any{"enabled": true},
		},
		{
			name: "connect",
			request: WiFiRequest{
				Action:   WiFiActionConnect,
				SSID:     "Home",
				Password: "wifi-secret",
				Confirm:  ConfirmWiFiChange(WiFiActionConnect),
			},
			path: pathWiFiConnect,
			fields: map[string]any{
				"wifi_name": "Home",
				"password":  "wifi-secret",
			},
		},
		{
			name: "disconnect",
			request: WiFiRequest{
				Action:  WiFiActionDisconnect,
				SSID:    "Home",
				Confirm: ConfirmWiFiChange(WiFiActionDisconnect),
			},
			path:   pathWiFiDisconnect,
			fields: map[string]any{"wifi_name": "Home"},
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
			})
			client := newTestClient(t, ts, nil)

			result, err := client.ApplyWiFi(context.Background(), test.request)
			if err != nil {
				t.Fatalf("ApplyWiFi: %v", err)
			}
			if !result.Confirmed() {
				t.Fatalf("the outcome is %s", result.Outcome)
			}

			requests := ts.requests()
			if len(requests) != 1 {
				t.Fatalf("the server saw %d requests", len(requests))
			}
			if requests[0].Method != http.MethodPost {
				t.Fatalf("the method is %q", requests[0].Method)
			}
			if requests[0].Host != WiFiVirtualHost {
				t.Fatalf("the host header is %q", requests[0].Host)
			}
			if requests[0].Path != test.path {
				t.Fatalf("the path is %q, want %q", requests[0].Path, test.path)
			}
			for name, want := range test.fields {
				got := bodyField(t, requests[0].Body, name)
				if got != want {
					t.Fatalf("the body field %q is %v, want %v", name, got, want)
				}
			}
			if test.name == "disconnect" {
				if _, ok := bodyField(t, requests[0].Body, "password").(string); ok {
					t.Fatal("the disconnect request carries a password")
				}
			}
		})
	}
}

func TestApplyWiFiRefusesWhatItCannotSend(t *testing.T) {
	cases := []struct {
		name    string
		request WiFiRequest
	}{
		{
			name: "an action the device does not serve",
			request: WiFiRequest{
				Action:  WiFiActionNone,
				Confirm: ConfirmWiFiChange(WiFiActionNone),
			},
		},
		{
			name: "a switch without a state",
			request: WiFiRequest{
				Action:  WiFiActionSwitch,
				Confirm: ConfirmWiFiChange(WiFiActionSwitch),
			},
		},
		{
			name: "a network name that is empty",
			request: WiFiRequest{
				Action:  WiFiActionConnect,
				SSID:    "   ",
				Confirm: ConfirmWiFiChange(WiFiActionConnect),
			},
		},
		{
			name: "a network name that is too long",
			request: WiFiRequest{
				Action:  WiFiActionConnect,
				SSID:    strings.Repeat("x", 33),
				Confirm: ConfirmWiFiChange(WiFiActionConnect),
			},
		},
		{
			name: "a password that is too long",
			request: WiFiRequest{
				Action:   WiFiActionConnect,
				SSID:     "Home",
				Password: strings.Repeat("x", 129),
				Confirm:  ConfirmWiFiChange(WiFiActionConnect),
			},
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
			})
			client := newTestClient(t, ts, nil)

			_, err := client.ApplyWiFi(context.Background(), test.request)
			if err == nil {
				t.Fatal("the call did not fail")
			}
			var de *Error
			if !errors.As(err, &de) || de.Kind != KindInvalid {
				t.Fatalf("the error is %v, want an invalid request error", err)
			}
			if ts.count() != 0 {
				t.Fatalf("the server saw %d requests", ts.count())
			}
		})
	}
}

func TestApplyWiFiNeedsTheConfirmationOfItsOwnAction(t *testing.T) {
	cases := []struct {
		name    string
		request WiFiRequest
	}{
		{
			name: "no confirmation at all",
			request: WiFiRequest{
				Action:  WiFiActionSwitch,
				Enabled: boolPtr(false),
			},
		},
		{
			name: "a confirmation for another action",
			request: WiFiRequest{
				Action:  WiFiActionSwitch,
				Enabled: boolPtr(false),
				Confirm: ConfirmWiFiChange(WiFiActionConnect),
			},
		},
		{
			name: "a confirmation for another command",
			request: WiFiRequest{
				Action:  WiFiActionSwitch,
				Enabled: boolPtr(false),
				Confirm: ConfirmPasswordChange(),
			},
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
			})
			client := newTestClient(t, ts, nil)

			_, err := client.ApplyWiFi(context.Background(), test.request)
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
		})
	}
}

func TestTheWiFiPasswordIsNeverInAMessage(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		// The device quotes the request that produced the error, and the
		// request carries the password.
		writeRaw(w, http.StatusOK, `{"error_code":140001,"message":"could not use wifi-secret for Home"}`)
	})
	client := newTestClient(t, ts, nil)

	_, err := client.ApplyWiFi(context.Background(), WiFiRequest{
		Action:   WiFiActionConnect,
		SSID:     "Home",
		Password: "wifi-secret",
		Confirm:  ConfirmWiFiChange(WiFiActionConnect),
	})
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if containsSecret(err.Error(), "wifi-secret") {
		t.Fatalf("the message holds the password: %v", err)
	}
}

func TestTheWiFiResultCarriesTheDeviceMessageAndNothingElse(t *testing.T) {
	quiet := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})
	client := newTestClient(t, quiet, nil)
	result, err := client.ApplyWiFi(context.Background(), WiFiRequest{
		Action:  WiFiActionSwitch,
		Enabled: boolPtr(true),
		Confirm: ConfirmWiFiChange(WiFiActionSwitch),
	})
	if err != nil {
		t.Fatalf("ApplyWiFi: %v", err)
	}
	if result.Message != "" {
		t.Fatalf("the message is %q, want nothing", result.Message)
	}

	talkative := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "message": "The radio is on."})
	})
	client = newTestClient(t, talkative, nil)
	result, err = client.ApplyWiFi(context.Background(), WiFiRequest{
		Action:  WiFiActionSwitch,
		Enabled: boolPtr(true),
		Confirm: ConfirmWiFiChange(WiFiActionSwitch),
	})
	if err != nil {
		t.Fatalf("ApplyWiFi: %v", err)
	}
	if result.Message != "The radio is on." {
		t.Fatalf("the message is %q", result.Message)
	}
}

func TestAWiFiCommandThatRunsOutOfTimeIsAmbiguousAndIsNotRepeated(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})
	client := newTestClient(t, ts, func(cfg *Config) {
		cfg.MutationTimeout = 30 * time.Millisecond
	})

	result, err := client.ApplyWiFi(context.Background(), WiFiRequest{
		Action:  WiFiActionSwitch,
		Enabled: boolPtr(false),
		Confirm: ConfirmWiFiChange(WiFiActionSwitch),
	})
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if result == nil || !result.Ambiguous() {
		t.Fatalf("the result is %+v, want an ambiguous outcome", result)
	}
	if !strings.Contains(result.Message, "not repeated") {
		t.Fatalf("the message is %q", result.Message)
	}
	if ts.count() != 1 {
		t.Fatalf("the server saw %d requests, want one", ts.count())
	}
}
