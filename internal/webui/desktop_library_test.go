package webui

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopLibrary(t *testing.T) {
	dir := t.TempDir()
	s := &Server{modelStoreDir: filepath.Join(dir, "renderer")}
	call := func(op string, item libraryItem, confirmation string, status int) string {
		raw, _ := json.Marshal(item)
		req := httptest.NewRequest("POST", "/desktop/library", nil)
		req.PostForm = url.Values{"op": {op}, "item": {string(raw)}, "confirmed": {confirmation}}
		w := httptest.NewRecorder()
		s.desktopLibrary(w, req)
		if w.Code != status {
			t.Fatalf("%s got %d", op, w.Code)
		}
		return w.Body.String()
	}
	var item libraryItem
	if json.Unmarshal([]byte(call("save", libraryItem{Kind: "note", Title: "Title", Body: "private"}, "", 200)), &item) != nil || item.ID == "" {
		t.Fatal("missing receipt")
	}
	file := filepath.Join(dir, "desktop-library.json")
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("library permissions")
	}
	if strings.Contains(call("list", item, "", 200), "private") || !strings.Contains(call("get", item, "", 200), "private") {
		t.Fatal("unexpected response")
	}
	call("save", item, "", 200)
	call("save", item, "", 409)
	call("delete", item, item.ID, 409)
	item.Revision++
	call("delete", item, "", 400)
	call("delete", item, item.ID, 200)
	call("get", item, "", 404)
	os.WriteFile(file, []byte("broken"), 0600)
	call("save", libraryItem{Kind: "note", Title: "Title", Body: "text"}, "", 503)
}
