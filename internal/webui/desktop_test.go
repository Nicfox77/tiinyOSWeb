package webui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pocket-console/internal/adminauth"
)

func TestDesktopProtectedAndOptional(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "admin.json")
	if err := adminauth.Provision(config, "test-only-desktop-password"); err != nil {
		t.Fatal(err)
	}
	auth, err := adminauth.New(config, []string{"http://127.0.0.1:18787"})
	if err != nil {
		t.Fatal(err)
	}
	for _, ready := range []bool{false, true} {
		if ready {
			if err := os.WriteFile(filepath.Join(dir, "desktop.js"), []byte("private preload"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		s, err := New(Options{Auth: auth, ModelStoreDir: dir, ModelManager: &browserModels{}})
		if err != nil {
			t.Fatal(err)
		}
		handler := s.Handler()
		for _, path := range []string{"/desktop/memory", "/desktop/guest", "/desktop/manage/review", "/desktop/manage/apply", "/desktop/main", "/desktop/vault", "/desktop/library", "/desktop/preference"} {
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18787"+path, nil)
			req.Header.Set("Origin", "http://127.0.0.1:18787")
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, req)
			if response.Code != http.StatusUnauthorized {
				t.Fatalf("anonymous desktop RPC %s returned %d", path, response.Code)
			}
		}
		if s.desktopEnabled != ready {
			t.Fatal("unexpected desktop availability")
		}
		for _, path := range []string{"/desktop/memory/session", "/desktop/memory", "/desktop/terminal", "/desktop/models", "/desktop/manage/files", "/desktop/manage/power", "/desktop/manage/host", "/desktop/manage/apps", "/desktop/", "/desktop/desktop.js", "/desktop/assets/index.js", "/desktop/artwork", "/desktop/details", "/desktop/chat", "/desktop/usage", "/desktop/resources", "/desktop/report/wifi"} {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18787"+path, nil))
			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
				t.Fatalf("unprotected path %s: %d", path, w.Code)
			}
		}
	}
}

func TestUnconfiguredMemory(t *testing.T) {
	s := Server{modelStoreDir: filepath.Join(t.TempDir(), "renderer")}
	for _, op := range []string{"issue", "search", "configure"} {
		r := httptest.NewRequest("POST", "/desktop/memory", nil)
		r.PostForm = map[string][]string{"op": {op}, "provider": {"hindsight"}, "name": {"agent"}}
		w := httptest.NewRecorder()
		s.desktopMemory(w, r)
		if w.Code != 503 {
			t.Fatalf("%s returned %d", op, w.Code)
		}
	}
	w := httptest.NewRecorder()
	s.desktopMemory(w, httptest.NewRequest("GET", "/desktop/memory", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"configured":false`) {
		t.Fatal(w.Body.String())
	}
}
