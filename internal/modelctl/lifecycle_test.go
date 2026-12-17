package modelctl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLoadVerifiesReadinessAfterAcceptance(t *testing.T) {
	authorized := false
	c := fixture(t, []step{models(installed), running(emptyRunning), post("/start", `{"message":"start loading org/model","progress":0}`),
		running(emptyRunning), running(loadingRunning), running(readyRunning)}, func(c *Config) {
		c.Authorize = func(_ context.Context, a Action, id string) error {
			if a != ActionLoad || id != target {
				t.Error("confirmation did not bind action and target")
			}
			authorized = true
			return nil
		}
	})
	r, err := c.Load(context.Background(), target, LoadOptions{RequireChat: true})
	if err != nil || r.State != StateReady || !r.Changed || !authorized {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestLoadPreflightRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, models, running string
		chat                  bool
		want                  error
	}{
		{"not installed", `{"data":[]}`, "", false, ErrNotInstalled},
		{"downloading", strings.Replace(installed, `"download_status":"downloaded"`, `"download_status":"downloading"`, 1), "", false, ErrNotInstalled},
		{"failed install", strings.Replace(installed, `"status":"downloaded"`, `"status":"failed"`, 1), "", false, ErrNotInstalled},
		{"not chat", strings.Replace(installed, `["main"]`, `["voice"]`, 1), emptyRunning, true, ErrNotChat},
		{"over budget", `{"data":[{"model_id":"org/model","npu_usage":50},{"model_id":"other","npu_usage":51}]}`, `{"running":["other"],"instances":{"running":[]}}`, false, ErrBudget},
		{"missing target cost", `{"data":[{"model_id":"org/model"}]}`, emptyRunning, false, ErrBudgetUnknown},
		{"negative target cost", `{"data":[{"model_id":"org/model","npu_usage":-1}]}`, emptyRunning, false, ErrBudgetUnknown},
		{"unknown occupant", installed, `{"running":["other"],"instances":{"running":[]}}`, false, ErrBudgetUnknown},
		{"unavailable catalog", `{"code":150004}`, "", false, ErrBusy},
		{"unavailable residency", installed, `{}`, false, ErrResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []step{models(tc.models)}
			if tc.running != "" {
				steps = append(steps, running(tc.running))
			}
			c := fixture(t, steps, nil)
			r, err := c.Load(context.Background(), target, LoadOptions{RequireChat: tc.chat})
			if !errors.Is(err, tc.want) || r.Changed {
				t.Fatalf("%+v %v", r, err)
			}
		})
	}
}

