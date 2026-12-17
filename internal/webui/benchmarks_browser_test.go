package webui

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pocket-console/internal/adminauth"
	"pocket-console/internal/benchmark"
)

// PC_BENCHMARK_BROWSER=1 go test ./internal/webui -run '^TestBenchmarkBrowserFixture$' -v -timeout=15m
// Requests go through a real HTTP application client into a serialized fixture.
// This test never connects to a physical Pocket or reads existing credentials.
func TestBenchmarkBrowserFixture(t *testing.T) {
	if os.Getenv("PC_BENCHMARK_BROWSER") != "1" {
		t.Skip("opt-in local benchmark browser fixture")
	}
	var lane sync.Mutex
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer benchmark-fixture-key" {
			http.Error(w, "unauthorized", 401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" && r.URL.Path == "/v1/models" {
			w.Write([]byte(`{"data":[{"id":"fixture/Text-Turbo","ainode_pocket":{"ready":true,"chat":true}},{"id":"fixture/Text-Regular","ainode_pocket":{"ready":true,"chat":true}},{"id":"fixture/Speech","ainode_pocket":{"ready":true,"chat":false}},{"id":"fixture/Unloaded","ainode_pocket":{"ready":false,"chat":true}}]}`))
			return
		}
		if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" {
			http.Error(w, "unexpected path", 404)
			return
		}
		var req benchmark.Request
		if json.NewDecoder(r.Body).Decode(&req) != nil || (req.Model != "fixture/Text-Turbo" && req.Model != "fixture/Text-Regular") {
			http.Error(w, "invalid completion", 400)
			return
		}
		lane.Lock()
		defer lane.Unlock()
		calls.Add(1)
		time.Sleep(time.Second)
		prompt := len(req.Messages[0].Content) / 4
		out := req.MaxTokens / 2
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": req.Model, "choices": []any{map[string]any{"message": map[string]string{"content": "simulated completion"}, "finish_reason": "length"}},
			"usage":   map[string]any{"prompt_tokens": prompt, "completion_tokens": out, "prompt_tokens_details": map[string]int{"cached_tokens": 0}},
			"timings": map[string]any{"prompt_ms": float64(prompt) * 2, "prompt_per_second": 500, "predicted_per_second": 20, "predicted_per_token_ms": 50},
		})
	}))
	defer api.Close()
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	client, _ := benchmark.NewClient(api.URL+"/v1", func() (string, error) { return "benchmark-fixture-key", nil })
	runner, err := benchmark.New(client, filepath.Join(dir, "benchmarks"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "admin.json")
	if err := adminauth.Provision(path, "benchmark-fixture-password"); err != nil {
		t.Fatal(err)
	}
	auth, err := adminauth.New(path, []string{"http://127.0.0.1:18792"})
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Auth: auth, Benchmarks: runner, Version: "benchmark-browser-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /fixture/count", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]int32{"requests": calls.Load()})
	})
	mux.Handle("/", s.Handler())
	listener, err := net.Listen("tcp", "127.0.0.1:18792")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go server.Serve(listener)
	defer server.Close()
	t.Log("Benchmark fixture ready on 18792: simulated HTTP completions, no hardware")
	<-t.Context().Done()
}
