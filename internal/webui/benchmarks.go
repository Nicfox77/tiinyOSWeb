package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"pocket-console/internal/benchmark"
)

type BenchmarkService interface {
	Models(context.Context) ([]benchmark.Model, error)
	Start(context.Context, benchmark.Spec) (string, error)
	Stop(string) error
	History() []benchmark.Run
}

func benchmarkNumber(v any) string {
	switch n := v.(type) {
	case *int:
		if n != nil {
			return fmt.Sprint(*n)
		}
	case *float64:
		if n != nil {
			return fmt.Sprintf("%.2f", *n)
		}
	case float64:
		return fmt.Sprintf("%.2f", n)
	}
	return "—"
}
func (s *Server) benchmarkView(r *http.Request) view {
	// Saved results must remain readable when device state is unavailable.
	pref, attr := themePreference(r)
	v := view{Title: "Text benchmarks", ActiveNav: "models", Build: Build{Version: s.version, Mode: "live"}, Authenticated: true, CSRF: s.auth.CSRF(r), SourceLabel: s.provider.Describe(), ThemePref: pref, ThemeAttr: attr}
	if s.benchmarks == nil {
		return v
	}
	v.BenchmarkEnabled = true
	v.BenchmarkHistory = s.benchmarks.History()
	for _, run := range v.BenchmarkHistory {
		if run.State == "running" || run.State == "stopping" {
			v.BenchmarkActive = run.ID
		}
	}
	selected, compare := r.URL.Query().Get("run"), r.URL.Query().Get("compare")
	if selected == "" && len(v.BenchmarkHistory) > 0 {
		selected = v.BenchmarkHistory[0].ID
	}
	for _, run := range v.BenchmarkHistory {
		if run.ID == selected {
			v.BenchmarkRuns = append([]benchmark.Run{run}, v.BenchmarkRuns...)
		}
		if run.ID == compare && compare != selected {
			v.BenchmarkRuns = append(v.BenchmarkRuns, run)
		}
	}
	return v
}
func (s *Server) handleBenchmarks(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		http.Error(w, "Benchmarks require sign-in", 403)
		return
	}
	v := s.benchmarkView(r)
	if s.benchmarks != nil {
		models, err := s.benchmarks.Models(r.Context())
		if err != nil {
			v.ErrorMessage = err.Error()
		} else {
			v.BenchmarkModels = models
		}
		for _, m := range models {
			ticket, err := s.confirmations.issue(confirmation{Session: s.auth.CSRF(r), Area: "benchmarks", ID: m.ID, Action: "start"})
			if err == nil {
				if v.BenchmarkTickets == nil {
					v.BenchmarkTickets = map[string]string{}
				}
				v.BenchmarkTickets[m.ID] = ticket
			}
		}
	}
	s.render(w, r, 200, "benchmarks", v)
}
func (s *Server) handleBenchmarkState(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil || s.benchmarks == nil {
		http.Error(w, "Benchmarks unavailable", 503)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.renderFragment(w, r, 200, "benchmark-results", s.benchmarkView(r))
}
func (s *Server) benchmarkError(w http.ResponseWriter, r *http.Request, status int, err error) {
	v := s.benchmarkView(r)
	v.ErrorMessage = err.Error()
	s.render(w, r, status, "benchmarks", v)
}
func (s *Server) handleBenchmarkStart(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil || s.benchmarks == nil {
		http.Error(w, "Benchmarks unavailable", 503)
		return
	}
	model := r.PostForm.Get("model")
	// Each model's form carries a session/target-bound one-use ticket. A lost
	// POST response cannot replay a suite even after the previous run finishes.
	if !s.confirmations.consume(r.PostForm.Get("ticket"), confirmation{Session: s.auth.CSRF(r), Area: "benchmarks", ID: model, Action: "start"}) {
		s.benchmarkError(w, r, 400, fmt.Errorf("Refresh Benchmarks for a fresh start button. Inspect existing results before starting another run."))
		return
	}
	id, err := s.benchmarks.Start(r.Context(), benchmark.Spec{Model: model, Label: r.PostForm.Get("label"), Preset: r.PostForm.Get("preset"), Tests: r.PostForm["tests"]})
	if err != nil {
		s.benchmarkError(w, r, 400, err)
		return
	}
	http.Redirect(w, r, "/models/benchmarks?run="+url.QueryEscape(id), http.StatusSeeOther)
}
func (s *Server) handleBenchmarkStop(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil || s.benchmarks == nil {
		http.Error(w, "Benchmarks unavailable", 503)
		return
	}
	if err := s.benchmarks.Stop(r.PostForm.Get("id")); err != nil {
		s.benchmarkError(w, r, 400, err)
		return
	}
	http.Redirect(w, r, "/models/benchmarks", http.StatusSeeOther)
}
func (s *Server) handleBenchmarkDownload(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil || s.benchmarks == nil {
		http.Error(w, "Benchmarks unavailable", 503)
		return
	}
	if !validBenchmarkID(r.PathValue("id")) {
		http.Error(w, "Benchmark result not found", 404)
		return
	}
	for _, run := range s.benchmarks.History() {
		if run.ID == r.PathValue("id") {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Disposition", `attachment; filename="benchmark-`+run.ID+`.json"`)
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(struct {
				Format int           `json:"format"`
				Notes  []string      `json:"notes"`
				Run    benchmark.Run `json:"run"`
			}{1, []string{
				"Wall time includes application gateway queueing and HTTP overhead. Native timing fields are reported separately; absent values are null.",
				"First-token latency is estimated from native prefill plus one decode token; it is not a measured streaming TTFT.",
				"Concurrency measures callers queued through the shared gateway, not native batching. Other clients may affect every result.",
				"Thinking is requested via enable_thinking; models may ignore it. Token limits are ceilings, not guaranteed output lengths. No warm-up or cache flush is performed.",
			}, run})
			return
		}
	}
	http.Error(w, "Benchmark result not found", 404)
}

// Keep JSON result IDs fixed-format before using them in headers or links.
func validBenchmarkID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == ""
}

// Only the latest successful sustained sample is shown. Avoid combining a
// historical token rate and a live sensor value into a bogus efficiency figure.
func latestSustained(history []benchmark.Run) map[string]any {
	for _, run := range history {
		if run.State != "done" || run.Finished == nil {
			continue
		}
		for _, sample := range run.Samples {
			m := sample.Metrics
			if sample.Test != "sustained" || sample.Error != "" || (m.PrefillTPS == nil && m.DecodeTPS == nil) {
				continue
			}
			return map[string]any{"model": run.Spec.Model, "at": run.Finished, "prefill": m.PrefillTPS, "decode": m.DecodeTPS}
		}
	}
	return nil
}
