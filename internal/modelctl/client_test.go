package modelctl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const testKey = "test-only-bearer-key"
const target = "org/model"
const emptyRunning = `{"running":[],"instances":{"running":[]}}`
const installed = `{"object":"list","data":[{"model_id":"org/model","type":"Text Generation","capabilities":["main"],"npu_usage":50,"status":"downloaded","download_status":"downloaded"}]}`
const readyRunning = `{"running":["org/model"],"instances":{"running":[{"model_id":"org/model","instance_id":"instance-1","status":"running","npu_usage":50}]}}`
const loadingRunning = `{"running":["org/model"],"instances":{"running":[{"model_id":"org/model","instance_id":"instance-1","status":"loading","npu_usage":50}]}}`

type step struct {
	method, uri, body string
	status            int
}

func get(uri, body string) step { return step{method: "GET", uri: uri, body: body} }
func post(suffix, body string) step {
	return step{method: "POST", uri: "/api/v1/models/org%2Fmodel" + suffix, body: body}
}
func models(body string) step  { return get("/api/v1/models/", body) }
func running(body string) step { return get("/api/v1/models/running", body) }

func fixture(t *testing.T, steps []step, configure func(*Config)) *Client {
	t.Helper()
	var mu sync.Mutex
	next := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if next >= len(steps) {
			t.Errorf("unexpected HTTP %s %s", r.Method, r.RequestURI)
			w.WriteHeader(500)
			return
		}
		s := steps[next]
		next++
		if r.Method != s.method || r.RequestURI != s.uri {
			t.Errorf("request %d: %s %s, want %s %s", next, r.Method, r.RequestURI, s.method, s.uri)
		}
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Error("missing bearer")
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Error("missing JSON Accept")
		}
		if r.Host != GatewayVirtualHost {
			t.Errorf("Host = %s", r.Host)
		}
		if b, _ := io.ReadAll(r.Body); len(b) != 0 {
			t.Error("unexpected request body")
		}
		if strings.Contains(r.RequestURI, "npu") || strings.HasSuffix(r.RequestURI, "/stream") || strings.HasPrefix(r.RequestURI, "/v1/") {
			t.Error("forbidden route")
		}
		w.Header().Set("Content-Type", "application/json")
		if s.status != 0 {
			w.WriteHeader(s.status)
		}
		_, _ = io.WriteString(w, s.body)
	}))
	t.Cleanup(func() {
		srv.Close()
		mu.Lock()
		defer mu.Unlock()
		if next != len(steps) {
			t.Errorf("used %d of %d requests", next, len(steps))
		}
	})
	cfg := Config{BaseURL: srv.URL, Key: testKey, HTTPClient: srv.Client(),
		Authorize:    func(context.Context, Action, string) error { return nil },
		PollInterval: time.Millisecond, OperationTimeout: time.Second}
	if configure != nil {
		configure(&cfg)
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNewValidation(t *testing.T) {
	for _, base := range []string{"", "ftp://device", "http://", "http://" + "user:password@device", "http://device/api", "http://device/?x=1", "http://device?", "http://device/#", "http://device/#fragment", "http://device/%2F"} {
		t.Run(base, func(t *testing.T) {
			_, err := New(Config{BaseURL: base, Key: testKey})
			if !errors.Is(err, ErrInvalid) || strings.Contains(fmt.Sprint(err), base) && base != "" {
				t.Fatalf("unsafe/incorrect error %v", err)
			}
		})
	}
	for _, change := range []func(*Config){
		func(c *Config) { c.Key = "" }, func(c *Config) { c.Key = "key\r\nInjected: yes" },
		func(c *Config) { c.RequestTimeout = -1 }, func(c *Config) { c.MutationTimeout = -1 },
		func(c *Config) { c.OperationTimeout = -1 }, func(c *Config) { c.PollInterval = -1 },
		func(c *Config) { c.MaxBodyBytes = -1 }, func(c *Config) { c.MaxBodyBytes = 1<<63 - 1 },
	} {
		cfg := Config{BaseURL: "http://device.invalid", Key: testKey}
		change(&cfg)
		if _, err := New(cfg); !errors.Is(err, ErrInvalid) {
			t.Fatalf("got %v", err)
		}
	}
}

func TestAuthorizationAndFeatureGatesMakeNoCalls(t *testing.T) {
	for _, action := range []Action{ActionLoad, ActionUnload, ActionDelete, ActionDownload} {
		t.Run(string(action), func(t *testing.T) {
			for _, auth := range []Authorizer{nil, func(context.Context, Action, string) error { return errors.New("password=" + testKey) }} {
				c := fixture(t, nil, func(c *Config) { c.Authorize = auth })
				_, err := invoke(c, context.Background(), action)
				if !errors.Is(err, ErrUnauthorized) || strings.Contains(fmt.Sprintf("%+v %#v", err, err), testKey) {
					t.Fatalf("got %v", err)
				}
			}
		})
	}
	c := fixture(t, nil, nil)
	for _, a := range []Action{ActionDelete, ActionDownload} {
		if _, err := invoke(c, context.Background(), a); !errors.Is(err, ErrUnsupported) {
			t.Fatal(err)
		}
	}
	if _, err := c.OnlineCatalog(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := c.DownloadProgress(context.Background(), target); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
}

func invoke(c *Client, ctx context.Context, a Action) (Result, error) {
	switch a {
	case ActionLoad:
		return c.Load(ctx, target, LoadOptions{})
	case ActionUnload:
		return c.Unload(ctx, target)
	case ActionDelete:
		return c.Delete(ctx, target)
	default:
		return c.Download(ctx, target)
	}
}

func TestInvalidIDsNeverReachDevice(t *testing.T) {
	c := fixture(t, nil, nil)
	for _, id := range []string{"", " ", " org/model", "org/model ", ".", "..", "org/\nmodel", "org/\x00model", string([]byte{0xff}), strings.Repeat("x", 1025), testKey} {
		if _, err := c.Load(context.Background(), id, LoadOptions{}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("got %v", err)
		}
	}
	if _, err := c.Load(nil, target, LoadOptions{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestCatalogShapesAndCapabilityPrecedence(t *testing.T) {
	for _, body := range []string{installed, `[{"id":"org/model","name":"Name","type":"Text Generation","npu_usage":0}]`, `{"data":[{"name":"org/model"}]}`} {
		c := fixture(t, []step{models(body)}, nil)
		rows, err := c.Installed(context.Background())
		if err != nil || len(rows) != 1 || rows[0].ID != target {
			t.Fatalf("%+v %v", rows, err)
		}
	}
	for _, tc := range []struct {
		m    Model
		chat bool
	}{
		{Model{Type: "Text Generation"}, true}, {Model{Type: " Image-Text-to-Text "}, true},
		{Model{Type: "Text Generation", Capabilities: []string{"embedding"}}, false},
		{Model{Type: "ASR", Capabilities: []string{" MAIN "}}, true},
		{Model{Type: "Text Generation", Capabilities: []string{" "}}, true},
		{Model{Type: "Text Embedding"}, false}, {Model{}, false},
	} {
		if tc.m.CanChat() != tc.chat {
			t.Errorf("CanChat(%+v)", tc.m)
		}
	}
}

func TestMalformedCatalogAndRunningFailClosed(t *testing.T) {
	for _, body := range []string{`null`, `{}`, `{"data":null}`, `{"data":[null]}`, `{"data":[{"id":"x"},{"id":"x"}]}`, `{"data":[{"model_id":3}]}`, `{"data":[{"model_id":"x","capabilities":"main"}]}`, `not JSON`, `{"data":[]} garbage`} {
		c := fixture(t, []step{models(body)}, nil)
		if _, err := c.Installed(context.Background()); !errors.Is(err, ErrResponse) {
			t.Errorf("%s: %v", body, err)
		}
	}
	for _, body := range []string{`null`, `{}`, `{"running":[]}`, `{"running":[],"instances":{}}`, `{"running":null,"instances":{"running":[]}}`, `{"running":[],"instances":{"running":[{}]}}`, `{"running":[3],"instances":{"running":[]}}`, `{"running":[],"instances":{"running":[]},"code":"bad"}`} {
		c := fixture(t, []step{running(body)}, nil)
		if _, err := c.Running(context.Background()); !errors.Is(err, ErrResponse) {
			t.Errorf("%s: %v", body, err)
		}
	}
}

func TestErrorEnvelopesAndRedaction(t *testing.T) {
	for _, tc := range []struct {
		body         string
		status, code int
		kind         error
	}{
		{`{"code":150004,"message":"` + testKey + `"}`, 200, 150004, ErrBusy},
		{`{"error":{"code":150004,"message":"` + testKey + `"}}`, 200, 150004, ErrBusy},
		{`{"code":400,"msg":"` + testKey + `"}`, 200, 400, ErrAPI},
		{`{"error":{"code":404,"message":"` + testKey + `"}}`, 200, 404, ErrAPI},
		{`{"error":"password=` + testKey + `"}`, 200, 0, ErrAPI},
		{`<html>Bearer ` + testKey + `</html>`, 401, 0, ErrHTTP},
		{`{"code":150004}`, 503, 150004, ErrBusy},
	} {
		c := fixture(t, []step{{method: "GET", uri: "/api/v1/models/", body: tc.body, status: tc.status}}, nil)
		_, err := c.Installed(context.Background())
		var e *Error
		if !errors.Is(err, tc.kind) || !errors.As(err, &e) || e.Code != tc.code || e.Status != tc.status {
			t.Fatalf("%+v", err)
		}
		if strings.Contains(fmt.Sprintf("%+v %#v %v", err, err, errors.Unwrap(err)), testKey) {
			t.Fatal("secret exposed")
		}
	}
	secret := "extra-secret"
	body := fmt.Sprintf(`{"data":[{"model_id":"org/model","display_name":%q,"type":%q,"capabilities":[%q],"status":%q}]}`, testKey, secret, testKey, secret)
	c := fixture(t, []step{models(body)}, func(c *Config) { c.Secrets = []string{secret} })
	rows, err := c.Installed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	text := fmt.Sprintf("%+v %v %#v", rows, c, c)
	if strings.Contains(text, testKey) || strings.Contains(text, secret) {
		t.Fatal("secret in typed output")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTransportErrorsDoNotExposeUnderlyingSecrets(t *testing.T) {
	c := fixture(t, nil, func(c *Config) {
		c.HTTPClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("Authorization: Bearer " + testKey)
		})}
	})
	_, err := c.Installed(context.Background())
	if !errors.Is(err, ErrTransport) || strings.Contains(fmt.Sprintf("%+v %#v", err, err), testKey) {
		t.Fatal(err)
	}
	var e *Error
	if !errors.As(err, &e) || e.cause != nil {
		t.Fatal("raw cause retained")
	}
}

func TestResponseSizeAndTimeoutBounds(t *testing.T) {
	c := fixture(t, []step{models(strings.Repeat("x", 33))}, func(c *Config) { c.MaxBodyBytes = 32 })
	if _, err := c.Installed(context.Background()); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
	c = fixture(t, nil, func(c *Config) {
		c.RequestTimeout = 10 * time.Millisecond
		c.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}
	})
	if _, err := c.Installed(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Load(ctx, target, LoadOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestExactPerModelEncoding(t *testing.T) {
	const id = "org/a b+c:d@e$&=!?%/模型~.-_"
	const encoded = "org%2Fa%20b%2Bc%3Ad%40e%24%26%3D%21%3F%25%2F%E6%A8%A1%E5%9E%8B~.-_"
	c := fixture(t, []step{get("/api/v1/models/"+encoded+"/get_progress", `{"progress":0}`)}, func(c *Config) { c.Features.Progress = true })
	if _, err := c.DownloadProgress(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"/start", "/stop", "/download", "", "/get_progress"} {
		if modelPath(id, suffix) != "/api/v1/models/"+encoded+suffix {
			t.Error(modelPath(id, suffix))
		}
	}
}

func TestRedirectNeverFollowedOrReplayed(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var mu sync.Mutex
			count := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				count++
				mu.Unlock()
				w.Header().Set("Location", "/stolen")
				w.WriteHeader(status)
			}))
			defer srv.Close()
			hc := srv.Client()
			hc.CheckRedirect = func(*http.Request, []*http.Request) error { t.Error("caller redirect policy used"); return nil }
			c, err := New(Config{BaseURL: srv.URL, Key: testKey, HTTPClient: hc})
			if err != nil {
				t.Fatal(err)
			}
			if err = c.request(context.Background(), "POST", modelPath(target, "/start"), nil); !errors.Is(err, ErrHTTP) {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if count != 1 {
				t.Fatalf("%d requests", count)
			}
		})
	}
}

func TestDirectRoute(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == GatewayVirtualHost {
			t.Error("unexpected vhost on direct transport")
		}
		_, _ = io.WriteString(w, installed)
	}))
	defer srv.Close()
	c, err := New(Config{BaseURL: srv.URL + "/", Key: testKey, Direct: true, HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Installed(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestProgressIsOptionalAndNeverInvented(t *testing.T) {
	for _, tc := range []struct {
		body    string
		valid   bool
		percent bool
	}{
		{`{"status":"downloading"}`, true, false}, {`{"progress":0}`, true, true},
		{`{"status":"downloaded","progress":100}`, true, true}, {`{"progress":101}`, false, false},
		{`{"progress":-1}`, false, false}, {`{"progress":"50"}`, false, false},
		{`{"model_id":"other","progress":50}`, false, false}, {`{}`, false, false}, {`null`, false, false},
	} {
		c := fixture(t, []step{get(modelPath(target, "/get_progress"), tc.body)}, func(c *Config) { c.Features.Progress = true })
		p, err := c.DownloadProgress(context.Background(), target)
		if tc.valid {
			if err != nil || (p.Percent != nil) != tc.percent {
				t.Fatalf("%+v %v", p, err)
			}
		} else if !errors.Is(err, ErrResponse) {
			t.Fatal(err)
		}
	}
}

func TestJSONSuccessEnvelope(t *testing.T) {
	for _, body := range []string{`{"code":0,"msg":"ok","data":[]}`, `[]`, `{"object":"list","data":[]}`} {
		c := fixture(t, []step{models(body)}, nil)
		rows, err := c.Installed(context.Background())
		if err != nil || rows == nil || len(rows) != 0 {
			t.Fatalf("%+v %v", rows, err)
		}
	}
}

type failingBody struct{}

func (failingBody) Read([]byte) (int, error) { return 0, errors.New("body leaked " + testKey) }
func (failingBody) Close() error             { return nil }

func TestInterruptedOrOversizedMutationResponseIsAmbiguous(t *testing.T) {
	for _, body := range []io.ReadCloser{failingBody{}, io.NopCloser(strings.NewReader(strings.Repeat("x", 33)))} {
		c := fixture(t, nil, func(c *Config) {
			c.MaxBodyBytes = 32
			c.HTTPClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: body, Header: make(http.Header)}, nil
			})}
		})
		err := c.request(context.Background(), http.MethodPost, modelPath(target, "/stop"), nil)
		if !errors.Is(err, ErrAmbiguous) || strings.Contains(fmt.Sprintf("%+v %#v", err, err), testKey) {
			t.Fatal(err)
		}
	}
}