func TestGenericLoadAllowsNonChatModels(t *testing.T) {
	body := strings.Replace(installed, `["main"]`, `["embedding"]`, 1)
	c := fixture(t, []step{models(body), running(emptyRunning), post("/start", `{"code":0}`), running(readyRunning)}, nil)
	if r, err := c.Load(context.Background(), target, LoadOptions{}); err != nil || r.State != StateReady {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestExistingInstanceIsNeverRestarted(t *testing.T) {
	for _, tc := range []struct {
		body  string
		state State
		want  error
	}{
		{readyRunning, StateReady, nil}, {loadingRunning, StateLoading, ErrRunning},
		{strings.Replace(readyRunning, `"status":"running"`, `"status":"failed"`, 1), StateFailed, ErrFailed},
		{strings.Replace(readyRunning, `"status":"running"`, `"status":"future-state"`, 1), StateUnknown, ErrRunning},
		{`{"running":["org/model"],"instances":{"running":[]}}`, StateUnknown, ErrRunning},
		{strings.Replace(readyRunning, `"running":["org/model"]`, `"running":[]`, 1), StateUnknown, ErrRunning},
	} {
		c := fixture(t, []step{models(installed), running(tc.body)}, nil)
		r, err := c.Load(context.Background(), target, LoadOptions{})
		if !errors.Is(err, tc.want) || r.State != tc.state || r.Changed {
			t.Fatalf("%+v %v", r, err)
		}
	}
}

func TestFailedOrDisappearedLoadIsNotSuccess(t *testing.T) {
	for _, observations := range [][]step{
		{running(strings.Replace(readyRunning, `"status":"running"`, `"status":"failed"`, 1))},
		{running(strings.Replace(readyRunning, `"status":"running"`, `"status":"error"`, 1))},
		{running(loadingRunning), running(emptyRunning)},
	} {
		steps := []step{models(installed), running(emptyRunning), post("/start", `{"progress":0}`)}
		steps = append(steps, observations...)
		c := fixture(t, steps, nil)
		r, err := c.Load(context.Background(), target, LoadOptions{})
		if !errors.Is(err, ErrFailed) || r.State != StateFailed || !r.Changed || c.pending != nil {
			t.Fatalf("%+v %v", r, err)
		}
	}
}

func TestUnloadRequiresBothListsToBecomeAbsent(t *testing.T) {
	instanceOnly := strings.Replace(readyRunning, `"running":["org/model"]`, `"running":[]`, 1)
	flatOnly := `{"running":["org/model"],"instances":{"running":[]}}`
	c := fixture(t, []step{models(installed), running(readyRunning), post("/stop", `{"removed_container_ids":["instance-1"]}`),
		running(instanceOnly), running(flatOnly), running(emptyRunning)}, nil)
	r, err := c.Unload(context.Background(), target)
	if err != nil || r.State != StateAbsent || !r.Changed {
		t.Fatalf("%+v %v", r, err)
	}
	c = fixture(t, []step{models(installed), running(emptyRunning)}, nil)
	r, err = c.Unload(context.Background(), target)
	if err != nil || r.State != StateAbsent || r.Changed {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestDeleteBlocksAnyResidentInstance(t *testing.T) {
	for _, body := range []string{readyRunning, loadingRunning,
		strings.Replace(readyRunning, `"status":"running"`, `"status":"failed"`, 1),
		strings.Replace(readyRunning, `"status":"running"`, `"status":""`, 1),
		strings.Replace(readyRunning, `"running":["org/model"]`, `"running":[]`, 1),
		`{"running":["org/model"],"instances":{"running":[]}}`,
	} {
		c := fixture(t, []step{models(installed), running(body)}, func(c *Config) { c.Features.Delete = true })
		r, err := c.Delete(context.Background(), target)
		if !errors.Is(err, ErrRunning) || r.Changed {
			t.Fatalf("%+v %v", r, err)
		}
	}
}

func TestDeleteWaitsForCatalogAbsence(t *testing.T) {
	c := fixture(t, []step{models(installed), running(emptyRunning),
		{method: "DELETE", uri: modelPath(target, ""), status: 204}, models(installed), models(`[]`)}, func(c *Config) { c.Features.Delete = true })
	r, err := c.Delete(context.Background(), target)
	if err != nil || r.State != StateAbsent || !r.Changed {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestDownloadRequiresVerifiedCatalogAndInstallationRecheck(t *testing.T) {
	c := fixture(t, []step{models(`[]`), get("/api/v1/models/online_models", installed), post("/download", `{"status":"downloading","progress":0}`),
		models(`[]`), models(installed)}, func(c *Config) { c.Features = Features{OnlineCatalog: true, Download: true} })
	r, err := c.Download(context.Background(), target)
	if err != nil || r.State != StateAccepted || !r.Changed {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err = c.Load(context.Background(), target, LoadOptions{}); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	r, err = c.Reconcile(context.Background())
	if err != nil || r.State != StateUnknown {
		t.Fatalf("%+v %v", r, err)
	}
	r, err = c.Reconcile(context.Background())
	if err != nil || r.State != StateInstalled || c.pending != nil {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestDownloadRefusalsAndNoop(t *testing.T) {
	for _, tc := range []struct {
		steps    []step
		features Features
		want     error
		state    State
	}{
		{nil, Features{Download: true}, ErrUnsupported, StateUnknown},
		{[]step{models(`[]`), get("/api/v1/models/online_models", `[]`)}, Features{Download: true, OnlineCatalog: true}, ErrUnsupported, StateUnknown},
		{[]step{models(installed)}, Features{Download: true, OnlineCatalog: true}, nil, StateInstalled},
	} {
		c := fixture(t, tc.steps, func(c *Config) { c.Features = tc.features })
		r, err := c.Download(context.Background(), target)
		if !errors.Is(err, tc.want) || r.State != tc.state || r.Changed {
			t.Fatalf("%+v %v", r, err)
		}
	}
}

func TestBusyOrExplicitRefusalDoesNotReplay(t *testing.T) {
	for _, reply := range []step{
		post("/start", `{"code":150004,"message":"busy"}`),
		post("/start", `{"error":{"code":150004}}`),
		post("/start", `{"code":400,"msg":"Error starting model."}`),
		{method: "POST", uri: modelPath(target, "/start"), status: 401, body: `{"error":"denied"}`},
	} {
		c := fixture(t, []step{models(installed), running(emptyRunning), reply}, nil)
		r, err := c.Load(context.Background(), target, LoadOptions{})
		if err == nil || errors.Is(err, ErrAmbiguous) || r.State == StateReady || c.pending != nil {
			t.Fatalf("%+v %v", r, err)
		}
	}
}

func TestMalformedOrAmbiguousMutationBlocksFurtherWrites(t *testing.T) {
	for _, reply := range []step{
		post("/start", `<html>not a device reply</html>`), post("/start", `null`), post("/start", ` null `),
		post("/start", `[]`), post("/start", `{"code":"wrong"}`), post("/start", `{"message":`),
		{method: "POST", uri: modelPath(target, "/start"), status: 504, body: `{"error":"gateway timeout"}`},
		{method: "POST", uri: modelPath(target, "/start"), status: 408},
	} {
		c := fixture(t, []step{models(installed), running(emptyRunning), reply, running(emptyRunning), running(readyRunning)}, nil)
		r, err := c.Load(context.Background(), target, LoadOptions{})
		if !errors.Is(err, ErrAmbiguous) || r.State != StateUnknown {
			t.Fatalf("%+v %v", r, err)
		}
		for _, a := range []Action{ActionLoad, ActionUnload, ActionDownload, ActionDelete} {
			if _, err = invoke(c, context.Background(), a); !errors.Is(err, ErrPending) {
				t.Fatal(err)
			}
		}
		r, err = c.Reconcile(context.Background())
		if err != nil || r.State != StateUnknown || c.pending == nil {
			t.Fatalf("%+v %v", r, err)
		}
		r, err = c.Reconcile(context.Background())
		if err != nil || r.State != StateReady || c.pending != nil {
			t.Fatalf("%+v %v", r, err)
		}
	}
}

func TestVerificationFailureRemainsUnresolved(t *testing.T) {
	for _, body := range []string{`{"code":150004}`, `{}`, `not JSON`} {
		c := fixture(t, []step{models(installed), running(emptyRunning), post("/start", `{}`), running(body), running(readyRunning)}, nil)
		r, err := c.Load(context.Background(), target, LoadOptions{})
		if !errors.Is(err, ErrAmbiguous) || r.State == StateReady || c.pending == nil {
			t.Fatalf("%+v %v", r, err)
		}
		if _, err = c.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMutationTimeoutDoesNotReplayOrExposeTransportError(t *testing.T) {
	var writes atomic.Int32
	c := fixture(t, []step{models(installed), running(emptyRunning)}, func(c *Config) {
		original := c.HTTPClient.Transport
		if original == nil {
			original = http.DefaultTransport
		}
		c.MutationTimeout = 10 * time.Millisecond
		c.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost {
				writes.Add(1)
				<-r.Context().Done()
				return nil, fmt.Errorf("%s: %w", testKey, r.Context().Err())
			}
			return original.RoundTrip(r)
		})}
	})
	r, err := c.Load(context.Background(), target, LoadOptions{})
	if !errors.Is(err, ErrAmbiguous) || !errors.Is(err, context.DeadlineExceeded) || r.State != StateUnknown {
		t.Fatalf("%+v %v", r, err)
	}
	if strings.Contains(fmt.Sprintf("%#v %+v", err, err), testKey) {
		t.Fatal("transport key leaked")
	}
	if _, err = c.Load(context.Background(), target, LoadOptions{}); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	if writes.Load() != 1 {
		t.Fatal("mutation replayed")
	}
}

func TestOperationTimeoutIncludesReadiness(t *testing.T) {
	// The next observation is scheduled after the overall deadline; no extra
	// reads or writes occur. Acceptance must remain unknown, never ready.
	c := fixture(t, []step{models(installed), running(emptyRunning), post("/start", `{}`), running(emptyRunning)}, func(c *Config) {
		c.OperationTimeout = 100 * time.Millisecond
		c.PollInterval = time.Second
	})
	r, err := c.Load(context.Background(), target, LoadOptions{})
	if !errors.Is(err, ErrAmbiguous) || !errors.Is(err, context.DeadlineExceeded) || r.State != StateUnknown || c.pending == nil {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestActionsAreSerializedThroughVerification(t *testing.T) {
	postSeen := make(chan struct{})
	releaseVerification := make(chan struct{})
	var mu sync.Mutex
	var requests []string
	runningReads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.RequestURI)
		if r.RequestURI == "/api/v1/models/running" {
			runningReads++
		}
		n := runningReads
		mu.Unlock()
		switch {
		case r.RequestURI == "/api/v1/models/":
			_, _ = io.WriteString(w, installed)
		case r.Method == "POST":
			close(postSeen)
			_, _ = io.WriteString(w, `{}`)
		case n == 1:
			_, _ = io.WriteString(w, emptyRunning)
		default:
			select {
			case <-releaseVerification:
			case <-r.Context().Done():
				return
			}
			_, _ = io.WriteString(w, readyRunning)
		}
	}))
	defer srv.Close()
	c, err := New(Config{BaseURL: srv.URL, Key: testKey, HTTPClient: srv.Client(), OperationTimeout: time.Second,
		Authorize: func(context.Context, Action, string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := c.Load(context.Background(), target, LoadOptions{}); done <- err }()
	<-postSeen
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err = c.Unload(ctx, target); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	close(releaseVerification)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 4 {
		t.Fatalf("actions overlapped: %v", requests)
	}
}

func number(n float64) *float64 { return &n }

func TestResidencyBudgetConservativeAccounting(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		cost, other, instance *float64
		occupant              bool
		want                  error
	}{
		{"empty", number(50), nil, nil, false, nil}, {"exact boundary", number(50), number(50), nil, true, nil},
		{"fraction", number(50.5), number(49.6), nil, true, ErrBudget},
		{"over", number(50), number(51), nil, true, ErrBudget},
		{"zero target", number(0), number(100), nil, true, nil},
		{"missing target", nil, nil, nil, false, ErrBudgetUnknown},
		{"missing occupant", number(50), nil, nil, true, ErrBudgetUnknown},
		{"negative", number(-1), nil, nil, false, ErrBudgetUnknown},
		{"invalid huge", number(101), nil, nil, false, ErrBudgetUnknown},
		{"NaN", number(math.NaN()), nil, nil, false, ErrBudgetUnknown},
		{"Inf", number(math.Inf(1)), nil, nil, false, ErrBudgetUnknown},
		{"instance fallback", number(50), nil, number(50), true, nil},
		{"larger instance", number(50), number(20), number(51), true, ErrBudget},
		{"larger catalog", number(50), number(51), number(20), true, ErrBudget},
		{"invalid instance", number(50), number(10), number(-1), true, ErrBudgetUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			targetModel := Model{ID: target, NPUUsage: tc.cost}
			models := []Model{targetModel, {ID: "other", NPUUsage: tc.other}}
			r := Running{}
			if tc.occupant {
				r.IDs = []string{"other"}
			}
			if tc.instance != nil {
				r.Instances.Running = []Instance{{ModelID: "other", NPUUsage: tc.instance, Status: "loading"}}
			}
			if err := budget(models, r, targetModel); !errors.Is(err, tc.want) {
				t.Fatal(err)
			}
		})
	}
	r := Running{}
	r.Instances.Running = []Instance{{ModelID: "other", NPUUsage: number(5)}, {ModelID: "other", NPUUsage: number(5)}}
	if err := budget(nil, r, Model{NPUUsage: number(50)}); !errors.Is(err, ErrBudgetUnknown) {
		t.Fatal(err)
	}
}

func TestRunningReadinessRequiresUnambiguousStatus(t *testing.T) {
	r := Running{IDs: []string{target}}
	if r.state(target) != StateUnknown {
		t.Fatal("flat ID promoted to ready")
	}
	r.Instances.Running = []Instance{{ModelID: target, Status: "running"}, {ModelID: target, Status: "loading"}}
	if r.state(target) != StateUnknown {
		t.Fatal("conflicting instances promoted to ready")
	}
	if r.state("missing") != StateAbsent {
		t.Fatal("missing should be absent")
	}
}

func TestReconcileRequiresPendingAction(t *testing.T) {
	c := fixture(t, nil, nil)
	if _, err := c.Reconcile(context.Background()); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestAmbiguousUnloadMustBeReconciledBeforeDelete(t *testing.T) {
	c := fixture(t, []step{models(installed), running(readyRunning),
		{method: "POST", uri: modelPath(target, "/stop"), status: 504},
		running(readyRunning), running(emptyRunning),
		models(installed), running(emptyRunning), {method: "DELETE", uri: modelPath(target, ""), status: 204}, models(`[]`),
	}, func(c *Config) { c.Features.Delete = true })
	if _, err := c.Unload(context.Background(), target); !errors.Is(err, ErrAmbiguous) {
		t.Fatal(err)
	}
	if _, err := c.Delete(context.Background(), target); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	if r, err := c.Reconcile(context.Background()); err != nil || r.State != StateReady || c.pending == nil {
		t.Fatalf("%+v %v", r, err)
	}
	if r, err := c.Reconcile(context.Background()); err != nil || r.State != StateAbsent || c.pending != nil {
		t.Fatalf("%+v %v", r, err)
	}
	if r, err := c.Delete(context.Background(), target); err != nil || r.State != StateAbsent {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestReconcileBusyPreservesUnresolvedOutcome(t *testing.T) {
	c := fixture(t, []step{models(installed), running(emptyRunning),
		{method: "POST", uri: modelPath(target, "/start"), status: 504},
		running(`{"code":150004}`), running(readyRunning),
	}, nil)
	if _, err := c.Load(context.Background(), target, LoadOptions{}); !errors.Is(err, ErrAmbiguous) {
		t.Fatal(err)
	}
	r, err := c.Reconcile(context.Background())
	var de *Error
	if !errors.Is(err, ErrBusy) || !errors.Is(err, ErrAmbiguous) || !errors.As(err, &de) || de.Code != 150004 || r.State != StateUnknown || c.pending == nil {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := c.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestAmbiguousDeleteAndDownloadReconcileWithoutReplay(t *testing.T) {
	for _, action := range []Action{ActionDelete, ActionDownload} {
		t.Run(string(action), func(t *testing.T) {
			var steps []step
			want := StateAbsent
			if action == ActionDelete {
				steps = []step{models(installed), running(emptyRunning), {method: "DELETE", uri: modelPath(target, ""), status: 504}, models(installed), models(`[]`)}
			} else {
				steps = []step{models(`[]`), get("/api/v1/models/online_models", installed), {method: "POST", uri: modelPath(target, "/download"), status: 504}, models(`[]`), models(installed)}
				want = StateInstalled
			}
			c := fixture(t, steps, func(c *Config) { c.Features = Features{Delete: true, Download: true, OnlineCatalog: true} })
			if _, err := invoke(c, context.Background(), action); !errors.Is(err, ErrAmbiguous) {
				t.Fatal(err)
			}
			if r, err := c.Reconcile(context.Background()); err != nil || r.State != StateUnknown || c.pending == nil {
				t.Fatalf("%+v %v", r, err)
			}
			if r, err := c.Reconcile(context.Background()); err != nil || r.State != want || c.pending != nil {
				t.Fatalf("%+v %v", r, err)
			}
		})
	}
}

func TestRunningInstalledCatalogStatusStillRequiresRuntimeEvidence(t *testing.T) {
	body := strings.Replace(installed, `"status":"downloaded"`, `"status":"running"`, 1)
	c := fixture(t, []step{models(body), running(readyRunning), post("/stop", `{"code":0}`), running(emptyRunning)}, nil)
	r, err := c.Unload(context.Background(), target)
	if err != nil || r.State != StateAbsent || !r.Changed {
		t.Fatalf("%+v %v", r, err)
	}
	// A catalog's running label never promotes a flat resident ID to readiness.
	c = fixture(t, []step{models(body), running(`{"running":["org/model"],"instances":{"running":[]}}`)}, nil)
	r, err = c.Load(context.Background(), target, LoadOptions{})
	if !errors.Is(err, ErrRunning) || r.State != StateUnknown || r.Changed {
		t.Fatalf("%+v %v", r, err)
	}
	if (Model{Status: "running", DownloadStatus: "downloading"}).InstalledComplete() {
		t.Fatal("incomplete download promoted")
	}
}
