package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"pocket-console/internal/appadmin"
)

type apiFake struct {
	detail                           *appadmin.ServiceDetail
	state                            string
	starts, stops, removes, installs int
	delay                            bool
	installRequest                   appadmin.InstallRequest
}

func (f *apiFake) Get(context.Context, string) (*appadmin.ServiceDetail, error) {
	if f.detail == nil {
		return nil, &appadmin.Error{Kind: appadmin.KindNotFound, Status: 404}
	}
	return f.detail, nil
}
func (f *apiFake) Status(context.Context, string) (*appadmin.ServiceStatus, error) {
	return &appadmin.ServiceStatus{Status: f.state}, nil
}
func (f *apiFake) Start(context.Context, string) (*appadmin.ActionResult, error) {
	f.starts++
	if !f.delay {
		f.state = "running"
	}
	return &appadmin.ActionResult{Outcome: appadmin.OutcomeAmbiguous}, nil
}
func (f *apiFake) Stop(context.Context, string) (*appadmin.ActionResult, error) {
	f.stops++
	f.state = "stopped"
	return &appadmin.ActionResult{Outcome: appadmin.OutcomeConfirmed}, nil
}
func (f *apiFake) Remove(context.Context, string) (*appadmin.ActionResult, error) {
	f.removes++
	f.detail = nil
	return &appadmin.ActionResult{Outcome: appadmin.OutcomeConfirmed}, nil
}
func (f *apiFake) Install(_ context.Context, r appadmin.InstallRequest) (*appadmin.InstallResult, error) {
	f.installs++
	f.installRequest = r
	compose, _ := appadmin.BuildCompose(r.AppID, appadmin.BuildOptions{ServiceID: r.ServiceID, CredentialFile: r.CredentialFile, DataRoot: r.DataRoot, Port: r.Port})
	f.detail = &appadmin.ServiceDetail{ID: r.ServiceID, ComposeFile: compose}
	f.state = "created"
	return &appadmin.InstallResult{Outcome: appadmin.OutcomeConfirmed}, nil
}
func appTestPrivate(t *testing.T) string {
	t.Helper()
	p := t.TempDir()
	os.Chmod(p, 0700)
	raw, _ := json.Marshal(map[string]string{"openai_api_key": "test-gateway-secret", "webui_secret_key": "test-webui-secret"})
	if e := os.WriteFile(filepath.Join(p, "open-webui.json"), raw, 0600); e != nil {
		t.Fatal(e)
	}
	return p
}
func TestUnknownAppOperationSurvivesRestartWithoutRetry(t *testing.T) {
	p := appTestPrivate(t)
	f := &apiFake{detail: &appadmin.ServiceDetail{ID: "open-webui"}, state: "stopped", delay: true}
	m := &consoleApps{api: f, private: p}
	r, e := m.Action(context.Background(), "open-webui", "start")
	if e != nil || !r.Unknown || f.starts != 1 {
		t.Fatal("start not retained as unknown", r, e, f.starts)
	}
	m = &consoleApps{api: f, private: p}
	r, e = m.Action(context.Background(), "open-webui", "start")
	if e != nil || !r.Unknown || f.starts != 1 {
		t.Fatal("unknown operation retried after restart", r, e, f.starts)
	}
	f.state = "running"
	r, e = m.Action(context.Background(), "open-webui", "start")
	if e != nil || r.Unknown || f.starts != 1 {
		t.Fatal("status confirmation did not settle without retry", r, e, f.starts)
	}
	if _, e = os.Stat(m.journalPath("open-webui")); !os.IsNotExist(e) {
		t.Fatal("settled journal retained")
	}
}
func TestAppInstallUsesPrivateFileAndNeverOverwrites(t *testing.T) {
	p := appTestPrivate(t)
	f := &apiFake{}
	m := &consoleApps{api: f, private: p}
	r, e := m.Action(context.Background(), "open-webui", "install")
	if e != nil || r.Unknown || f.installs != 1 || len(f.installRequest.Credentials) != 0 || f.installRequest.CredentialFile != "/data/backend/pocket-console/private/open-webui.json" {
		t.Fatal("install leaked credentials or failed", r, e)
	}
	if _, e = m.Action(context.Background(), "open-webui", "install"); e == nil || f.installs != 1 {
		t.Fatal("installed over an existing service")
	}
}
func TestRemovalRequiresRecoveryAndSavesPrivateMetadata(t *testing.T) {
	p := appTestPrivate(t)
	f := &apiFake{detail: &appadmin.ServiceDetail{ID: "open-webui", ComposeFile: "volumes: [/data/backend/ainode-apps/open-webui:/app/backend/data]"}, state: "stopped"}
	m := &consoleApps{api: f, private: p}
	if r, e := m.Action(context.Background(), "open-webui", "remove"); e != nil || r.Unknown || f.removes != 1 {
		t.Fatal("safe removal failed", r, e)
	}
	files, e := os.ReadDir(filepath.Join(p, "backups"))
	if e != nil || len(files) != 1 {
		t.Fatal("service metadata not backed up")
	}
	st, _ := os.Stat(filepath.Join(p, "backups", files[0].Name()))
	if st.Mode().Perm() != 0600 {
		t.Fatal("service backup not private")
	}
	f.detail = &appadmin.ServiceDetail{ID: "open-webui", ComposeFile: "unrecognized mounts"}
	if _, e = m.Action(context.Background(), "open-webui", "remove"); e == nil || f.removes != 1 {
		t.Fatal("unrecognized data mount removed")
	}
	os.Remove(filepath.Join(p, "open-webui.json"))
	if _, e = m.Action(context.Background(), "open-webui", "remove"); e == nil || f.removes != 1 {
		t.Fatal("removed without reinstall credentials")
	}
}
func TestAppManagerProtectsCoreAndKeepsGalleryIndependent(t *testing.T) {
	m := &consoleApps{api: &apiFake{}, private: appTestPrivate(t)}
	for _, id := range []string{"pocket-console", "ainode-local-models", "ainode-pocket", "ainode-job-123", "tiiny_model", "tailscale"} {
		if _, e := m.Action(context.Background(), id, "remove"); e == nil {
			t.Errorf("unsafe removal accepted %s", id)
		}
	}
	gallery := m.Catalog()
	if len(gallery) != 1 || gallery[0].ID != "open-webui" || !gallery[0].InstallReady {
		t.Fatalf("gallery availability coupled: %+v", gallery)
	}
}

