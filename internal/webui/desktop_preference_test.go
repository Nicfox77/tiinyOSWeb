package webui

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"pocket-console/internal/benchmark"
)

func TestDesktopPreferredModel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.RequestURI != "/models?loaded=1" {
			t.Error("unexpected model request")
		}
		io.WriteString(w, `{"data":[{"id":"a","ainode_pocket":{"ready":true,"chat":true}},{"id":"b","ainode_pocket":{"ready":true,"chat":true}},{"id":"c","ainode_pocket":{"ready":true,"chat":true}}]}`)
	}))
	defer server.Close()
	client, err := benchmark.NewClient(server.URL, func() (string, error) { return "test", nil })
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{modelStoreDir: filepath.Join(t.TempDir(), "renderer")}
	for i, tc := range []struct{ pref, order string }{{"", "abc"}, {"c", "cab"}, {"missing", "abc"}, {"", "abc"}} {
		if i != 0 {
			if err := s.saveChatModel(tc.pref); err != nil {
				t.Fatal(err)
			}
		}
		fresh := &Server{modelStoreDir: s.modelStoreDir}
		m, p, err := fresh.desktopModels(context.Background(), client)
		if err != nil || p != tc.pref || len(m) != 3 || m[0].ID+m[1].ID+m[2].ID != tc.order {
			t.Fatalf("bad preference %s %v %v", p, m, err)
		}
	}
	info, err := os.Stat(s.preferredPath())
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("preference should be private")
	}
}
