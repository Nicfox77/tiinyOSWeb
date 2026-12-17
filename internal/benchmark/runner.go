package benchmark

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"pocket-console/internal/modellane"
)

var Tests = []string{"prefill", "sustained", "concurrency", "thinking"}

const filler = "The quick brown fox jumps over the lazy dog near the riverbank at dawn. Engineers measured the throughput carefully and recorded every result. "

type Spec struct {
	Model  string   `json:"model"`
	Label  string   `json:"label"`
	Preset string   `json:"preset"`
	Tests  []string `json:"tests"`
}
type Sample struct {
	Test      string  `json:"test"`
	Variant   string  `json:"variant"`
	MaxTokens int     `json:"max_tokens"`
	Thinking  bool    `json:"thinking_requested"`
	Metrics   Metrics `json:"metrics"`
	Error     string  `json:"error,omitempty"`
}
type Group struct {
	Parallel     int      `json:"parallel"`
	WallSeconds  float64  `json:"wall_s"`
	AggregateTPS *float64 `json:"aggregate_tok_s"`
	OK           int      `json:"ok"`
	Failed       int      `json:"failed"`
}
type Run struct {
	ID       string            `json:"id"`
	Suite    string            `json:"suite"`
	Spec     Spec              `json:"spec"`
	State    string            `json:"state"`
	Started  time.Time         `json:"started"`
	Finished *time.Time        `json:"finished,omitempty"`
	Context  map[string]string `json:"context,omitempty"`
	After    map[string]string `json:"context_after,omitempty"`
	Samples  []Sample          `json:"samples"`
	Groups   []Group           `json:"concurrency"`
	Log      []string          `json:"log"`
	Message  string            `json:"message,omitempty"`
}

// Runner owns at most one suite. Each request still uses the gateway's shared
// model lane; holding it here would deadlock the gateway and defeat queue tests.
type Runner struct {
	mu      sync.Mutex
	backend Backend
	path    string
	runs    []Run
	active  string
	stop    bool
	Context func(context.Context) map[string]string
}

