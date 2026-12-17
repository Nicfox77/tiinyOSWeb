package devicectl

import (
	"context"
	"net/http"
	"testing"
)

func TestTheSnapshotKeepsTheResultsItManagedToRead(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pathDeviceInfo:
			writeJSON(w, http.StatusOK, map[string]any{
				"device_name": "pocket",
				"tiiny_os":    "0.1.33",
				"sn":          "EXAMPLE0000000001",
			})
		case pathSystemStatus:
			// The resource service is offline. The other three are not.
			writeJSON(w, http.StatusInternalServerError, map[string]any{"message": "offline"})
		case pathWiFiStatus:
			writeJSON(w, http.StatusOK, map[string]any{
				"enabled":      true,
				"is_connected": true,
			})
		case pathAccountConnect:
			writeJSON(w, http.StatusOK, map[string]any{
				"data_state": "unlocked",
				"user_info":  map[string]any{"user_name": "example-owner"},
			})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "unknown"})
		}
	})
	client := newTestClient(t, ts, nil)

	snapshot := client.Snapshot(context.Background(), "EXAMPLE0000000001")
	if snapshot.Device != "EXAMPLE0000000001" {
		t.Fatalf("the device is %q", snapshot.Device)
	}
	if snapshot.Info == nil || snapshot.Info.TiinyOS != "0.1.33" {
		t.Fatalf("the device information is %+v", snapshot.Info)
	}
	if snapshot.WiFi == nil || !snapshot.WiFi.Enabled {
		t.Fatalf("the Wi-Fi status is %+v", snapshot.WiFi)
	}
	if snapshot.Account == nil || snapshot.Account.Username != "example-owner" {
		t.Fatalf("the account is %+v", snapshot.Account)
	}
	if snapshot.Resources != nil {
		t.Fatalf("the resources are %s", snapshot.Resources)
	}
	if _, ok := snapshot.Errors[SectionResources]; !ok {
		t.Fatalf("the errors are %+v", snapshot.Errors)
	}
	if len(snapshot.Errors) != 1 {
		t.Fatalf("the errors are %+v", snapshot.Errors)
	}
	// A failure in one section never hides the others.
	if _, ok := snapshot.Errors[SectionInfo]; ok {
		t.Fatalf("the errors are %+v", snapshot.Errors)
	}
}

func TestTheSnapshotIsARead(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{})
	})
	client := newTestClient(t, ts, nil)

	client.Snapshot(context.Background(), "EXAMPLE0000000001")

	for _, request := range ts.requests() {
		if request.Method != http.MethodGet && request.Path != pathAccountConnect {
			t.Fatalf("the snapshot sent a %s to %s", request.Method, request.Path)
		}
	}
}

func TestTheSnapshotKeepsTheDeviceKeyOutOfItsErrors(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeRaw(w, http.StatusInternalServerError, `{"message":"failed for device-secret"}`)
	})
	client := newTestClient(t, ts, nil)

	snapshot := client.Snapshot(context.Background(), "EXAMPLE0000000001")
	if len(snapshot.Errors) != 4 {
		t.Fatalf("the errors are %+v", snapshot.Errors)
	}
	for section, message := range snapshot.Errors {
		if containsSecret(message, "device-secret") {
			t.Fatalf("the %s error holds the device key: %s", section, message)
		}
	}
}
