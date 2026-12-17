package webui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"pocket-console/internal/adminauth"
	"strings"
	"sync"
	"testing"
	"time"
)

type importFixture struct {
	mu       sync.Mutex
	sessions map[string]map[string]any
	content  map[string][]byte
	calls    []string
	requests []map[string]any
}

func newImportFixture() *importFixture {
	return &importFixture{sessions: map[string]map[string]any{}, content: map[string][]byte{}}
}
func rawImport(v any) json.RawMessage { raw, _ := json.Marshal(v); return raw }
func (f *importFixture) Snapshot(context.Context) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sessions := []map[string]any{}
	for _, s := range f.sessions {
		sessions = append(sessions, s)
	}
	return rawImport(map[string]any{"available": true, "sessions": sessions, "jobs": []any{}, "requests": f.requests}), nil
}
func (f *importFixture) Call(_ context.Context, action string, p map[string]any) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, action)
	id, _ := p["id"].(string)
	switch action {
	case "create":
		id = p["request_id"].(string)
		files := p["files"].([]any)
		total := float64(0)
		for _, file := range files {
			v := file.(map[string]any)
			v["uploaded"] = float64(0)
			total += v["size"].(float64)
		}
		f.sessions[id] = map[string]any{"id": id, "name": p["name"], "state": "uploading", "files": files, "total_bytes": total, "uploaded_bytes": float64(0), "created_at": 1}
	case "session":
	case "chunk":
		data, e := base64.StdEncoding.DecodeString(p["data"].(string))
		if e != nil {
			return nil, e
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != p["sha256"] {
			return nil, errors.New("bad chunk hash")
		}
		key := id + "/" + p["path"].(string)
		if len(f.content[key]) != int(p["offset"].(float64)) {
			return nil, errors.New("wrong offset")
		}
		f.content[key] = append(f.content[key], data...)
		for _, file := range f.sessions[id]["files"].([]any) {
			v := file.(map[string]any)
			if v["path"] == p["path"] {
				v["uploaded"] = float64(len(f.content[key]))
			}
		}
		f.sessions[id]["uploaded_bytes"] = f.sessions[id]["uploaded_bytes"].(float64) + float64(len(data))
		return rawImport(map[string]any{"uploaded": len(f.content[key])}), nil
	case "verify":
		for _, file := range f.sessions[id]["files"].([]any) {
			v := file.(map[string]any)
			sum := sha256.Sum256(f.content[id+"/"+v["path"].(string)])
			if hex.EncodeToString(sum[:]) != v["sha256"] || v["size"] != v["uploaded"] {
				return nil, errors.New("full hash failed")
			}
		}
		f.sessions[id]["state"] = "verified"
		f.requests = append(f.requests, map[string]any{"id": p["request_id"], "action": "verify", "args": map[string]any{"id": id}, "state": "succeeded", "message": "Upload verified"})
		return rawImport(map[string]bool{"accepted": true}), nil
	case "inspect":
		return rawImport(map[string]any{"supported": false, "message": "Fixture is not a supported model"}), nil
	case "inspect-url":
		return rawImport(map[string]any{"status": "unsupported"}), nil
	case "delete":
		delete(f.sessions, id)
		return rawImport(map[string]bool{"removed": true}), nil
	case "register", "convert", "unregister", "native-import", "observe":
		return rawImport(map[string]bool{"accepted": true}), nil
	default:
		return nil, errors.New("unsupported action")
	}
	return rawImport(f.sessions[id]), nil
}
func importUI(t *testing.T, origin string) (*Server, *importFixture) {
	t.Helper()
	dir := t.TempDir()
	_ = os.Chmod(dir, 0700)
	path := filepath.Join(dir, "admin.json")
	if e := adminauth.Provision(path, "imports-fixture-password"); e != nil {
		t.Fatal(e)
	}
	auth, e := adminauth.New(path, []string{origin})
	if e != nil {
		t.Fatal(e)
	}
	f := newImportFixture()
	ui, e := New(Options{Auth: auth, Imports: f, Version: "imports-fixture"})
	if e != nil {
		t.Fatal(e)
	}
	return ui, f
}
func TestImportSessionCSRFConfirmationAndChunk(t *testing.T) {
	ui, f := importUI(t, "http://console.test")
	handler := ui.Handler()
	for _, asset := range []string{"_md.js", "_u64.js"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "http://console.test/static/js/noble-hashes/"+asset, nil))
		if w.Code != 200 {
			t.Fatal("Missing checksum module", asset, w.Code)
		}
	}
	call := func(method, path string, form url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://console.test"+path, strings.NewReader(form.Encode()))
		r.Header.Set("Origin", "http://console.test")
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := call("GET", "/imports/state", nil, nil); w.Code != 303 {
		t.Fatal("public state", w.Code)
	}
	w := call("GET", "/login", nil, nil)
	csrf := csrfPattern.FindStringSubmatch(w.Body.String())[1]
	w = call("POST", "/login", url.Values{"csrf": {csrf}, "password": {"imports-fixture-password"}}, w.Result().Cookies()[0])
	var cookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "pc-session" {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("login")
	}
	w = call("GET", "/models/imports", nil, cookie)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	csrf = regexpCSRF(w.Body.String())
	id := strings.Repeat("a", 32)
	payload := `{"id":"` + id + `"}`
	if w = call("POST", "/imports/action", url.Values{"action": {"register"}, "payload": {payload}}, cookie); w.Code != 403 {
		t.Fatal("CSRF", w.Code)
	}
	w = call("POST", "/imports/confirm", url.Values{"csrf": {csrf}, "action": {"register"}, "target": {id}}, cookie)
	var ticket map[string]string
	json.Unmarshal(w.Body.Bytes(), &ticket)
	form := url.Values{"csrf": {csrf}, "action": {"register"}, "payload": {payload}, "ticket": {ticket["ticket"]}, "confirmed": {"yes"}}
	w = call("POST", "/imports/action", form, cookie)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("POST", "/imports/action", form, cookie)
	if w.Code != 400 || len(f.calls) != 1 {
		t.Fatal("replay", w.Code)
	}
	// Authenticated multipart can carry a chunk larger than the default admin form limit.
	f.sessions[id] = map[string]any{"files": []any{map[string]any{"path": "weights", "uploaded": float64(0)}}, "uploaded_bytes": float64(0)}
	data := bytes.Repeat([]byte("x"), 50000)
	digest := sha256.Sum256(data)
	raw, _ := json.Marshal(map[string]any{"id": id, "path": "weights", "offset": 0, "sha256": hex.EncodeToString(digest[:])})
	var body bytes.Buffer
	mp := multipart.NewWriter(&body)
	mp.WriteField("csrf", csrf)
	mp.WriteField("action", "chunk")
	mp.WriteField("payload", string(raw))
	part, _ := mp.CreateFormFile("chunk", "chunk.bin")
	part.Write(data)
	mp.Close()
	r := httptest.NewRequest("POST", "http://console.test/imports/action", &body)
	r.Header.Set("Origin", "http://console.test")
	r.Header.Set("Content-Type", mp.FormDataContentType())
	r.AddCookie(cookie)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 200 || len(f.content[id+"/weights"]) != 50000 {
		t.Fatal("chunk", w.Code, w.Body.String())
	}
}
func regexpCSRF(s string) string {
	m := csrfPattern.FindStringSubmatch(s)
	if len(m) > 1 {
		return m[1]
	} // imports uses id rather than a submitted hidden form field.
	marker := `id="imports-csrf" value="`
	if i := strings.Index(s, marker); i >= 0 {
		return strings.Split(s[i+len(marker):], `"`)[0]
	}
	return ""
}
func TestImportsBrowserFixture(t *testing.T) {
	if os.Getenv("PC_IMPORTS_BROWSER") != "1" {
		t.Skip("opt-in browser fixture")
	}
	ui, _ := importUI(t, "http://127.0.0.1:18790")
	listener, e := net.Listen("tcp", "127.0.0.1:18790")
	if e != nil {
		t.Fatal(e)
	}
	server := &http.Server{Handler: ui.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go server.Serve(listener)
	defer server.Close()
	t.Log("Imports browser fixture ready")
	time.Sleep(10 * time.Minute)
}
