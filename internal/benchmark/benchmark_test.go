package benchmark

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pocket-console/internal/modellane"
)

func TestApplicationClientFiltersModelsAndDerivesNativeMetrics(t *testing.T) {
	var posted Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("application bearer missing")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			if r.URL.Query().Get("loaded") != "1" {
				t.Error("must request loaded models")
			}
			w.Write([]byte(`{"data":[{"id":"text","ainode_pocket":{"ready":true,"chat":true}},{"id":"tts","ainode_pocket":{"ready":true,"chat":false}},{"id":"unloaded","ainode_pocket":{"ready":false,"chat":true}},{"id":"unknown"}]}`))
		case "/v1/chat/completions":
			json.NewDecoder(r.Body).Decode(&posted)
			w.Write([]byte(`{"model":"text","choices":[{"message":{"content":"private generated output"},"finish_reason":"length"}],"usage":{"prompt_tokens":101,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":0},"completion_tokens_details":{"reasoning_tokens":3}},"timings":{"prompt_n":100,"predicted_n":6,"prompt_per_second":500,"predicted_per_second":20,"prompt_ms":200,"predicted_per_token_ms":50}}`))
		default:
			t.Error("unexpected native/control endpoint", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	c, _ := NewClient(server.URL+"/v1", func() (string, error) { return "fixture-key", nil })
	models, err := c.Models(context.Background())
	if err != nil || len(models) != 1 || models[0].ID != "text" {
		t.Fatal(models, err)
	}
	m, err := c.Complete(context.Background(), Request{Model: "text", MaxTokens: 7, Template: map[string]bool{"enable_thinking": true}, Messages: []Message{{Role: "user", Content: "fixed test"}}})
	if err != nil || *m.PromptTokens != 101 || *m.OutputTokens != 7 || *m.CachedTokens != 0 || *m.ReasoningTokens != 3 || *m.EstimatedTTFT != .25 || *m.DecodeTPS != 20 || m.FinishReason != "length" || m.WallSeconds <= 0 {
		t.Fatal(m, err)
	}
	if posted.Model != "text" || posted.MaxTokens != 7 || !posted.Template["enable_thinking"] || posted.Stream {
		t.Fatal(posted)
	}
	raw, _ := json.Marshal(m)
	if strings.Contains(string(raw), "private generated") {
		t.Fatal("generated text persisted")
	}
}

func TestMissingMeasurementsRemainNullAndErrorsNeverLeakOrRetry(t *testing.T) {
	for _, body := range []string{
		`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`,
		`{"choices":[{"message":{"content":"ok"}}],"timings":{"prompt_n":4,"predicted_n":2}}`,
		`{"error":{"message":"fixture-secret"}}`,
		`{"model":"different","choices":[{"message":{"content":"ok"}}]}`,
		`{"choices":[{"message":null}]}`,
	} {
		t.Run(body, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.Write([]byte(body)) }))
			defer server.Close()
			c, _ := NewClient(server.URL, func() (string, error) { return "fixture-key", nil })
			m, err := c.Complete(context.Background(), Request{Model: "text"})
			if calls.Load() != 1 {
				t.Fatal("retried")
			}
			if strings.Contains(body, `"error"`) || strings.Contains(body, "different") || strings.Contains(body, "null") {
				if err == nil || strings.Contains(err.Error(), "fixture-secret") {
					t.Fatal(err)
				}
			} else {
				if err != nil || m.DecodeTPS != nil || m.PrefillTPS != nil || m.EstimatedTTFT != nil || m.CachedTokens != nil {
					t.Fatal(m, err)
				}
				if strings.Contains(body, "prompt_n") && (m.PromptTokens == nil || *m.PromptTokens != 4 || *m.OutputTokens != 2) {
					t.Fatal("timing token fallback missing")
				}
			}
		})
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); http.Error(w, "fixture-secret", 503) }))
	defer server.Close()
	c, _ := NewClient(server.URL, func() (string, error) { return "fixture-key", nil })
	_, err := c.Complete(context.Background(), Request{})
	if err == nil || strings.Contains(err.Error(), "fixture-secret") || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}

func TestApplicationClientRefusesRedirectAndCredentialFailure(t *testing.T) {
	var leaked atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Add(1) }))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 307) }))
	defer server.Close()
	c, _ := NewClient(server.URL, func() (string, error) { return "fixture-key", nil })
	if _, err := c.Models(context.Background()); err == nil || leaked.Load() != 0 {
		t.Fatal(err, "redirect followed")
	}
	c.key = func() (string, error) { return "", errors.New("secret path") }
	if _, err := c.Models(context.Background()); err == nil || strings.Contains(err.Error(), "secret path") {
		t.Fatal(err)
	}
}

type fakeBackend struct {
	mu       sync.Mutex
	requests []Request
	gate     chan struct{}
	entered  chan struct{}
	fail     bool
	missing  bool
}

