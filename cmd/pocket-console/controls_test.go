package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pocket-console/internal/devicectl"
	"pocket-console/internal/modelctl"
)

// No test in this file reaches a physical device. A real modelctl.Client
// exercises the protocol and safety guards against a local stand-in.
type modelFixture struct {
	writes atomic.Int32
	phase  atomic.Int32
	budget atomic.Int32
	server *httptest.Server
}

const exactModelID = "Org/A%2FB +模型?x#z"

func modelStandIn(t *testing.T) (*modelFixture, func() *modelctl.Client) {
	t.Helper()
	f := &modelFixture{}
	f.budget.Store(30)
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "npu") {
			t.Error("NPU endpoint must never be polled")
		}
		if r.Host != modelctl.GatewayVirtualHost || r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("incorrect gateway authentication")
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/v1/models/":
			json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"model_id": exactModelID, "display_name": "Fixture model", "type": "embedding", "capabilities": []string{"embedding"}, "npu_usage": f.budget.Load()}}})
		case r.Method == "GET" && r.URL.Path == "/api/v1/models/online_models":
			fmt.Fprint(w, `{"data":[]}`)
		case r.Method == "GET" && r.URL.Path == "/api/v1/models/running":
			if f.phase.Load() == 2 {
				json.NewEncoder(w).Encode(map[string]any{"running": []string{exactModelID}, "instances": map[string]any{"running": []any{map[string]any{"model_id": exactModelID, "status": "running", "npu_usage": 30}}}})
			} else {
				fmt.Fprint(w, `{"running":[],"instances":{"running":[]}}`)
			}
		case r.Method == "POST":
			suffix := "/start"
			if strings.HasSuffix(r.URL.Path, "/stop") {
				suffix = "/stop"
			}
			expected := "/api/v1/models/" + strings.ReplaceAll(url.QueryEscape(exactModelID), "+", "%20") + suffix
			if r.URL.EscapedPath() != expected {
				t.Errorf("exact ID lost: %s != %s", r.URL.EscapedPath(), expected)
			}
			f.writes.Add(1)
			if f.phase.Load() == 1 {
				http.Error(w, "unsettled", 503)
				return
			}
			if suffix == "/start" {
				f.phase.Store(2)
			} else {
				f.phase.Store(0)
			}
			fmt.Fprint(w, `{"code":0}`)
		default:
			t.Errorf("unexpected device route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.server.Close)
	makeClient := func() *modelctl.Client {
		c, err := modelctl.New(modelctl.Config{BaseURL: f.server.URL, Key: "fixture-key", Features: modelctl.Features{OnlineCatalog: true}, OperationTimeout: 100 * time.Millisecond, PollInterval: time.Millisecond,
			Authorize: func(ctx context.Context, a modelctl.Action, id string) error {
				p, ok := ctx.Value(modelPermissionKey{}).(modelPermission)
				if !ok || p.ID != id || p.Action != a {
					return errors.New("unconfirmed")
				}
				return nil
			}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	return f, makeClient
}
func fixtureManager(t *testing.T, c *modelctl.Client) *consoleModels {
	t.Helper()
	m, err := restoreModels(c, filepath.Join(t.TempDir(), "operations", "model.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Only the fixture supplies a coordinator; production has no bypass flag.
	m.blocked = ""
	m.coordinate = func(context.Context) (func(), error) { return func() {}, nil }
	return m
}
func TestModelsConfirmedLoadUnloadAndPreciseIDs(t *testing.T) {
	f, client := modelStandIn(t)
	m := fixtureManager(t, client())
	if err := m.ModelAction(context.Background(), exactModelID, "load"); err != nil {
		t.Fatal(err)
	}
	c := m.Models(context.Background())
	if c.Budget != "30 / 100 used · 70 units free" || c.Installed[0].Status != "ready" || c.Installed[0].Action != "unload" {
		t.Fatalf("%+v", c)
	}
	if err := m.ModelAction(context.Background(), exactModelID, "unload"); err != nil {
		t.Fatal(err)
	}
	if f.writes.Load() != 2 || m.pending != nil {
		t.Fatal("wrong number of writes or pending latch")
	}
}
func TestModelTimeoutSurvivesRestartWithoutReplay(t *testing.T) {
	f, client := modelStandIn(t)
	f.phase.Store(1)
	m := fixtureManager(t, client())
	if err := m.ModelAction(context.Background(), exactModelID, "load"); !errors.Is(err, modelctl.ErrAmbiguous) {
		t.Fatal(err)
	}
	info, err := os.Stat(m.journal)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("private durable journal missing")
	}
	restored, err := restoreModels(client(), m.journal)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		c := restored.Models(context.Background())
		if !c.Pending {
			t.Fatal("absence after ambiguous load must remain unknown")
		}
	}
	if err := restored.ModelAction(context.Background(), exactModelID, "load"); err == nil {
		t.Fatal("pending/restart bypass")
	}
	if f.writes.Load() != 1 {
		t.Fatal("pending action replayed")
	}
	f.phase.Store(2)
	c := restored.Models(context.Background())
	if c.Pending || restored.pending != nil {
		t.Fatal("terminal running evidence did not settle")
	}
	if _, err = os.Stat(m.journal); !os.IsNotExist(err) {
		t.Fatal("settled intent retained")
	}
}
func TestModelCoordinationAndMemoryFailClosed(t *testing.T) {
	f, client := modelStandIn(t)
	m := fixtureManager(t, client())
	m.blocked = modelCoordinationBlocked
	if m.ModelAction(context.Background(), exactModelID, "load") == nil {
		t.Fatal("external uncertainty allowed write")
	}
	m.blocked = ""
	m.coordinate = func(context.Context) (func(), error) { return nil, errors.New("Python controller busy") }
	if m.ModelAction(context.Background(), exactModelID, "load") == nil {
		t.Fatal("external concurrency allowed write")
	}
	m.coordinate = func(context.Context) (func(), error) { return func() {}, nil }
	f.budget.Store(101)
	if !errors.Is(m.ModelAction(context.Background(), exactModelID, "load"), modelctl.ErrBudgetUnknown) {
		t.Fatal("invalid budget allowed load")
	}
	for _, action := range []string{"download", "delete", "firmware", ""} {
		if m.ModelAction(context.Background(), exactModelID, action) == nil {
			t.Fatal("disabled action accepted")
		}
	}
	if f.writes.Load() != 0 {
		t.Fatal("guarded write reached device")
	}
	if _, err := client().Load(context.Background(), exactModelID, modelctl.LoadOptions{}); !errors.Is(err, modelctl.ErrUnauthorized) {
		t.Fatal("adapter authorization bypass")
	}
}
func TestModelIntentCorruptionBlocksStartup(t *testing.T) {
	_, client := modelStandIn(t)
	path := filepath.Join(t.TempDir(), "model.json")
	for _, raw := range []string{"broken", `{"Action":"arbitrary","ModelID":"x"}`} {
		os.WriteFile(path, []byte(raw), 0600)
		if _, err := restoreModels(client(), path); err == nil {
			t.Fatal("bad durable intent accepted")
		}
	}
}
func TestSettingsRenderNeverChecksOrInstalls(t *testing.T) {
	var checks, forbidden atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/sys/device_info":
			fmt.Fprint(w, `{"device_name":"Fixture","tiiny_os":"installed-1"}`)
		case "/api/v1/sys/status":
			fmt.Fprint(w, `{}`)
		case "/api/v1/sys/wifi/connection_status":
			if r.Host != devicectl.WiFiVirtualHost {
				t.Error("wifi vhost")
			}
			fmt.Fprint(w, `{"enabled":true,"is_connected":true,"connected_wifi_name":"Test network"}`)
		case "/api/v1/connect":
			if r.Method != "POST" || r.Host != devicectl.AccountVirtualHost {
				t.Error("account read contract")
			}
			fmt.Fprint(w, `{"data_state":"unlocked","auth_key":"must-never-appear","token":"must-never-appear","user_info":{"user_name":"Owner"}}`)
		case "/api/upgrade/status/v2":
			fmt.Fprint(w, `{"data":{"available_version":"available-2","current_version":"updater-target-3","state_machine":{"global_status":{"current_status":"prepared"},"prepare_version":"prepared-2"}}}`)
		case "/api/upgrade/check":
			checks.Add(1)
			fmt.Fprint(w, `{"data":{"available_version":"available-2"}}`)
		default:
			forbidden.Add(1)
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	port, _ := strconv.Atoi(u.Port())
	api, err := devicectl.New(devicectl.Config{BaseURL: ts.URL, Key: "fixture-key", FirmwarePort: port})
	if err != nil {
		t.Fatal(err)
	}
	m := &consoleSettings{api: api}
	for i := 0; i < 2; i++ {
		s := m.Settings(context.Background())
		raw, _ := json.Marshal(s)
		if strings.Contains(string(raw), "must-never-appear") || s.Firmware[0].Value != "installed-1" {
			t.Fatalf("unsafe settings: %s", raw)
		}
	}
	if checks.Load() != 0 || forbidden.Load() != 0 {
		t.Fatal("render sent check or mutation")
	}
	if m.CheckUpdates(context.Background()) != nil || checks.Load() != 1 || forbidden.Load() != 0 {
		t.Fatal("explicit check failed or retried")
	}
}

func TestModelLaneSerializesAndRejectsConcurrentActions(t *testing.T) {
	f, client := modelStandIn(t)
	m := fixtureManager(t, client())
	entered, leave := make(chan struct{}), make(chan struct{})
	m.coordinate = func(context.Context) (func(), error) { close(entered); <-leave; return func() {}, nil }
	done := make(chan error, 1)
	go func() { done <- m.ModelAction(context.Background(), exactModelID, "load") }()
	<-entered
	if m.ModelAction(context.Background(), exactModelID, "unload") == nil {
		t.Fatal("concurrent action was queued or sent")
	}
	if !m.Models(context.Background()).Pending {
		t.Fatal("active operation not shown")
	}
	if f.writes.Load() != 0 {
		t.Fatal("write escaped coordination lane")
	}
	close(leave)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if f.writes.Load() != 1 {
		t.Fatal("action replayed")
	}
}
