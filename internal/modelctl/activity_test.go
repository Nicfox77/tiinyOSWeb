package modelctl

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestInterruptRequiresSemanticAcknowledgement(t *testing.T) {
	for _, test := range []struct {
		reply string
		want  error
	}{
		{`{"success":true,"interrupted":1}`, nil},
		{`{"success":false,"interrupted":0,"error_reason":"No in-flight chat completion"}`, ErrNoActive},
		{`{}`, ErrAmbiguous},
	} {
		t.Run(test.reply, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(test.reply))
			}))
			defer server.Close()
			client, e := New(Config{BaseURL: server.URL, Direct: true, Key: "fixture", Authorize: func(context.Context, Action, string) error { return nil }})
			if e != nil {
				t.Fatal(e)
			}
			e = client.Interrupt(context.Background(), "Org/Chat")
			if !errors.Is(e, test.want) || calls != 1 {
				t.Fatalf("error=%v calls=%d", e, calls)
			}
		})
	}
}
