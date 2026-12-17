package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"pocket-console/internal/devicectl"
	"strconv"
	"sync"
	"testing"
)

func TestFirmwareIntentSurvivesRestartAndNeverReplays(t *testing.T) {
	var mu sync.Mutex
	state, prepared, installed := "idle", "", "0.1.35"
	prepares, installs, resumes := 0, 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/sys/device_info":
			json.NewEncoder(w).Encode(map[string]string{"tiiny_os": installed})
		case "/api/upgrade/status/v2":
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"update_available": true, "available_version": "0.1.36", "state_machine": map[string]any{"global_status": map[string]string{"current_status": state, "target_version": "0.1.36"}, "prepare_version": prepared}}})
		case "/api/upgrade/download_and_ota_prepare":
			prepares++
			state = "downloading"
			w.Write([]byte(`{"error_code":"0"}`))
		case "/api/upgrade/resume_prepare":
			resumes++
			state = "downloading"
			w.Write([]byte(`{"error_code":"0"}`))
		case "/api/upgrade/upgrade_to":
			installs++
			state = "installing"
			w.Write([]byte(`{"error_code":"0"}`))
		default:
			t.Errorf("Unexpected update endpoint %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	port, _ := strconv.Atoi(u.Port())
	api, e := devicectl.New(devicectl.Config{BaseURL: server.URL, Key: "fixture-only", FirmwarePort: port})
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(t.TempDir(), "operations", "firmware.json")
	m := &consoleSettings{api: api, firmwareJournal: path}
	ctx := context.Background()
	if !m.Firmware(ctx).CanPrepare {
		t.Fatal("valid offer unavailable")
	}
	if m.FirmwareAction(ctx, "0.1.37", "prepare") == nil {
		t.Fatal("changed version accepted")
	}
	if e = m.FirmwareAction(ctx, "0.1.36", "prepare"); e != nil {
		t.Fatal(e)
	}
	// Reconstruct exactly as after a console restart; status reads never resend.
	m = &consoleSettings{api: api, firmwareJournal: path}
	if !m.Firmware(ctx).Pending || m.FirmwareAction(ctx, "0.1.36", "prepare") == nil || prepares != 1 {
		t.Fatal("preparation replayed or lost durable intent")
	}
	mu.Lock()
	state = "paused"
	mu.Unlock()
	if fw := m.Firmware(ctx); fw.Pending || !fw.CanPrepare {
		t.Fatal("a confirmed pause cannot be explicitly resumed")
	}
	if e = m.FirmwareAction(ctx, "0.1.36", "prepare"); e != nil || resumes != 1 || prepares != 1 {
		t.Fatal("explicit resume did not use the resume endpoint once", e)
	}
	mu.Lock()
	state = "prepared"
	prepared = "0.1.37"
	mu.Unlock()
	if m.Firmware(ctx).CanInstall {
		t.Fatal("wrong prepared version allowed")
	}
	mu.Lock()
	prepared = "0.1.36"
	mu.Unlock()
	if !m.Firmware(ctx).CanInstall {
		t.Fatal("matching prepared version unavailable")
	}
	if e = m.FirmwareAction(ctx, "0.1.36", "install"); e != nil {
		t.Fatal(e)
	}
	m = &consoleSettings{api: api, firmwareJournal: path}
	if m.FirmwareAction(ctx, "0.1.36", "install") == nil || installs != 1 {
		t.Fatal("installation replayed")
	}
	mu.Lock()
	state = "idle"
	installed = "0.1.36"
	mu.Unlock()
	if fw := m.Firmware(ctx); fw.Pending || fw.CanPrepare || fw.CanInstall {
		t.Fatal("actual installed version did not reconcile intent or prevent reinstall")
	}
}

