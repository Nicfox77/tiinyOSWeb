package devicectl

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func v2Device() map[string]any {
	return map[string]any{"admission": map[string]string{"status": "ready"}, "execution_gate": map[string]string{"status": "open"}, "versions": map[string]string{"current": "0.1.37"}, "activity": map[string]string{"status": "idle"}, "allowed_actions": []string{"download", "install"}, "reboot_pending": false}
}
func v2Versions() map[string]any {
	return map[string]any{"current_version": "0.1.37", "latest": "0.1.39", "version_selection": map[string]any{"target_versions": []string{"0.1.39", "0.1.38"}, "rollback_versions": []string{"0.1.36"}}, "versions": []any{map[string]any{"info": map[string]string{"version": "0.1.39", "description": "Fixture release notes"}}}}
}

func TestFirmwareV2MetadataAndSeparateJobs(t *testing.T) {
	device, versions := v2Device(), v2Versions()
	refreshes, downloads, installs := 0, 0, 0
	jobState, jobTarget := "SUCCEEDED", "0.1.39"
	ts := &testServer{}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != FirmwareVirtualHost || r.Header.Get("Authorization") != "Bearer device-secret" {
			t.Error("missing virtual host or authentication")
		}
		switch r.URL.Path {
		case pathV2Device:
			writeJSON(w, 200, map[string]any{"code": 0, "data": device})
		case pathV2Versions:
			writeJSON(w, 200, map[string]any{"code": 0, "data": versions})
		case pathV2Refresh:
			if r.Method != "POST" {
				t.Error("refresh must be an explicit POST")
			}
			refreshes++
			writeJSON(w, 200, map[string]any{"code": 0, "data": versions})
		case pathV2Jobs + "/current":
			writeJSON(w, 200, map[string]any{"code": 0, "data": nil})
		case pathV2Jobs + "/download-1":
			writeJSON(w, 200, map[string]any{"code": 0, "data": map[string]any{"id": "download-1", "type": "download", "target": jobTarget, "state": jobState, "execution": map[string]string{"phase": "completed"}, "progress": map[string]any{"percent": 100}}})
		case pathV2Jobs:
			if r.Method != "POST" {
				writeJSON(w, 200, map[string]any{"data": map[string]any{"items": []any{}}})
				return
			}
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["target_version"] != "0.1.39" {
				t.Error("wrong target")
			}
			id := "download-1"
			if body["type"] == "download" {
				downloads++
			} else if body["type"] == "install" {
				installs++
				id = "install-1"
			} else {
				t.Error("unexpected job type")
			}
			writeJSON(w, 202, map[string]any{"code": 0, "data": map[string]string{"job_id": id, "state": "PENDING"}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	client := newFirmwareClient(t, ts, nil)
	ctx := context.Background()
	status, err := client.FirmwareStatus(ctx)
	if err != nil || !status.V2 || status.VerifiedInstalled == "" || status.VerifiedInstalled != status.CurrentVersion || !status.Reachable || status.State != "idle" || !status.CanDownload || status.PreparedVersion != "" || status.AvailableVersion != "0.1.39" {
		t.Fatalf("status %+v: %v", status, err)
	}
	if refreshes+downloads+installs != 0 {
		t.Fatal("rendering sent a command")
	}
	check, err := client.FirmwareCheck(ctx)
	if err != nil || !check.Available || !check.UpdateAvailable || check.ReleaseNotes != "Fixture release notes" || refreshes != 1 || downloads+installs != 0 {
		t.Fatalf("check %+v: %v", check, err)
	}
	request := FirmwareRequest{TargetVersion: "0.1.39", Confirm: ConfirmFirmwareUpdate("0.1.39")}
	accepted, err := client.PrepareFirmware(ctx, request)
	if err != nil || accepted.JobID != "download-1" || downloads != 1 || installs != 0 {
		t.Fatalf("download %+v: %v", accepted, err)
	}
	if _, err = client.InstallPreparedFirmware(ctx, request); err == nil || installs != 0 {
		t.Fatal("installation without a download receipt was accepted")
	}
	request.PreparedJobID = "download-1"
	for _, state := range []string{"PENDING", "RUNNING", "PAUSED", "FAILED", "CANCELED", "UNKNOWN"} {
		jobState = state
		if _, err = client.InstallPreparedFirmware(ctx, request); err == nil || installs != 0 {
			t.Fatalf("installed from job state %s", state)
		}
	}
	jobState = "SUCCEEDED"
	jobTarget = "0.1.38"
	if _, err = client.InstallPreparedFirmware(ctx, request); err == nil || installs != 0 {
		t.Fatal("installed a mismatched download")
	}
	jobTarget = "0.1.39"
	device["reboot_pending"] = true
	if _, err = client.InstallPreparedFirmware(ctx, request); err == nil || installs != 0 {
		t.Fatal("installed while restart pending")
	}
	device["reboot_pending"] = false
	accepted, err = client.InstallPreparedFirmware(ctx, request)
	if err != nil || accepted.JobID != "install-1" || installs != 1 {
		t.Fatalf("install %+v: %v", accepted, err)
	}
}

func TestFirmwareV2RefreshNeverReplaysOrFallsBackOnFailure(t *testing.T) {
	for _, failure := range []int{401, 403, 404, 500, 503} {
		t.Run(http.StatusText(failure), func(t *testing.T) {
			posts := 0
			ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == pathV2Device {
					writeJSON(w, 200, map[string]any{"code": 0, "data": v2Device()})
					return
				}
				if r.Method == "POST" {
					posts++
				}
				if r.URL.Path == pathUpgradeCheck {
					http.NotFound(w, r)
					return
				}
				if r.URL.Path == pathV2Refresh {
					writeJSON(w, failure, map[string]any{"code": 210503, "message": "refused"})
					return
				}
				t.Errorf("unexpected route %s", r.URL.Path)
			})
			client := newFirmwareClient(t, ts, nil)
			check, err := client.FirmwareCheck(context.Background())
			if err == nil || check.Available || posts != 2 {
				t.Fatalf("check %+v, posts %d, err %v", check, posts, err)
			}
		})
	}
}

func TestFirmwareV2RejectsIncompleteMetadataAndRollbackOffers(t *testing.T) {
	for _, raw := range []string{`{}`, `{"data":null}`, `{"data":{}}`, `{"data":{"current_version":"0.1.37","latest":"0.1.39"}}`} {
		if summarizeFirmwareV2Versions([]byte(raw), &FirmwareStatus{}) == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	versions := v2Versions()
	versions["version_selection"] = map[string]any{"target_versions": []string{}, "rollback_versions": []string{"0.1.36"}}
	versions["latest"] = "0.1.36"
	raw, _ := json.Marshal(map[string]any{"data": versions})
	status := &FirmwareStatus{}
	if err := summarizeFirmwareV2Versions(raw, status); err != nil || status.UpdateAvailable || status.AvailableVersion != "0.1.37" {
		t.Fatalf("rollback offered %+v: %v", status, err)
	}
}

func TestFirmwareV2DoesNotProbeAnotherProtocolAfterAuthFailure(t *testing.T) {
	requests := 0
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		writeJSON(w, 401, map[string]string{"message": "unauthorized"})
	})
	client := newFirmwareClient(t, ts, nil)
	_, err := client.FirmwareCheck(context.Background())
	if err == nil || requests != 1 || strings.Contains(err.Error(), "device-secret") {
		t.Fatalf("requests %d, error %v", requests, err)
	}
}

func TestLastInstallFailure(t *testing.T) {
	raw := []byte(`{"data":{"items":[{"type":"download","state":"SUCCEEDED"},{"type":"install","state":"FAILED","from_version":"0.1.39","target_version":"0.1.62","error":{"code":"219999","message":"read existing EFI variable: No such file or directory (os error 2)"}}]}}`)
	if !strings.Contains(lastInstallFailure(raw, "0.1.39", "0.1.62"), "EFI") || lastInstallFailure(raw, "0.1.39", "0.1.63") != "" || lastInstallFailure([]byte(strings.Replace(string(raw), "FAILED", "SUCCEEDED", 1)), "0.1.39", "0.1.62") != "" {
		t.Fatal("wrong firmware history message")
	}
}
