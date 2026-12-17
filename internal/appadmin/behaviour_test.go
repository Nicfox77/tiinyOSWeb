package appadmin

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestACanceledMutatingCallLeavesTheOutcomeUnknown(t *testing.T) {
	ts := newTestServer(t, blockingHandler)
	client := newTestClient(t, ts, Config{Key: "secret-key", StartTimeout: time.Minute})

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	result, err := client.Start(ctx, "open-webui")
	if err == nil {
		t.Fatal("a canceled call must report the cancellation")
	}
	if !errors.Is(err, ErrCanceled) {
		t.Errorf("the error is %v, want a canceled error", err)
	}
	// The request was sent, so the device may still be starting the
	// container. The outcome has to be reported as unknown.
	if result == nil || !result.Ambiguous() {
		t.Errorf("the result is %+v, want an ambiguous outcome", result)
	}
}

func TestACanceledReadIsACanceledError(t *testing.T) {
	ts := newTestServer(t, blockingHandler)
	client := newTestClient(t, ts, Config{Key: "secret-key", Timeout: time.Minute})

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	_, err := client.List(ctx)
	if err == nil {
		t.Fatal("a canceled call must be reported")
	}
	if !errors.Is(err, ErrCanceled) {
		t.Errorf("the error is %v, want a canceled error", err)
	}
}

func TestACallerDeadlineIsHonoured(t *testing.T) {
	ts := newTestServer(t, blockingHandler)
	client := newTestClient(t, ts, Config{Key: "secret-key", Timeout: time.Minute})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	_, err := client.List(ctx)
	if err == nil {
		t.Fatal("a call that runs out of time must be reported")
	}
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("the error is %v, want a timeout error", err)
	}
}

func TestAMutatingCallIsSentExactlyOnce(t *testing.T) {
	// Nothing in this package retries, and the transport only replays
	// idempotent methods, so a mutating call reaches the device once. A
	// duplicate would be a second install or a second removal of a service
	// the first call is still working on.
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusInternalServerError, `{"detail":"the device is busy"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	if _, err := client.Start(context.Background(), "open-webui"); err == nil {
		t.Fatal("the refusal must be reported")
	}
	if _, err := client.Remove(context.Background(), "open-webui"); err == nil {
		t.Fatal("the refusal must be reported")
	}

	seen := ts.requests()
	if len(seen) != 2 {
		t.Errorf("the device saw %d requests, want one per call", len(seen))
	}
}

func TestAnOversizedChunkedAnswerIsRefused(t *testing.T) {
	// A device that answers with a chunked body sends no length, so the
	// cap has to hold on the streaming path as well.
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("the test server cannot stream")
			return
		}
		flusher.Flush()
		_, _ = w.Write([]byte(`["`))
		for i := 0; i < 64; i++ {
			_, _ = w.Write([]byte(strings.Repeat("x", 64)))
		}
	})
	client := newTestClient(t, ts, Config{Key: "secret-key", MaxBodyBytes: 128})

	_, err := client.List(context.Background())
	if err == nil {
		t.Fatal("an oversized answer must be refused")
	}
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("the error is %v, want a too large error", err)
	}
}

func TestASummarySurvivesAFailedUsageSnapshot(t *testing.T) {
	// The services are still worth showing when the numbers are not
	// available, so a failed snapshot must not lose the rows.
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/resource-usage") {
			writeJSON(w, http.StatusInternalServerError, `{"detail":"the snapshot is not ready"}`)
			return
		}
		serveFixture(t, w, "services.json")
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	rows, err := client.Summary(context.Background())
	if err != nil {
		t.Fatalf("summarising: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("the summary holds %d rows, want 3", len(rows))
	}
	if rows[0].MemoryBytes != 0 {
		t.Errorf("the first row uses %d bytes, want 0", rows[0].MemoryBytes)
	}
}