func TestVerificationInstallIsScopedAwayFromExistingOpenWebUI(t *testing.T) {
	f := &apiFake{}
	m := &consoleApps{api: f, private: appTestPrivate(t), testInstance: true}
	r, e := m.Action(context.Background(), "open-webui", "install")
	if e != nil || r.Unknown {
		t.Fatal(r, e)
	}
	request := f.installRequest
	if request.ServiceID != "pocket-console-webui-check" || request.Port != 8081 || request.DataRoot != "/data/backend/pocket-console/app-tests" {
		t.Fatalf("verification touched production instance configuration: %+v", request)
	}
	if m.Catalog()[0].ServiceID != "pocket-console-webui-check" || len(m.Catalog()) != 1 {
		t.Fatal("gallery service scopes coupled")
	}
	r, e = m.Action(context.Background(), "open-webui", "remove")
	if e != nil || r.Unknown || f.removes != 1 {
		t.Fatal("verification cleanup failed", r, e)
	}
}

func TestRemovalRequiresAConfirmedStoppedState(t *testing.T) {
	f := &apiFake{detail: &appadmin.ServiceDetail{ID: "open-webui", ComposeFile: "/data/backend/ainode-apps/open-webui:/app/backend/data"}, state: "running"}
	m := &consoleApps{api: f, private: appTestPrivate(t)}
	for _, state := range []string{"running", "starting", "restarting", "unknown", ""} {
		f.state = state
		if _, e := m.Action(context.Background(), "open-webui", "remove"); e == nil || f.removes != 0 {
			t.Fatalf("removed while state was %q", state)
		}
	}
	f.state = "stopped"
	r, e := m.Action(context.Background(), "open-webui", "remove")
	if e != nil || r.Unknown || f.removes != 1 {
		t.Fatal("stopped removal failed", r, e)
	}
}
