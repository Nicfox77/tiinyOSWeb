package benchmark

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDesktopStream(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing gateway auth")
		}
		if r.RequestURI == "/models?loaded=1" {
			io.WriteString(w, `{"data":[{"id":"ready","ainode_pocket":{"chat":true,"ready":true}}]}`)
			return
		}
		calls++
		var req Request
		if r.URL.Path != "/chat/completions" || json.NewDecoder(r.Body).Decode(&req) != nil || !req.Stream || req.MaxTokens != 1024 || len(req.Messages) != 1 || req.Messages[0].Role != "user" {
			t.Error("unexpected stream request")
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	client, err := NewClient(srv.URL, func() (string, error) { return "fixture", nil })
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	messages := []Message{{"system", ""}, {"user", "test"}}
	ctx := context.Background()
	if err := client.StreamChat(ctx, "ready", messages, &out); err != nil || out.String() != "data: [DONE]\n\n" {
		t.Fatal("stream failed", err)
	}
	if client.StreamChat(ctx, "other", messages, &out) == nil {
		t.Fatal("accepted unavailable model")
	}
	messages[0].Content = "custom"
	if client.StreamChat(ctx, "ready", messages, &out) == nil || calls != 1 {
		t.Fatal("forwarded invalid messages or replayed inference")
	}
}
