package webui

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"pocket-console/internal/adminauth"
)

// Explicit opt-in local fixture for Chromium; contains no live device adapter.
// PC_CONTROLS_BROWSER=1 go test ./internal/webui -run TestControlsBrowserFixture -v
func TestControlsBrowserFixture(t *testing.T) {
	if os.Getenv("PC_CONTROLS_BROWSER") != "1" {
		t.Skip("local browser fixture is opt-in")
	}
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	path := filepath.Join(dir, "admin.json")
	if err := adminauth.Provision(path, "browser-fixture-password-only"); err != nil {
		t.Fatal(err)
	}
	auth, err := adminauth.New(path, []string{"http://127.0.0.1:18787"})
	if err != nil {
		t.Fatal(err)
	}
	m := &browserModels{}
	ui, err := New(Options{ModelStoreDir: os.Getenv("PC_MODEL_STORE_DIR"), Auth: auth, ModelManager: m, SettingsManager: &controlFake{}, Version: "controls-browser-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:18787")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: ui.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go server.Serve(listener)
	t.Log("fixture ready on loopback 18787; all displayed device values are simulated")
	time.Sleep(4 * time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	server.Shutdown(ctx)
}

// A fixture-only controller. No connection to a Pocket or its credentials.
type browserModels struct{ running atomic.Bool }

func (m *browserModels) Models(context.Context) ModelCatalog {
	row := ControlModel{ID: "fixture-installed", Name: "Fixture Installed Model", Status: "absent", Action: "load"}
	if m.running.Load() {
		row.Status, row.Action, row.Resident = "running", "unload", true
	}
	return ModelCatalog{Installed: []ControlModel{row}, Online: []ControlModel{{ID: "fixture-online", Name: "Fixture Marketplace Model"}}}
}
func (m *browserModels) ModelAction(_ context.Context, id, action string) error {
	if id == "fixture-installed" && ((action == "load" && m.running.CompareAndSwap(false, true)) || (action == "unload" && m.running.CompareAndSwap(true, false))) {
		return nil
	}
	return errors.New("fixture transition rejected")
}
