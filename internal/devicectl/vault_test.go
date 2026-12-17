package devicectl

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestVaultReceipt(t *testing.T) {
	calls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Host != "api.tiiny" || r.Method != "POST" || r.URL.Path != "/kb/upload/stream" || r.Header.Get("X-Device-Id") != "fixture" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("wrong destination")
		}
		if r.ParseMultipartForm(1<<20) != nil || r.FormValue("finalize_now") != "false" || len(r.MultipartForm.File["files"]) != 1 {
			t.Error("incomplete form")
		}
		source := r.FormValue("source_id")
		if calls == 2 {
			source = "another"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "event: done\ndata: {\"source_id\":%q,\"success\":true,\"filename\":\"test.txt\"}\n\n", source)
	}))
	defer ts.Close()
	c, err := New(Config{BaseURL: ts.URL, Key: "test"})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"test.txt", "test.txt", "../test.txt", "file.exe"} {
		id, err := c.VaultUpload(context.Background(), "fixture", name, []byte("test"))
		if (calls == 1) != (err == nil && id != "") {
			t.Fatalf("unexpected result %q %v", id, err)
		}
	}
	if calls != 2 {
		t.Fatal("invalid or duplicate request")
	}
}
