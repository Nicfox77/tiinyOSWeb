package webui

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"pocket-console/internal/adminauth"
)

// All mutations below affect this fixture's counters only.
type uxFixture struct{ writes atomic.Int32 }

func (*uxFixture) Models(ctx context.Context) ModelCatalog {
	select {
	case <-time.After(250 * time.Millisecond):
	case <-ctx.Done():
	}
	return ModelCatalog{Watch: true, Budget: "0 / 100", Installed: []ControlModel{{ID: "fixture/model", Name: "Fixture model", Actions: []string{"load", "delete"}}}}
}
func (f *uxFixture) ModelAction(context.Context, string, string) error {
	f.writes.Add(1)
	return nil
}
func (*uxFixture) Settings(context.Context) DeviceSettings { return DeviceSettings{} }
func (f *uxFixture) CheckUpdates(context.Context) error    { f.writes.Add(1); return nil }
func (f *uxFixture) Administration(_ context.Context, section string, _ bool) Administration {
	return Administration{Section: section, Name: "Fixture Pocket", PasswordReady: true, CredentialReady: true, AppDataReady: true,
		Apps: []ManagedApp{{ID: "community-fixture", Name: "Fixture app", Status: "running", Image: "fixture:v1"}}}
}
func (f *uxFixture) AdminAction(context.Context, AdminRequest) (string, error) {
	f.writes.Add(1)
	return "done", nil
}
func (*uxFixture) GatewayKey() (string, error) { return "fixture-only-application-key", nil }

// PC_UX_BROWSER=1 go test ./internal/webui -run '^TestUXBrowserFixture$' -v
func TestUXBrowserFixture(t *testing.T) {
	if os.Getenv("PC_UX_BROWSER") != "1" {
		t.Skip("opt-in simulated browser fixture")
	}
	dir := t.TempDir()
	_ = os.Chmod(dir, 0700)
	path := filepath.Join(dir, "admin.json")
	if err := adminauth.Provision(path, "ux-fixture-password-only"); err != nil {
		t.Fatal(err)
	}
	auth, err := adminauth.New(path, []string{"http://127.0.0.1:18790"})
	if err != nil {
		t.Fatal(err)
	}
	fake := &uxFixture{}
	ui, err := New(Options{Auth: auth, ModelManager: fake, SettingsManager: fake, AdministrationManager: fake, Version: "ux-browser-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	handler := http.NewServeMux()
	handler.HandleFunc("GET /fixture/writes", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(strconv.Itoa(int(fake.writes.Load()))))
	})
	handler.Handle("/", ui.Handler())
	listener, err := net.Listen("tcp", "127.0.0.1:18790")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go server.Serve(listener)
	defer server.Close()
	t.Log("UX fixture ready on 18790: simulated values and counter-only writes")
	time.Sleep(10 * time.Minute)
}