func TestAnInstallWhoseStartIsAmbiguousStillReportsTheCreation(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/start") {
			<-r.Context().Done()
			return
		}
		writeJSON(w, http.StatusOK, `{"id":"tailscale","status":"stopped"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key", StartTimeout: 50 * time.Millisecond})

	result, err := client.Install(context.Background(), InstallRequest{
		AppID:       "tailscale",
		ServiceID:   "tailscale",
		Credentials: map[string]string{CredentialTailscaleAuthKey: "tskey-auth-0123456789"},
		Start:       true,
	})
	if err != nil {
		t.Fatalf("installing: %v", err)
	}
	if !result.Confirmed() {
		t.Errorf("the creation is %v, want confirmed", result.Outcome)
	}
	if result.StartOutcome != OutcomeAmbiguous {
		t.Errorf("the start is %v, want ambiguous", result.StartOutcome)
	}
	if result.Started {
		t.Error("an ambiguous start must not be reported as started")
	}
}

func TestTheConfirmHelpersGiveUpOnARealError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusInternalServerError, `{"detail":"the device is busy"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key", PollInterval: time.Millisecond})

	if _, err := client.ConfirmInstalled(context.Background(), "open-webui"); err == nil {
		t.Error("ConfirmInstalled must report a real error")
	}
	gone, err := client.ConfirmAbsent(context.Background(), "open-webui")
	if err == nil {
		t.Error("ConfirmAbsent must report a real error")
	}
	if gone {
		t.Error("ConfirmAbsent must not claim the service is gone")
	}
}

func TestTheClientIsSafeForConcurrentMutations(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"id":"tailscale","status":"running","success":true}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := client.Start(context.Background(), "open-webui"); err != nil {
				t.Errorf("starting: %v", err)
			}
			if _, err := client.Install(context.Background(), InstallRequest{
				AppID:       "tailscale",
				ServiceID:   "tailscale",
				Credentials: map[string]string{CredentialTailscaleAuthKey: "tskey-auth-0123456789"},
			}); err != nil {
				t.Errorf("installing: %v", err)
			}
		}()
	}
	wg.Wait()
}

func TestNoExportedFunctionTakesAComposeDocument(t *testing.T) {
	// The device installs a service from a compose file, so the boundary
	// that keeps arbitrary YAML away from the device is the shape of the
	// exported API. This checks the source, not the implementation, so a
	// new entry point cannot quietly open the boundary.
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("reading the package directory: %v", err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", name, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || !fn.Name.IsExported() || fn.Type.Params == nil {
				continue
			}
			for _, field := range fn.Type.Params.List {
				text := fieldText(field)
				lower := strings.ToLower(text)
				for _, forbidden := range []string{"compose", "yaml", "document"} {
					if strings.Contains(lower, forbidden) {
						t.Errorf("the exported function %s takes %q, which can carry a document",
							fn.Name.Name, text)
					}
				}
			}
		}
	}
}

// fieldText describes a parameter field for the check above.
func fieldText(field *ast.Field) string {
	names := make([]string, 0, len(field.Names))
	for _, name := range field.Names {
		names = append(names, name.Name)
	}
	typeName := ""
	if ident, ok := field.Type.(*ast.Ident); ok {
		typeName = ident.Name
	}
	if typeName == "" {
		typeName = "..."
	}
	if len(names) == 0 {
		return typeName
	}
	return strings.Join(names, ", ") + " " + typeName
}

func TestANegativeBudgetIsRefused(t *testing.T) {
	// A caller that computes a deadline by subtraction can land on a
	// negative number, and a negative budget would remove the bound.
	if _, err := New(Config{Timeout: -1}); err == nil {
		t.Error("a negative timeout must be refused")
	}
	if _, err := New(Config{MutationTimeout: -1}); err == nil {
		t.Error("a negative mutation timeout must be refused")
	}
	if _, err := New(Config{StartTimeout: -1}); err == nil {
		t.Error("a negative start timeout must be refused")
	}
}

func TestAnImpossibleSizeCapIsRefused(t *testing.T) {
	// The cap is read with a sentinel one byte over it, so a cap at the top
	// of the range would wrap the counter and read nothing at all.
	if _, err := New(Config{MaxBodyBytes: math.MaxInt64}); err == nil {
		t.Error("a cap at the top of the range must be refused")
	}
	if _, err := Authenticate(context.Background(), AuthConfig{MaxBodyBytes: math.MaxInt64}, "TNYM000", "pw"); err == nil {
		t.Error("a cap at the top of the range must be refused")
	}
}

func TestALifecycleAnswerWithACodeAndAStateIsNotARefusal(t *testing.T) {
	// The device's error envelope carries a code and a message. A lifecycle
	// answer carries the runtime state, and a code next to that state is
	// not a refusal.
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"code":200,"status":"running","message":"started"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	result, err := client.Start(context.Background(), "open-webui")
	if err != nil {
		t.Fatalf("starting: %v", err)
	}
	if !result.Confirmed() {
		t.Errorf("the outcome is %v, want confirmed", result.Outcome)
	}
	if result.Status != "running" {
		t.Errorf("the status is %q, want running", result.Status)
	}
}
