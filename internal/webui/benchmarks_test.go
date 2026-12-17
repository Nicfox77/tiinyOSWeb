package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pocket-console/internal/adminauth"
	"pocket-console/internal/benchmark"
)

const benchmarkFixtureID = "0123456789abcdef0123456789abcdef"

type benchmarkFake struct {
	starts, stops atomic.Int32
	spec          benchmark.Spec
	models        []benchmark.Model
}

func (f *benchmarkFake) Models(context.Context) ([]benchmark.Model, error) { return f.models, nil }
func (f *benchmarkFake) Start(_ context.Context, spec benchmark.Spec) (string, error) {
	f.starts.Add(1)
	f.spec = spec
	return benchmarkFixtureID, nil
}
func (f *benchmarkFake) Stop(string) error { f.stops.Add(1); return nil }
func (*benchmarkFake) History() []benchmark.Run {
	return []benchmark.Run{{ID: benchmarkFixtureID, State: "done", Spec: benchmark.Spec{Model: "fixture/text", Label: "<script>owner label</script>", Preset: "quick"}, Started: time.Unix(0, 0), Samples: []benchmark.Sample{{Test: "sustained", Metrics: benchmark.Metrics{WallSeconds: .5}}}}}
}

func TestBenchmarkRoutesProtectResultsAndPreventReplayedOrRetargetedStarts(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	path := filepath.Join(dir, "admin.json")
	const password = "benchmark-test-password"
	if err := adminauth.Provision(path, password); err != nil {
		t.Fatal(err)
	}
	auth, err := adminauth.New(path, []string{"http://console.test"})
	if err != nil {
		t.Fatal(err)
	}
	fake := &benchmarkFake{models: []benchmark.Model{{ID: "fixture/text"}}}
	s, err := New(Options{Auth: auth, Benchmarks: fake, Provider: failingProvider{}})
	if err != nil {
		t.Fatal(err)
	}
	handler := s.Handler()
	call := func(method, path string, form url.Values, cookie *http.Cookie, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://console.test"+path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/models/benchmarks", "/benchmarks/state", "/benchmarks/results/" + benchmarkFixtureID} {
		if w := call("GET", path, nil, nil, ""); w.Code != 303 {
			t.Fatal("anonymous read", path, w.Code)
		}
	}
	login := func() *http.Cookie {
		w := call("GET", "/login", nil, nil, "")
		csrf := csrfPattern.FindStringSubmatch(w.Body.String())[1]
		w = call("POST", "/login", url.Values{"password": {password}, "csrf": {csrf}}, w.Result().Cookies()[0], "http://console.test")
		for _, cookie := range w.Result().Cookies() {
			if cookie.Name == "pc-session" {
				return cookie
			}
		}
		t.Fatal("login failed")
		return nil
	}
	cookie, cookie2 := login(), login()
	getForm := func() url.Values {
		w := call("GET", "/models/benchmarks", nil, cookie, "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		body := w.Body.String()
		if strings.Contains(body, "<script>owner label") || !strings.Contains(body, "&lt;script&gt;owner label") || !strings.Contains(body, "Estimated first-token") {
			t.Fatal("unsafe label or missing measurement explanation")
		}
		ticket := regexp.MustCompile(`name="ticket" value="([^"]+)"`).FindStringSubmatch(body)[1]
		csrf := csrfPattern.FindStringSubmatch(body)[1]
		return url.Values{"model": {"fixture/text"}, "ticket": {ticket}, "csrf": {csrf}, "preset": {"quick"}, "label": {"test"}, "tests": {"prefill", "thinking"}}
	}
	form := getForm()
	if w := call("POST", "/benchmarks/start", form, cookie, "http://evil.test"); w.Code != 403 {
		t.Fatal("origin bypass", w.Code)
	}
	form.Set("csrf", "bad")
	if w := call("POST", "/benchmarks/start", form, cookie, "http://console.test"); w.Code != 403 {
		t.Fatal("CSRF bypass", w.Code)
	}
	form = getForm()
	form.Set("model", "other")
	if w := call("POST", "/benchmarks/start", form, cookie, "http://console.test"); w.Code != 400 {
		t.Fatal("target bypass", w.Code)
	}
	form = getForm()
	if w := call("POST", "/benchmarks/start", form, cookie2, "http://console.test"); w.Code != 403 {
		t.Fatal("session bypass", w.Code)
	}
	form = getForm()
	if w := call("POST", "/benchmarks/start", form, cookie, "http://console.test"); w.Code != 303 || fake.starts.Load() != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	if fake.spec.Model != "fixture/text" || len(fake.spec.Tests) != 2 || fake.spec.Tests[1] != "thinking" {
		t.Fatal(fake.spec)
	}
	if w := call("POST", "/benchmarks/start", form, cookie, "http://console.test"); w.Code != 400 || fake.starts.Load() != 1 {
		t.Fatal("replayed suite", w.Code)
	}
	for _, path := range []string{"/benchmarks/state", "/benchmarks/results/" + benchmarkFixtureID} {
		w := call("GET", path, nil, cookie, "")
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(path, w.Code, w.Header())
		}
	}
	w := call("GET", "/benchmarks/results/"+benchmarkFixtureID, nil, cookie, "")
	var payload struct {
		Format int
		Run    benchmark.Run
	}
	if json.Unmarshal(w.Body.Bytes(), &payload) != nil || payload.Format != 1 || payload.Run.ID != benchmarkFixtureID {
		t.Fatal(w.Body.String())
	}
	if w := call("GET", "/benchmarks/results/bad", nil, cookie, ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
	if fake.stops.Load() != 0 {
		t.Fatal("GET caused a write")
	}
}

func TestBenchmarkPageWithoutLoadedModelsOrIntegrationCannotStart(t *testing.T) {
	for _, fake := range []BenchmarkService{nil, &benchmarkFake{}} {
		s, err := New(Options{Auth: &adminauth.Auth{}, Benchmarks: fake})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		s.handleBenchmarks(w, httptest.NewRequest("GET", "/models/benchmarks", nil))
		if w.Code != 200 || strings.Contains(w.Body.String(), ">Run benchmark</button>") {
			t.Fatal(w.Code, w.Body.String())
		}
		if fake == nil && !strings.Contains(w.Body.String(), "integration is unavailable") {
			t.Fatal(w.Body.String())
		}
		if fake != nil && !strings.Contains(w.Body.String(), "No loaded text model") {
			t.Fatal(w.Body.String())
		}
	}
}