func TestExplicitReadCancellationAndInvalidRunningSecrets(t *testing.T) {
	c := fixture(t, nil, nil)
	if _, err := c.Installed(nil); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := c.Reconcile(nil); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := c.DownloadProgress(context.Background(), ""); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"running":["org/model","org/model"],"instances":{"running":[]}}`,
		`{"running":["` + testKey + `"],"instances":{"running":[]}}`,
		`{"running":[],"instances":{"running":[{"model_id":"` + testKey + `"}]}}`,
	} {
		c := fixture(t, []step{running(body)}, nil)
		if _, err := c.Running(context.Background()); !errors.Is(err, ErrResponse) {
			t.Fatal(err)
		}
	}
}

func TestResidencyBudgetUsesConservativePercentUnits(t *testing.T) {
	cost, instance := 30.0, 40.0
	rows := []Model{{ID: "m", NPUUsage: &cost}}
	r := Running{IDs: []string{"m"}}
	r.Instances.Running = []Instance{{ModelID: "m", Status: "loading", NPUUsage: &instance}}
	used, err := ResidencyBudget(rows, r)
	if err != nil || used != 40 {
		t.Fatalf("used %g: %v", used, err)
	}
	r.Instances.Running = append(r.Instances.Running, r.Instances.Running[0])
	if _, err = ResidencyBudget(rows, r); !errors.Is(err, ErrBudgetUnknown) {
		t.Fatal("duplicate instance cost guessed")
	}
	r.Instances.Running = nil
	if _, err = ResidencyBudget(nil, r); !errors.Is(err, ErrBudgetUnknown) {
		t.Fatal("missing resident cost guessed")
	}
}
