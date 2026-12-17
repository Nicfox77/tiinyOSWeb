package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"pocket-console/internal/modelctl"
	"pocket-console/internal/modellane"
)

const modelA = "Org/Small-A"
const modelB = "Org/Small-B"
const modelC = "Org/New-C"

type jobsFixture struct {
	mu        sync.Mutex
	installed map[string]bool
	running   map[string]string
	posts     map[string]int
	lostReply bool
	progress  bool
}

func (f *jobsFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	rows := func(online bool) []map[string]any {
		out := []map[string]any{}
		ids := []string{}
		if online {
			ids = []string{modelA, modelB, modelC}
		} else {
			for id := range f.installed {
				ids = append(ids, id)
			}
		}
		for _, id := range ids {
			status := "downloaded"
			if !f.installed[id] {
				status = "downloading"
			}
			out = append(out, map[string]any{"model_id": id, "name": id, "type": "Text Generation", "status": status, "npu_usage": 10, "size": 1000000})
		}
		return out
	}
	switch r.URL.Path {
	case "/api/v1/models/":
		json.NewEncoder(w).Encode(map[string]any{"data": rows(false)})
		return
	case "/api/v1/models/online_models":
		json.NewEncoder(w).Encode(map[string]any{"data": rows(true)})
		return
	case "/api/v1/models/running":
		ids := []string{}
		instances := []map[string]string{}
		for id, state := range f.running {
			ids = append(ids, id)
			instances = append(instances, map[string]string{"model_id": id, "instance_id": "instance-" + id, "status": state})
		}
		json.NewEncoder(w).Encode(map[string]any{"running": ids, "instances": map[string]any{"running": instances}})
		return
	case "/api/v1/models/npu/status":
		if f.progress {
			for id := range f.running {
				f.running[id] = "running"
			}
		}
		w.Write([]byte(`{}`))
		return
	case "/api/v1/models/storage":
		w.Write([]byte(`{"success":true,"data":{"total_size_bytes":2000000,"total_unique_size_bytes":2000000}}`))
		return
	case "/api/v1/tasks":
		http.NotFound(w, r)
		return
	case "/api/v1/models/interrupt_all":
		f.posts["interrupt-all"]++
		w.Write([]byte(`{"success":true,"interrupted":1}`))
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/models/")
	for _, action := range []string{"start", "stop", "download", "interrupt", "get_progress"} {
		suffix := "/" + action
		if strings.HasSuffix(path, suffix) {
			id := strings.TrimSuffix(path, suffix)
			if action == "get_progress" {
				w.Write([]byte(`{"status":"downloading","progress":25}`))
				return
			}
			f.posts[action]++
			f.posts[action+":"+id]++
			switch action {
			case "start":
				f.running[id] = "loading"
				if f.lostReply {
					w.WriteHeader(503)
					w.Write([]byte(`{}`))
					return
				}
			case "stop":
				delete(f.running, id)
			case "download":
				f.installed[id] = false
			case "interrupt":
				w.Write([]byte(`{"success":true,"interrupted":1}`))
				return
			}
			w.Write([]byte(`{}`))
			return
		}
	}
	if r.Method == "DELETE" {
		f.posts["delete"]++
		delete(f.installed, path)
		w.Write([]byte(`{}`))
		return
	}
	http.NotFound(w, r)
}
func fixtureJobs(t *testing.T) (*jobsFixture, *managedModels, modelctl.Config) {
	t.Helper()
	f := &jobsFixture{installed: map[string]bool{modelA: true, modelB: true}, running: map[string]string{}, posts: map[string]int{}, progress: true}
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	root := t.TempDir()
	if e := os.Chmod(root, 0700); e != nil {
		t.Fatal(e)
	}
	if e := modellane.Save(filepath.Join(root, "installation.json"), map[string]any{"protocol": 1, "gateway_shared": true, "host_forwarded": true, "interrupt_verified": true}); e != nil {
		t.Fatal(e)
	}
	lane, e := modellane.New(root)
	if e != nil {
		t.Fatal(e)
	}
	config := modelctl.Config{BaseURL: server.URL, Direct: true, Key: "fixture-key", Features: modelctl.Features{OnlineCatalog: true, Download: true, Delete: true, Progress: true, IncludeDownloading: true, AdvanceConfirmedLoad: true}, OperationTimeout: time.Second, PollInterval: time.Millisecond, Authorize: func(ctx context.Context, action modelctl.Action, id string) error {
		p, ok := ctx.Value(modelPermissionKey{}).(modelPermission)
		if !ok || p.ID != id || p.Action != action {
			return context.Canceled
		}
		return nil
	}}
	m, e := newManagedModels(config, lane, filepath.Join(root, "jobs"), func(context.Context) (int64, error) { return 100 << 30, nil })
	if e != nil {
		t.Fatal(e)
	}
	return f, m, config
}
func awaitJob(t *testing.T, m *managedModels, kind string) {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		active := m.active[kind] != nil
		m.mu.Unlock()
		if !active {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("model job did not finish")
}
func countPost(f *jobsFixture, key string) int { f.mu.Lock(); defer f.mu.Unlock(); return f.posts[key] }
func TestManagedLoadHoldsSharedLaneAndReconcilesLostReplyWithoutReplay(t *testing.T) {
	f, m, _ := fixtureJobs(t)
	f.lostReply = true
	release, e := m.lane.Acquire(context.Background(), "")
	if e != nil {
		t.Fatal(e)
	}
	if e = m.ModelAction(context.Background(), modelA, "load"); e != nil {
		t.Fatal(e)
	}
	time.Sleep(60 * time.Millisecond)
	if countPost(f, "start") != 0 {
		t.Fatal("load bypassed the inference lane")
	}
	release()
	awaitJob(t, m, "control")
	if countPost(f, "start") != 1 {
		t.Fatal("load was not sent exactly once")
	}
	if _, e = os.Stat(filepath.Join(m.lane.Dir, "control.json")); !os.IsNotExist(e) {
		t.Fatal("verified load did not clear shared intent")
	}
}
func TestRestoredLoadOnlyObservesAndNeverResendsStart(t *testing.T) {
	f, m, config := fixtureJobs(t)
	f.running[modelA] = "loading"
	job := modelJob{ID: strings.Repeat("a", 32), Action: "load", ModelID: modelA, Phase: "sent", State: "working", Started: time.Now()}
	if e := modellane.Save(m.path("control"), job); e != nil {
		t.Fatal(e)
	}
	if e := m.lane.Save(modellane.Record{ID: job.ID, Action: "load", Model: modelA}); e != nil {
		t.Fatal(e)
	}
	restored, e := newManagedModels(config, m.lane, m.dir, m.free)
	if e != nil {
		t.Fatal(e)
	}
	awaitJob(t, restored, "control")
	if countPost(f, "start") != 0 {
		t.Fatal("saved load command was replayed")
	}
	f.mu.Lock()
	state := f.running[modelA]
	f.mu.Unlock()
	if state != "running" {
		t.Fatal("authorized load progress was not observed")
	}
}
func TestDownloadDoesNotHoldInferenceLaneAndCancellationDeletesOnce(t *testing.T) {
	f, m, _ := fixtureJobs(t)
	if e := m.ModelAction(context.Background(), modelC, "download"); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(2 * time.Second)
	for countPost(f, "download") == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	release, e := m.lane.Acquire(ctx, "")
	if e != nil {
		t.Fatal("download monopolized inference lane", e)
	}
	release()
	if e = m.ModelAction(context.Background(), modelC, "cancel-download"); e != nil {
		t.Fatal(e)
	}
	awaitJob(t, m, "download")
	if countPost(f, "download") != 1 || countPost(f, "delete") != 1 {
		t.Fatal("start/cancel was replayed")
	}
}
func TestUnloadAllRevalidatesExactLoadedSetAndInterruptDoesNotWaitForInference(t *testing.T) {
	f, m, _ := fixtureJobs(t)
	f.running[modelA] = "running"
	f.running[modelB] = "running"
	old := m.Models(context.Background()).UnloadAllID
	f.mu.Lock()
	delete(f.running, modelB)
	f.mu.Unlock()
	if m.ModelAction(context.Background(), old, "unload-all") == nil {
		t.Fatal("changed unload-all target set accepted")
	}
	release, e := m.lane.Acquire(context.Background(), "")
	if e != nil {
		t.Fatal(e)
	}
	if e = m.ModelAction(context.Background(), modelA, "interrupt"); e != nil {
		t.Fatal(e)
	}
	awaitJob(t, m, "interrupt")
	if countPost(f, "interrupt") != 1 {
		t.Fatal("generation interrupt could not bypass the held inference lane")
	}
	release()
	current := m.Models(context.Background()).UnloadAllID
	if e = m.ModelAction(context.Background(), current, "unload-all"); e != nil {
		t.Fatal(e)
	}
	awaitJob(t, m, "control")
	if countPost(f, "stop") != 1 {
		t.Fatal("unload-all touched a model outside its confirmed set")
	}
}

func TestDownloadSpaceForUnknownAndKnownSizes(t *testing.T) {
	if downloadFits(0, 9<<30) || !downloadFits(0, 10<<30) || downloadFits(5<<30, 10<<30) || !downloadFits(4<<30, 10<<30) {
		t.Fatal("download space guard")
	}
}

func TestCancelDuringDownloadPreflightPreventsStart(t *testing.T) {
	f, m, _ := fixtureJobs(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	calls := 0
	m.free = func(context.Context) (int64, error) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 2 {
			close(entered)
			<-release
		}
		return 100 << 30, nil
	}
	if e := m.ModelAction(context.Background(), modelC, "download"); e != nil {
		t.Fatal(e)
	}
	<-entered
	if e := m.ModelAction(context.Background(), modelC, "cancel-download"); e != nil {
		t.Fatal(e)
	}
	close(release)
	awaitJob(t, m, "download")
	if countPost(f, "download") != 0 || countPost(f, "delete") != 0 {
		t.Fatal("cancelled queued operation sent a mutation")
	}
}