func TestFirmwareV2ReceiptSurvivesRestartAndInstallationIsSeparate(t *testing.T) {
	var mu sync.Mutex
	installed, jobState, jobType, jobID := "0.1.37", "", "", ""
	downloads, installs := 0, 0
	loseReply := false
	job := func() map[string]any {
		return map[string]any{"id": jobID, "type": jobType, "target": "0.1.39", "state": jobState, "execution": map[string]string{"phase": "completed"}}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		data := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": v}) }
		switch r.URL.Path {
		case "/api/upgrade/status/v2":
			http.NotFound(w, r)
		case "/api/v1/sys/device_info":
			_ = json.NewEncoder(w).Encode(map[string]string{"tiiny_os": installed})
		case "/api/v2/device":
			data(map[string]any{"admission": map[string]string{"status": "ready"}, "execution_gate": map[string]string{"status": "open"}, "versions": map[string]string{"current": installed}, "activity": map[string]string{"status": "idle"}, "allowed_actions": []string{"download", "install"}})
		case "/api/v2/versions":
			data(map[string]any{"current_version": installed, "latest": "0.1.62", "version_selection": map[string]any{"target_versions": []string{"0.1.62", "0.1.39"}}})
		case "/api/v2/jobs/current":
			if jobState == "RUNNING" {
				data(job())
			} else {
				data(nil)
			}
		case "/api/v2/jobs/download-1", "/api/v2/jobs/install-1":
			if r.URL.Path != "/api/v2/jobs/"+jobID {
				t.Error("observed the wrong job")
			}
			data(job())
		case "/api/v2/jobs":
			if r.Method == "GET" {
				data(map[string]any{"items": []any{}})
				return
			}
			var body map[string]string
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || body["target_version"] != "0.1.39" {
				t.Error("invalid job request")
				http.Error(w, "invalid", 400)
				return
			}
			jobType, jobState = body["type"], "RUNNING"
			if jobType == "download" {
				downloads++
				jobID = "download-1"
			} else if jobType == "install" {
				installs++
				jobID = "install-1"
			} else {
				t.Error("unexpected job type")
			}
			w.WriteHeader(202)
			if loseReply {
				_, _ = w.Write([]byte(`{"code":0}`))
				return
			}
			data(map[string]string{"job_id": jobID, "state": "PENDING"})
		default:
			t.Errorf("unexpected firmware route %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	port, _ := strconv.Atoi(u.Port())
	api, err := devicectl.New(devicectl.Config{BaseURL: server.URL, Key: "fixture-only", FirmwarePort: port})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "operations", "firmware.json")
	restart := func() *consoleSettings { return &consoleSettings{api: api, firmwareJournal: path} }
	m, ctx := restart(), context.Background()
	if fw := m.Firmware(ctx); !fw.CanPrepare || fw.CanInstall || fw.Pending {
		t.Fatalf("initial %+v", fw)
	}
	if m.FirmwareAction(ctx, "0.1.38", "prepare") == nil {
		t.Fatal("unoffered intermediate version accepted")
	}
	if m.FirmwareAction(ctx, "0.1.39", "install") == nil {
		t.Fatal("install before download accepted")
	}
	if err = m.FirmwareAction(ctx, "0.1.39", "prepare"); err != nil {
		t.Fatal(err)
	}
	m = restart()
	if fw := m.Firmware(ctx); !fw.Pending || fw.CanPrepare || fw.CanInstall {
		t.Fatalf("running %+v", fw)
	}
	if m.FirmwareAction(ctx, "0.1.39", "prepare") == nil {
		t.Fatal("download replay accepted")
	}
	mu.Lock()
	jobState = "SUCCEEDED"
	mu.Unlock()
	m = restart()
	if fw := m.Firmware(ctx); fw.Pending || !fw.CanInstall || fw.PreparedJobID != "download-1" {
		t.Fatalf("prepared %+v", fw)
	}
	m = restart()
	if !m.Firmware(ctx).CanInstall {
		t.Fatal("prepared receipt lost at restart")
	}
	if m.FirmwareAction(ctx, "0.1.62", "install") == nil {
		t.Fatal("wrong prepared version accepted")
	}
	if err = m.FirmwareAction(ctx, "0.1.39", "install"); err != nil {
		t.Fatal(err)
	}
	m = restart()
	if m.FirmwareAction(ctx, "0.1.39", "install") == nil {
		t.Fatal("installation replay accepted")
	}
	mu.Lock()
	installed, jobState = "0.1.39", "SUCCEEDED"
	mu.Unlock()
	if fw := m.Firmware(ctx); fw.Pending || fw.CanInstall || !fw.CanPrepare || fw.Available != "0.1.62" {
		t.Fatalf("installed %+v", fw)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("completed installation intent retained", err)
	}
	mu.Lock()
	if downloads != 1 || installs != 1 {
		t.Errorf("commands download=%d install=%d", downloads, installs)
	}
	installed, jobState, jobID, loseReply = "0.1.37", "", "", true
	mu.Unlock()
	// A durably accepted job with a malformed/lost receipt remains guarded,
	// even if the native service later becomes idle. It is never resubmitted.
	if err = m.FirmwareAction(ctx, "0.1.39", "prepare"); err == nil {
		t.Fatal("missing receipt claimed success")
	}
	mu.Lock()
	jobState = "SUCCEEDED"
	mu.Unlock()
	m = restart()
	if fw := m.Firmware(ctx); !fw.Pending || fw.CanPrepare || fw.CanInstall {
		t.Fatalf("ambiguous %+v", fw)
	}
	if m.FirmwareAction(ctx, "0.1.39", "prepare") == nil {
		t.Fatal("ambiguous download replayed")
	}
}
