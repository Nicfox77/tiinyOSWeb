package pocketops

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type rt func(*http.Request) (*http.Response, error)

func (f rt) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func fixture(t *testing.T, replies ...string) *Client {
	t.Helper()
	return &Client{Apps: true, Key: func() (string, error) { return "fixture", nil }, HTTP: &http.Client{Transport: rt(func(r *http.Request) (*http.Response, error) {
		if len(replies) < 2 {
			t.Fatal("unexpected request")
		}
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		got := fmt.Sprintf("%s %s%s %s", r.Method, r.Host, r.URL.Path, body)
		if strings.TrimSpace(got) != replies[0] || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Fatalf("unexpected request %s", got)
		}
		res := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(replies[1]))}
		replies = replies[2:]
		return res, nil
	})}}
}
func TestPower(t *testing.T) {
	c := fixture(t, "GET api.tiiny/api/v1/sys/ac_power", `{"ac_power":false}`, "POST api.tiiny/api/v1/sys/ac_power "+`{"switch":1}`, `{"status":"ok"}`, "GET api.tiiny/api/v1/sys/ac_power", `{"ac_power":true}`, "POST api.tiiny/api/v1/sys/reboot", `{"status":"ok"}`, "POST api.tiiny/api/v1/sys/shutdown/", `{"status":"error"}`)
	ctx := context.Background()
	if enabled, e := c.Power(ctx); enabled || e != nil {
		t.Fatal("read")
	}
	if c.SetPower(ctx, "ac-on") != nil || c.SetPower(ctx, "restart") != nil || c.SetPower(ctx, "shutdown") == nil || c.SetPower(ctx, "invalid") == nil {
		t.Fatal("power commands")
	}
}
func TestCloud(t *testing.T) {
	c := fixture(t, "GET agent-services.api.tiiny/api/services/apps/metadata", `{"app":[{"app_id":"wa-demo","app_name":"Demo","runtime_platform":"Tiiny Pocket","platforms":[{"app_version":"v1"}]},{"app_id":"wa-local","runtime_platform":"Computer"},{"app_id":"wa-old","runtime_platform":"Tiiny Pocket","platforms":[{"app_version":"1"}]}]}`,
		"GET agent-services.api.tiiny/api/services", `[{"id":"x","cloud_app_id":"old","status":"running"}]`,
		"POST agent-services.api.tiiny/api/services/download/stream "+`{"app_id":"demo"}`, "event: done\ndata: {}\n\n", "POST agent-services.api.tiiny/api/services/x/stop", "")
	ctx := context.Background()
	a, e := c.Catalog(ctx)
	if e != nil || len(a) != 3 || a[0].Actions[0] != "install" || len(a[1].Actions) > 0 || a[2].Actions[0] != "stop" {
		t.Fatalf("catalog: %+v", a)
	}
	if c.Vendor(ctx, "install", a[0]) != nil || c.Vendor(ctx, "stop", a[2]) != nil || c.Vendor(ctx, "install", a[1]) == nil {
		t.Fatal("vendor write")
	}
	for _, s := range []string{"", "event: done\ndata: {\"success\":false}\n\n", "event: done\ndata: {\"app_id\":\"other\"}\n\n", "event: interrupted\n\n"} {
		if terminal(strings.NewReader(s), "demo") == nil {
			t.Fatal("accepted incomplete operation")
		}
	}
}

func TestRunningGroups(t *testing.T) {
	const idle = `{"running":["q"],"pending":[],"instances":{"running":[{"model_id":"q","status":"running","active_request_count":0}],"pending":[]}}`
	for _, reply := range []string{idle, strings.Replace(idle, "count\":0", "count\":1", 1), strings.Replace(idle, "count\":0", "count\":null", 1), strings.Replace(idle, "[\"q\"]", "[\"other\"]", 1), strings.Replace(idle, "\"pending\":[]", "\"pending\":[\"x\"]", 1)} {
		c := fixture(t, "GET p8800.api.tiiny/api/v1/models/running", reply)
		if c.Idle(context.Background()) != (reply == idle) {
			t.Fatalf("wrong idle result %s", reply)
		}
	}
}