func New(backend Backend, dir string) (*Runner, error) {
	if backend == nil || !filepath.IsAbs(dir) {
		return nil, errors.New("benchmark backend and private absolute directory required")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("benchmark directory must be private")
	}
	r := &Runner{backend: backend, path: filepath.Join(dir, "runs.json"), runs: []Run{}}
	if _, err := os.Lstat(r.path); err == nil {
		raw, err := readHistory(r.path)
		if err != nil || len(raw) > 8<<20 || json.Unmarshal(raw, &r.runs) != nil || len(r.runs) > 50 {
			return nil, errors.New("benchmark history cannot be read safely")
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	changed := false
	for i := range r.runs {
		if r.runs[i].State == "running" || r.runs[i].State == "stopping" {
			r.runs[i].State = "interrupted"
			r.runs[i].Message = "The console restarted. Inspect Tasks; native completion is unknown. No benchmark request was replayed."
			now := time.Now().UTC()
			r.runs[i].Finished = &now
			changed = true
		}
	}
	if changed {
		if err := r.save(); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// History is larger than a credential record. Keep the same private-file and
// identity checks with a separate bounded reader instead of its 16 KiB budget.
func readHistory(path string) ([]byte, error) {
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Mode().Perm()&0077 != 0 {
		return nil, errors.New("benchmark history must be a regular private file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(before, info) || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("benchmark history changed while opening")
	}
	raw, err := io.ReadAll(io.LimitReader(f, (8<<20)+1))
	if err != nil || len(raw) > 8<<20 {
		return nil, errors.New("benchmark history exceeds its read budget")
	}
	return raw, nil
}

func (r *Runner) save() error                                 { return modellane.Save(r.path, r.runs) }
func (r *Runner) Models(ctx context.Context) ([]Model, error) { return r.backend.Models(ctx) }
func (r *Runner) History() []Run {
	r.mu.Lock()
	defer r.mu.Unlock()
	// Deep copy: the worker appends while HTTP handlers encode snapshots.
	raw, _ := json.Marshal(r.runs)
	var out []Run
	_ = json.Unmarshal(raw, &out)
	return out
}

func (r *Runner) Start(ctx context.Context, spec Spec) (string, error) {
	spec.Label = strings.TrimSpace(spec.Label)
	if spec.Model == "" || len(spec.Model) > 500 || !utf8.ValidString(spec.Label) || utf8.RuneCountInString(spec.Label) > 80 || strings.ContainsAny(spec.Label, "\r\n\x00") || (spec.Preset != "quick" && spec.Preset != "full") || len(spec.Tests) == 0 || len(spec.Tests) > 4 {
		return "", errors.New("choose a loaded text model, a valid preset and at least one test")
	}
	seen := map[string]bool{}
	for _, name := range spec.Tests {
		if !slices.Contains(Tests, name) || seen[name] {
			return "", errors.New("invalid or repeated benchmark test")
		}
		seen[name] = true
	}
	models, err := r.backend.Models(ctx)
	if err != nil {
		return "", err
	}
	if !slices.ContainsFunc(models, func(m Model) bool { return m.ID == spec.Model }) {
		return "", errors.New("selected model is not a loaded chat model; choose it again on Models")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != "" {
		return "", errors.New("a benchmark is already running")
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	if spec.Label == "" {
		spec.Label = "Benchmark"
	}
	spec.Tests = slices.Clone(spec.Tests)
	run := Run{ID: hex.EncodeToString(id[:]), Suite: "ainode-text-v1", Spec: spec, State: "running", Started: time.Now().UTC(), Samples: []Sample{}, Groups: []Group{}, Log: []string{"Accepted. Requests use the shared inference queue."}}
	previous := r.runs
	r.runs = append([]Run{run}, r.runs...)
	if len(r.runs) > 50 {
		r.runs = r.runs[:50]
	}
	if err := r.save(); err != nil {
		r.runs = previous
		return "", errors.New("benchmark could not be saved; no requests were sent")
	}
	r.active = run.ID
	r.stop = false
	go r.execute(run.ID, spec)
	return run.ID, nil
}

func (r *Runner) Stop(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != id || id == "" {
		return errors.New("this benchmark is no longer active")
	}
	r.stop = true
	r.runs[0].State = "stopping"
	r.runs[0].Message = "Stopping after requests already sent finish. Native inference is not cancelled."
	return r.save()
}
func (r *Runner) stopped() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.stop }
func (r *Runner) update(id string, fn func(*Run)) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != id {
		return false
	}
	fn(&r.runs[0])
	if err := r.save(); err != nil {
		r.stop = true
		r.runs[0].Message = "Saving progress failed. Stopping after current requests finish."
		return false
	}
	return true
}
func (r *Runner) metadata() map[string]string {
	if r.Context == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return r.Context(ctx)
}
func (r *Runner) execute(id string, spec Spec) {
	before := r.metadata()
	r.update(id, func(v *Run) { v.Context = before })
	failed := false
	for _, test := range spec.Tests {
		if r.stopped() {
			break
		}
		if !r.update(id, func(v *Run) { v.Log = append(v.Log, "Running "+test) }) {
			break
		}
		switch test {
		case "prefill":
			reps := []int{2, 12, 60}
			if spec.Preset == "full" {
				reps = append(reps, 240)
			}
			for _, n := range reps {
				if r.stopped() {
					break
				}
				if !r.sample(id, spec, test, fmtInt(n)+" filler repetitions", strings.Repeat(filler, n)+"\n\nReply with the single word: ok", 4, false) {
					failed = true
					break
				}
			}
		case "sustained":
			n := 256
			if spec.Preset == "full" {
				n = 1500
			}
			failed = !r.sample(id, spec, test, "single request", "Write a detailed technical explanation of how speculative decoding works in large language model inference. Cover the draft model, verification, acceptance rates, and why throughput varies with content.", n, false)
		case "thinking":
			n := 256
			if spec.Preset == "full" {
				n = 700
			}
			for _, flag := range []bool{false, true} {
				if r.stopped() {
					break
				}
				variant := "off"
				if flag {
					variant = "on"
				}
				if !r.sample(id, spec, test, variant, "A train leaves at 3pm going 60mph. Another leaves at 4pm going 80mph. When does the second catch the first?", n, flag) {
					failed = true
					break
				}
			}
		case "concurrency":
			levels := []int{1, 2, 4}
			n := 64
			if spec.Preset == "full" {
				levels = append(levels, 8)
				n = 160
			}
			for _, parallel := range levels {
				if r.stopped() {
					break
				}
				start := time.Now()
				samples := make([]Sample, parallel)
				var wg sync.WaitGroup
				for i := range parallel {
					wg.Go(func() {
						samples[i] = r.complete(spec, test, fmtInt(parallel)+" callers / request "+fmtInt(i+1), "Explain concept number "+fmtInt(i)+": why memory bandwidth limits token generation on edge devices. Be specific.", n, false)
					})
				}
				wg.Wait()
				group := Group{Parallel: parallel, WallSeconds: time.Since(start).Seconds()}
				tokens := 0
				known := true
				for _, s := range samples {
					if s.Error != "" {
						group.Failed++
						failed = true
					} else {
						group.OK++
					}
					if s.Metrics.OutputTokens == nil {
						known = false
					} else {
						tokens += *s.Metrics.OutputTokens
					}
				}
				if known && group.Failed == 0 && group.WallSeconds > 0 {
					v := float64(tokens) / group.WallSeconds
					group.AggregateTPS = &v
				}
				r.update(id, func(v *Run) { v.Samples = append(v.Samples, samples...); v.Groups = append(v.Groups, group) })
				if failed {
					break
				}
			}
		}
		if failed {
			break
		}
	}
	after := r.metadata()
	r.mu.Lock()
	defer r.mu.Unlock()
	v := &r.runs[0]
	v.After = after
	now := time.Now().UTC()
	v.Finished = &now
	if failed {
		v.State = "failed"
		v.Message = "A request failed. Remaining tests were skipped. Inspect Tasks before another run."
	} else if r.stop {
		v.State = "stopped"
	} else {
		v.State = "done"
	}
	if err := r.save(); err != nil {
		v.State = "failed"
		v.Message = "Saving results failed. Download the in-memory result before restarting."
	}
	r.active = ""
}

func fmtInt(n int) string { return strconv.Itoa(n) }

func (r *Runner) complete(spec Spec, test, variant, prompt string, n int, thinking bool) Sample {
	s := Sample{Test: test, Variant: variant, MaxTokens: n, Thinking: thinking}
	m, err := r.backend.Complete(context.Background(), Request{Model: spec.Model, MaxTokens: n, Messages: []Message{{Role: "user", Content: prompt}}, Template: map[string]bool{"enable_thinking": thinking}, Temperature: 0})
	s.Metrics = m
	// Backend errors must be display-safe; Client never includes vendor bodies.
	if err != nil {
		s.Error = err.Error()
	}
	return s
}
func (r *Runner) sample(id string, spec Spec, test, variant, prompt string, n int, thinking bool) bool {
	s := r.complete(spec, test, variant, prompt, n, thinking)
	saved := r.update(id, func(v *Run) { v.Samples = append(v.Samples, s) })
	return s.Error == "" && saved
}