func (*fakeBackend) Models(context.Context) ([]Model, error) { return []Model{{ID: "text"}}, nil }
func (f *fakeBackend) Complete(_ context.Context, req Request) (Metrics, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.mu.Unlock()
	if f.entered != nil {
		select {
		case f.entered <- struct{}{}:
		default:
		}
	}
	if f.gate != nil {
		<-f.gate
	}
	if f.fail {
		return Metrics{}, errors.New("fixture failure")
	}
	n := req.MaxTokens / 2
	m := Metrics{WallSeconds: .01, OutputTokens: &n}
	if f.missing {
		m.OutputTokens = nil
	}
	return m, nil
}
func (f *fakeBackend) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.requests) }
func waitRun(t *testing.T, r *Runner) Run {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		runs := r.History()
		if len(runs) > 0 && runs[0].Finished != nil {
			return runs[0]
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("benchmark did not finish")
	return Run{}
}
func privateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestFullSuitePreservesOriginalLimitsAndSavesActualCounts(t *testing.T) {
	f := &fakeBackend{}
	dir := privateDir(t)
	r, err := New(f, dir)
	if err != nil {
		t.Fatal(err)
	}
	r.Context = func(context.Context) map[string]string { return map[string]string{"Firmware": "fixture"} }
	_, err = r.Start(context.Background(), Spec{Model: "text", Label: "comparison", Preset: "full", Tests: Tests})
	if err != nil {
		t.Fatal(err)
	}
	v := waitRun(t, r)
	if v.State != "done" || len(v.Samples) != 22 || len(v.Groups) != 4 || v.Groups[3].Parallel != 8 || v.Groups[3].OK != 8 || v.Groups[3].AggregateTPS == nil || v.Context["Firmware"] != "fixture" {
		t.Fatal(v)
	}
	if v.Samples[3].MaxTokens != 4 || v.Samples[4].MaxTokens != 1500 || v.Samples[20].MaxTokens != 700 || v.Samples[20].Thinking || !v.Samples[21].Thinking {
		t.Fatal("original request limits not preserved", v.Samples)
	}
	if *v.Samples[4].Metrics.OutputTokens != 750 {
		t.Fatal("requested ceiling used as actual count")
	}
	for _, req := range f.requests {
		if req.Model != "text" || req.Stream || req.Temperature != 0 || len(req.Messages) != 1 {
			t.Fatal(req)
		}
	}
	info, _ := os.Stat(filepath.Join(dir, "runs.json"))
	if info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	reloaded, err := New(f, dir)
	if err != nil || reloaded.History()[0].ID != v.ID || f.count() != 22 {
		t.Fatal(err)
	}
	copy := r.History()
	copy[0].Spec.Tests[0] = "corrupted"
	copy[0].Context["Firmware"] = "corrupted"
	if r.History()[0].Spec.Tests[0] != "prefill" || r.History()[0].Context["Firmware"] != "fixture" {
		t.Fatal("snapshot aliases worker state")
	}
}

func TestStopDrainsCurrentRequestAndRejectsConcurrentSuite(t *testing.T) {
	f := &fakeBackend{gate: make(chan struct{}), entered: make(chan struct{}, 1)}
	r, _ := New(f, privateDir(t))
	id, err := r.Start(context.Background(), Spec{Model: "text", Preset: "quick", Tests: []string{"prefill", "sustained"}})
	if err != nil {
		t.Fatal(err)
	}
	<-f.entered
	if _, err = r.Start(context.Background(), Spec{Model: "text", Preset: "quick", Tests: []string{"thinking"}}); err == nil {
		t.Fatal("second suite admitted")
	}
	if err = r.Stop("other"); err == nil {
		t.Fatal("wrong run stopped")
	}
	if err = r.Stop(id); err != nil {
		t.Fatal(err)
	}
	if r.History()[0].State != "stopping" || r.History()[0].Finished != nil {
		t.Fatal("reported cancellation before request drained")
	}
	close(f.gate)
	v := waitRun(t, r)
	if v.State != "stopped" || f.count() != 1 || len(v.Samples) != 1 {
		t.Fatal(v, f.count())
	}
}

func TestInvalidModelOrTestsNeverGenerateAndRequestFailureStopsSuite(t *testing.T) {
	f := &fakeBackend{fail: true}
	r, _ := New(f, privateDir(t))
	for _, spec := range []Spec{
		{Model: "tts", Preset: "quick", Tests: []string{"prefill"}},
		{Model: "text", Preset: "quick", Tests: []string{"bad"}},
		{Model: "text", Preset: "quick", Tests: []string{"prefill", "prefill"}},
		{Model: "text", Preset: "unbounded", Tests: []string{"prefill"}},
		{Model: "text", Preset: "quick"},
	} {
		if _, err := r.Start(context.Background(), spec); err == nil {
			t.Fatal(spec)
		}
	}
	if f.count() != 0 || len(r.History()) != 0 {
		t.Fatal("invalid suite sent inference")
	}
	if _, err := r.Start(context.Background(), Spec{Model: "text", Preset: "quick", Tests: Tests}); err != nil {
		t.Fatal(err)
	}
	if v := waitRun(t, r); v.State != "failed" || len(v.Samples) != 1 || f.count() != 1 {
		t.Fatal(v)
	}
}

func TestRestartNeverReplaysAndUnknownTokenCountsDoNotBecomeZeroThroughput(t *testing.T) {
	dir := privateDir(t)
	f := &fakeBackend{missing: true}
	if err := modellane.Save(filepath.Join(dir, "runs.json"), []Run{{ID: "saved", State: "running", Spec: Spec{Model: "text"}}}); err != nil {
		t.Fatal(err)
	}
	r, err := New(f, dir)
	if err != nil {
		t.Fatal(err)
	}
	if v := r.History()[0]; v.State != "interrupted" || v.Finished == nil || f.count() != 0 {
		t.Fatal(v)
	}
	if _, err := r.Start(context.Background(), Spec{Model: "text", Preset: "quick", Tests: []string{"concurrency"}}); err != nil {
		t.Fatal(err)
	}
	v := waitRun(t, r)
	if v.State != "done" || len(v.Samples) != 7 {
		t.Fatal(v)
	}
	for _, g := range v.Groups {
		if g.AggregateTPS != nil {
			t.Fatal("invented throughput", g)
		}
	}
}

func TestUnsafeHistoryAndFailedInitialSaveRefuseWork(t *testing.T) {
	f := &fakeBackend{}
	dir := privateDir(t)
	if err := os.WriteFile(filepath.Join(dir, "runs.json"), []byte(`not JSON`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(f, dir); err == nil {
		t.Fatal("corrupt history silently discarded")
	}
	dir = privateDir(t)
	r, _ := New(f, dir)
	os.Mkdir(r.path, 0700)
	if _, err := r.Start(context.Background(), Spec{Model: "text", Preset: "quick", Tests: []string{"prefill"}}); err == nil || f.count() != 0 || len(r.History()) != 0 {
		t.Fatal("unsaved work admitted", err)
	}
}

func TestHistoryCanExceedCredentialBudgetAndRetainsFiftyRuns(t *testing.T) {
	dir := privateDir(t)
	f := &fakeBackend{}
	seed := make([]Run, 50)
	for i := range seed {
		seed[i] = Run{ID: fmtInt(i), State: "done", Spec: Spec{Label: strings.Repeat("label ", 12)}, Log: []string{strings.Repeat("history ", 70)}}
	}
	if err := modellane.Save(filepath.Join(dir, "runs.json"), seed); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(filepath.Join(dir, "runs.json"))
	if info.Size() <= 16384 {
		t.Fatal("fixture must exceed credential read budget")
	}
	r, err := New(f, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Start(context.Background(), Spec{Model: "text", Preset: "quick", Tests: []string{"sustained"}}); err != nil {
		t.Fatal(err)
	}
	v := waitRun(t, r)
	if v.State != "done" || v.Suite != "ainode-text-v1" || len(r.History()) != 50 || r.History()[49].ID != "48" {
		t.Fatal("history retention incorrect")
	}
	if reloaded, err := New(f, dir); err != nil || len(reloaded.History()) != 50 {
		t.Fatal(err)
	}
}

func TestDesktopChatOnlyReadyChatModel(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Error("missing gateway credential")
		}
		switch r.URL.RequestURI() {
		case "/models?loaded=1":
			w.Write([]byte(`{"data":[{"id":"speech","ainode_pocket":{"ready":true}},{"id":"text","ainode_pocket":{"ready":true,"chat":true}}]}`))
		case "/chat/completions":
			posts.Add(1)
			var request Request
			if json.NewDecoder(r.Body).Decode(&request) != nil || request.Model != "text" || request.Stream || request.MaxTokens != 1024 {
				t.Error("unexpected request")
			}
			w.Write([]byte(`{"model":"text","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
		default:
			t.Error("unexpected endpoint")
		}
	}))
	defer server.Close()
	client, err := NewClient(server.URL, func() (string, error) { return "test", nil })
	if err != nil {
		t.Fatal(err)
	}
	m := []Message{{Role: "user", Content: "Hello"}}
	for _, bad := range []string{"missing", "speech"} {
		if _, err := client.Chat(context.Background(), bad, m); err == nil {
			t.Fatal("unavailable model accepted")
		}
	}
	if _, err := client.Chat(context.Background(), "text", []Message{{Role: "system", Content: "test"}}); err == nil {
		t.Fatal("invalid role accepted")
	}
	if out, err := client.Chat(context.Background(), "text", m); err != nil || out != "ok" || posts.Load() != 1 {
		t.Fatal("unexpected chat outcome", err)
	}
}
