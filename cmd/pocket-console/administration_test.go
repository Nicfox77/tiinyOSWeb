package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"pocket-console/internal/adminauth"
	"pocket-console/internal/appadmin"
	"pocket-console/internal/devicectl"
	"pocket-console/internal/modellane"
	"pocket-console/internal/webui"
)

type administrationFixture struct {
	mu                                sync.Mutex
	name, email, password, ssid       string
	enabled, connected, lostNameReply bool
	enforceKey, lostPasswordReply     bool
	vendorKey                         string
	services                          map[string]appadmin.ServiceDetail
	states                            map[string]string
	calls                             map[string]int
}

func (f *administrationFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if f.enforceKey && r.URL.Path != "/api/v1/account/auth" && r.Header.Get("Authorization") != "Bearer "+f.vendorKey {
		w.WriteHeader(401)
		return
	}
	var b map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&b)
	}
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	f.calls[r.Method+" "+r.URL.Path]++
	switch r.URL.Path {
	case "/api/v1/connect":
		reply(map[string]any{"data_state": "unlocked", "user_info": map[string]any{"user_name": f.name, "avatar_id": 1, "region": "US", "mail": f.email}})
		return
	case "/api/v1/account/set_local_account_info":
		f.name, _ = b["user_name"].(string)
		if f.lostNameReply {
			w.WriteHeader(503)
		}
		reply(map[string]int{"code": 0})
		return
	case "/api/v1/account/check_main_password", "/api/v1/account/auth":
		if b["password"] != f.password {
			reply(map[string]int{"code": 123})
			return
		}
		if r.URL.Path == "/api/v1/account/auth" {
			f.vendorKey = "fixture-device-key-refreshed"
		}
		reply(map[string]string{"auth_token": "fixture-once-token", "auth_key": "fixture-device-key-refreshed"})
		return
	case "/api/v1/account/change_password":
		if b["auth_token"] != "fixture-once-token" {
			w.WriteHeader(400)
			return
		}
		f.password, _ = b["password"].(string)
		if f.enforceKey {
			f.vendorKey = "invalidated-until-reauthentication"
		}
		if f.lostPasswordReply {
			w.WriteHeader(503)
		}
		reply(map[string]int{"code": 0})
		return
	case "/api/v1/account/check_mail_sign_up_status", "/api/v1/account/send_mail_code", "/api/v1/account/check_mail_code":
		reply(map[string]int{"code": 0})
		return
	case "/api/v1/account/bind_email", "/api/v1/account/change_mail":
		f.email, _ = b["mail"].(string)
		reply(map[string]int{"code": 0})
		return
	case "/api/v1/sys/wifi/connection_status":
		reply(map[string]any{"enabled": f.enabled, "is_connected": f.connected, "connected_wifi_name": f.ssid, "ipv4_address": "192.0.2.4"})
		return
	case "/api/v1/sys/wifi/wifi_list":
		reply(map[string]any{"wifis": []map[string]any{{"wifi_name": "Fixture WiFi", "signal_strength": 85, "is_connected": f.connected}}})
		return
	case "/api/v1/sys/wifi/connection_switch":
		f.enabled, _ = b["enabled"].(bool)
		if !f.enabled {
			f.connected = false
		}
		reply(map[string]int{"code": 0})
		return
	case "/api/v1/sys/wifi/wifi_connect":
		f.ssid, _ = b["wifi_name"].(string)
		f.connected = true
		f.enabled = true
		reply(map[string]int{"code": 0})
		return
	case "/api/v1/sys/wifi/wifi_disconnect":
		f.connected = false
		reply(map[string]int{"code": 0})
		return
	case "/api/services":
		if r.Method == "POST" {
			id, _ := b["id"].(string)
			if _, exists := f.services[id]; exists {
				w.WriteHeader(409)
				return
			}
			var d appadmin.ServiceDetail
			raw, _ := json.Marshal(b)
			_ = json.Unmarshal(raw, &d)
			f.services[id] = d
			f.states[id] = "created"
			reply(map[string]any{"success": true})
			return
		}
	}
	if strings.HasPrefix(r.URL.Path, "/api/services/") {
		path := strings.TrimPrefix(r.URL.Path, "/api/services/")
		parts := strings.Split(path, "/")
		id := parts[0]
		d, exists := f.services[id]
		if !exists {
			w.WriteHeader(404)
			reply(map[string]string{"detail": "not found"})
			return
		}
		action := ""
		if len(parts) == 2 {
			action = parts[1]
		}
		switch action {
		case "status":
			reply(map[string]string{"actual_status": f.states[id]})
			return
		case "start":
			f.states[id] = "running"
			reply(map[string]bool{"success": true})
			return
		case "stop":
			f.states[id] = "stopped"
			reply(map[string]bool{"success": true})
			return
		}
		if r.Method == "DELETE" {
			delete(f.services, id)
			delete(f.states, id)
			reply(map[string]bool{"success": true})
			return
		}
		reply(d)
		return
	}
	w.WriteHeader(404)
	reply(map[string]string{"detail": "not found"})
}
func fixtureAdministration(t *testing.T) (*administrationFixture, *consoleAdministration) {
	t.Helper()
	f := &administrationFixture{name: "Fixture Owner", password: "OldDevice1234", enabled: true, connected: true, ssid: "Fixture WiFi", services: map[string]appadmin.ServiceDetail{}, states: map[string]string{}, calls: map[string]int{}}
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	private := t.TempDir()
	_ = os.Chmod(private, 0700)
	_ = modellane.Save(filepath.Join(private, "open-webui.json"), map[string]string{"openai_api_key": "fixture-inference-key", "webui_secret_key": "fixture-webui-secret"})
	ctl, e := devicectl.New(devicectl.Config{BaseURL: server.URL, Key: "fixture-device-key", KeyProvider: keyProvider(filepath.Join(private, "device-key")), Timeout: time.Second, MutationTimeout: time.Second})
	if e != nil {
		t.Fatal(e)
	}
	apps, e := appadmin.New(appadmin.Config{BaseURL: server.URL, Key: "fixture-device-key", KeyProvider: keyProvider(filepath.Join(private, "device-key")), Timeout: time.Second, MutationTimeout: time.Second})
	if e != nil {
		t.Fatal(e)
	}
	shared := filepath.Join(private, "shared")
	_ = os.Mkdir(shared, 0700)
	_ = modellane.Save(filepath.Join(shared, "installation.json"), map[string]any{"protocol": 1, "gateway_shared": true, "host_forwarded": true, "credential_handover": true})
	_ = os.WriteFile(filepath.Join(private, "device-key"), []byte("fixture-device-key"), 0600)
	m := newAdministration(ctl, &consoleApps{api: apps, private: private}, private, shared)
	m.prepareData = func(appadmin.CustomApp) error { return nil }
	return f, m
}
func awaitAdministration(t *testing.T, m *consoleAdministration, action string) {
	t.Helper()
	until := time.Now().Add(8 * time.Second)
	for time.Now().Before(until) {
		m.mu.Lock()
		state := ""
		for _, j := range m.jobs {
			if j.Action == action {
				state = j.State
				break
			}
		}
		m.mu.Unlock()
		if state == "completed" || state == "resolved" {
			return
		}
		if state == "refused" {
			t.Fatal("action refused", action)
		}
		time.Sleep(20 * time.Millisecond)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t.Fatalf("administration did not complete: %s %+v", action, m.jobs)
}
func TestAdministrationReconcilesLostReplyAcrossRestartWithoutReplay(t *testing.T) {
	f, m := fixtureAdministration(t)
	f.lostNameReply = true
	if _, e := m.AdminAction(context.Background(), webui.AdminRequest{Action: "display-name", Value: "Updated owner"}); e != nil {
		t.Fatal(e)
	}
	awaitAdministration(t, m, "display-name")
	restored := newAdministration(m.api, m.apps, m.private)
	out := restored.Administration(context.Background(), "account", false)
	if out.Name != "Updated owner" {
		t.Fatal("profile not persisted")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls["POST /api/v1/account/set_local_account_info"] != 1 {
		t.Fatal("name mutation replayed")
	}
}
func TestManagedAppsUpdateAndRollbackPreserveConfigurationAndGuardCore(t *testing.T) {
	_, m := fixtureAdministration(t)
	ctx := context.Background()
	portProbe, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	port := fmt.Sprint(portProbe.Addr().(*net.TCPAddr).Port)
	portProbe.Close()
	req := webui.AdminRequest{Action: "app-create", Target: "community-test", Image: "nginx:1.28.0-alpine", HostPort: port, ContainerPort: "80", DataPath: "/data", Environment: `{"SECRET":"literal$value"}`}
	if _, e := m.AdminAction(ctx, req); e != nil {
		t.Fatal(e)
	}
	awaitAdministration(t, m, "app-create")
	if _, e := m.AdminAction(ctx, webui.AdminRequest{Action: "app-update", Target: req.Target, Image: "nginx:1.28.1-alpine"}); e != nil {
		t.Fatal(e)
	}
	awaitAdministration(t, m, "app-update")
	out := m.Administration(ctx, "apps", false)
	var backup string
	for _, a := range out.Apps {
		if a.ID == req.Target {
			if a.Image != "nginx:1.28.1-alpine" || len(a.Backups) == 0 {
				t.Fatal("image/backup missing")
			}
			backup = a.Backups[0]
		}
	}
	if _, e := m.AdminAction(ctx, webui.AdminRequest{Action: "app-rollback", Target: req.Target, Value: backup}); e != nil {
		t.Fatal(e)
	}
	awaitAdministration(t, m, "app-rollback")
	d, e := m.apps.api.Get(ctx, req.Target)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(d.ComposeFile, "literal$$value") || !strings.Contains(d.ComposeFile, "/data/backend/pocket-apps/community-test:/data") {
		t.Fatal("rollback changed data/credentials")
	}
	for _, id := range []string{"pocket-console", "ainode-pocket", "ainode-local-models", "compose-manager"} {
		if _, e := m.AdminAction(ctx, webui.AdminRequest{Action: "app-remove", Target: id}); e == nil {
			t.Fatal("core service exposed", id)
		}
	}
}
func TestAdministrationBrowserFixture(t *testing.T) {
	if os.Getenv("PC_ADMIN_BROWSER") != "1" {
		t.Skip("opt-in simulated administration browser")
	}
	_, m := fixtureAdministration(t)
	path := filepath.Join(m.private, "admin.json")
	if e := adminauth.Provision(path, "administration-fixture-password"); e != nil {
		t.Fatal(e)
	}
	port := os.Getenv("PC_ADMIN_PORT")
	if port == "" {
		port = "18793"
	}
	origin := "http://127.0.0.1:" + port
	auth, e := adminauth.New(path, []string{origin})
	if e != nil {
		t.Fatal(e)
	}
	ui, e := webui.New(webui.Options{Auth: auth, AdministrationManager: m, Version: "administration-simulated"})
	if e != nil {
		t.Fatal(e)
	}
	listener, e := net.Listen("tcp", "127.0.0.1:"+port)
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	server := &http.Server{Handler: ui.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go server.Serve(listener)
	defer server.Close()
	fmt.Println("Simulated administration fixture ready", origin)
	time.Sleep(4 * time.Minute)
}

func TestPasswordChangeReauthenticatesAndHandsOffKeysWhileHoldingSharedLane(t *testing.T) {
	f, m := fixtureAdministration(t)
	f.enforceKey = true
	f.vendorKey = "fixture-device-key"
	if _, e := m.AdminAction(context.Background(), webui.AdminRequest{Action: "device-password", Current: "OldDevice1234", Password: "NewDevice1234"}); e != nil {
		t.Fatal(e)
	}
	awaitAdministration(t, m, "device-password")
	if _, e := m.api.AccountInfo(context.Background()); e != nil {
		t.Fatal("console retained revoked key", e)
	}
	raw, e := os.ReadFile(filepath.Join(m.lane.Dir, "device-credential.json"))
	if e != nil || !strings.Contains(string(raw), "fixture-device-key-refreshed") {
		t.Fatal("private inference handoff missing")
	}
	if _, e := os.Stat(filepath.Join(m.lane.Dir, "control.json")); !os.IsNotExist(e) {
		t.Fatal("successful re-pairing retained guard")
	}
}
func TestLostPasswordReplyCanBeRepairedWithoutRepeatingChange(t *testing.T) {
	f, m := fixtureAdministration(t)
	f.enforceKey = true
	f.vendorKey = "fixture-device-key"
	f.lostPasswordReply = true
	if _, e := m.AdminAction(context.Background(), webui.AdminRequest{Action: "device-password", Current: "OldDevice1234", Password: "NewDevice1234"}); e != nil {
		t.Fatal(e)
	}
	until := time.Now().Add(5 * time.Second)
	for time.Now().Before(until) {
		m.mu.Lock()
		unknown := m.jobs[0].State == "unknown"
		m.mu.Unlock()
		if unknown {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, e := os.Stat(filepath.Join(m.lane.Dir, "control.json")); e != nil {
		t.Fatal("uncertain password change lost guard")
	}
	if _, e := m.AdminAction(context.Background(), webui.AdminRequest{Action: "device-password-verify", Current: "NewDevice1234"}); e != nil {
		t.Fatal(e)
	}
	if _, e := m.api.AccountInfo(context.Background()); e != nil {
		t.Fatal("repair failed", e)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls["POST /api/v1/account/change_password"] != 1 {
		t.Fatal("password mutation replayed")
	}
}

func TestAdministrationHonorsLegacyAppGuard(t *testing.T) {
	f, m := fixtureAdministration(t)
	compose, e := appadmin.BuildCompose("open-webui", appadmin.BuildOptions{ServiceID: "open-webui", CredentialFile: "/data/backend/pocket-console/private/open-webui.json", DataRoot: appadmin.DefaultDataRoot, Port: 8080})
	if e != nil {
		t.Fatal(e)
	}
	f.services["open-webui"] = appadmin.ServiceDetail{ID: "open-webui", ComposeFile: compose}
	f.states["open-webui"] = "running"
	if e = m.apps.writePrivate(m.apps.journalPath("open-webui"), operationJournal{Action: "stop", Started: time.Now()}); e != nil {
		t.Fatal(e)
	}
	if e = m.performApp(context.Background(), webui.AdminRequest{Action: "app-start", Target: "open-webui"}); e == nil {
		t.Fatal("legacy unresolved stop ignored")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls["POST /api/services/open-webui/start"] != 0 {
		t.Fatal("conflicting start sent")
	}
}

func TestReinstallRetainsUpdatedWebUIImageAndEnvironment(t *testing.T) {
	f, m := fixtureAdministration(t)
	compose, e := appadmin.BuildCompose("open-webui", appadmin.BuildOptions{ServiceID: "open-webui", CredentialFile: "/data/backend/pocket-console/private/open-webui.json", DataRoot: appadmin.DefaultDataRoot, Port: 8080})
	if e != nil {
		t.Fatal(e)
	}
	d, e := appadmin.RecordWithImage(appadmin.ServiceDetail{ID: "open-webui", Name: "Open WebUI", ComposeFile: compose, EnvFile: "PRESERVED=fixture"}, "ghcr.io/open-webui/open-webui:v0.13.0-slim")
	if e != nil {
		t.Fatal(e)
	}
	f.services[d.ID] = d
	f.states[d.ID] = "stopped"
	if _, e = m.AdminAction(context.Background(), webui.AdminRequest{Action: "app-remove", Target: d.ID}); e != nil {
		t.Fatal(e)
	}
	awaitAdministration(t, m, "app-remove")
	if _, e = m.AdminAction(context.Background(), webui.AdminRequest{Action: "app-install", Target: d.ID}); e != nil {
		t.Fatal(e)
	}
	awaitAdministration(t, m, "app-install")
	restored, e := m.apps.api.Get(context.Background(), d.ID)
	if e != nil || restored.ComposeFile != d.ComposeFile || restored.EnvFile != d.EnvFile {
		t.Fatal("reinstall downgraded or changed the service configuration")
	}
}
