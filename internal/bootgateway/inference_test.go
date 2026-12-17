package bootgateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInferenceBearerSurfaceNeverUsesConsoleCookies(t *testing.T) {
	writes := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			t.Error("console cookie reached inference gateway")
		}
		if r.Header.Get("Authorization") != "Bearer fixture-api" {
			w.WriteHeader(401)
			return
		}
		writes++
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: fixture\n\ndata: [DONE]\n\n"))
	}))
	defer upstream.Close()
	g, e := New(Config{Device: &fakeDevice{state: "unlocked"}, Backend: "http://127.0.0.1:1", InferenceBackend: upstream.URL, AllowedHost: func(string) bool { return true }})
	if e != nil {
		t.Fatal(e)
	}
	for _, key := range []string{"", "wrong", "fixture-api"} {
		r := httptest.NewRequest("POST", "https://pocket.test/v1/chat/completions", strings.NewReader(`{"model":"fixture"}`))
		r.Header.Set("Cookie", "pc-session=console-cookie")
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if key != "fixture-api" && w.Code != 401 {
			t.Fatal("API accepted console session")
		}
		if key == "fixture-api" {
			body, _ := io.ReadAll(w.Result().Body)
			if w.Code != 200 || !strings.Contains(string(body), "[DONE]") {
				t.Fatal("SSE proxy failed")
			}
		}
	}
	if writes != 1 {
		t.Fatal("API request was repeated")
	}
	r := httptest.NewRequest("POST", "https://pocket.test/controls/action", strings.NewReader(""))
	r.Header.Set("Authorization", "Bearer fixture-api")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("API bearer bypassed console same-origin checks")
	}
}
