package webui

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
)

type ImportService interface {
	Snapshot(context.Context) (json.RawMessage, error)
	Call(context.Context, string, map[string]any) (json.RawMessage, error)
}

var importID = regexp.MustCompile(`^[a-f0-9]{32}$`)
var confirmedImports = map[string]bool{"convert": true, "register": true, "unregister": true, "delete": true, "native-import": true}
var importActions = map[string]bool{"create": true, "session": true, "chunk": true, "verify": true, "inspect": true, "inspect-url": true, "observe": true, "convert": true, "register": true, "unregister": true, "delete": true, "native-import": true}

func (s *Server) handleImports(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		http.Error(w, "Imports require sign-in", 403)
		return
	}
	data, e := s.baseView(r, "Model imports", "models")
	if e != nil {
		http.Error(w, "Device status unavailable", 503)
		return
	}
	data.ImportEnabled = s.imports != nil
	s.render(w, r, 200, "imports", data)
}
func (s *Server) importReply(w http.ResponseWriter, data json.RawMessage, e error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if e != nil {
		w.WriteHeader(400)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": e.Error()})
		return
	}
	_, _ = w.Write(data)
}
func (s *Server) handleImportState(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil || s.imports == nil {
		http.Error(w, "Import integration unavailable", 503)
		return
	}
	data, e := s.imports.Snapshot(r.Context())
	s.importReply(w, data, e)
}
func (s *Server) handleImportTicket(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil || s.imports == nil {
		http.Error(w, "Imports unavailable", 503)
		return
	}
	action, target := r.PostForm.Get("action"), r.PostForm.Get("target")
	if !confirmedImports[action] || (action != "native-import" && !importID.MatchString(target)) || len(target) > 500 {
		http.Error(w, "Invalid import target", 400)
		return
	}
	token, e := s.confirmations.issue(confirmation{Session: s.auth.CSRF(r), Area: "imports", ID: target, Action: action})
	if e != nil {
		http.Error(w, "Refresh for a new confirmation", 503)
		return
	}
	message := map[string]string{"convert": "Convert this verified upload? Models must be unloaded. Conversion reserves the device until it finishes.", "register": "Add this conversion to the model library? Models must be unloaded. Registration backs up the registry and restarts the model application.", "unregister": "Remove this imported model from the library? Uploaded source and converted output will be kept. Models must be unloaded.", "delete": "Permanently remove this upload's source files? Converted output and library models will be kept.", "native-import": "Download, convert and register this supported Hugging Face repository? Models must be unloaded. This can take a long time and reserves the device."}[action]
	raw, _ := json.Marshal(map[string]string{"ticket": token, "message": message, "target": target})
	s.importReply(w, raw, nil)
}
func (s *Server) handleImportAction(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil || s.imports == nil {
		http.Error(w, "Imports unavailable", 503)
		return
	}
	action := r.PostForm.Get("action")
	if !importActions[action] {
		http.Error(w, "Unsupported import action", 400)
		return
	}
	var payload map[string]any
	if json.Unmarshal([]byte(r.PostForm.Get("payload")), &payload) != nil || payload == nil {
		http.Error(w, "Invalid import request", 400)
		return
	}
	if confirmedImports[action] {
		target, _ := payload["id"].(string)
		if action == "native-import" {
			target, _ = payload["url"].(string)
		}
		ticket := r.PostForm.Get("ticket")
		if r.PostForm.Get("confirmed") != "yes" || !s.confirmations.consume(ticket, confirmation{Session: s.auth.CSRF(r), Area: "imports", ID: target, Action: action}) {
			http.Error(w, "Fresh explicit confirmation required", 400)
			return
		}
		digest := sha256.Sum256([]byte(ticket))
		payload["request_id"] = hex.EncodeToString(digest[:16])
	}
	if action == "chunk" {
		f, h, e := r.FormFile("chunk")
		if e != nil || h.Size > 4<<20 {
			http.Error(w, "Chunk must be at most 4 MiB", 400)
			return
		}
		defer f.Close()
		chunk, e := io.ReadAll(io.LimitReader(f, 4<<20+1))
		if e != nil || len(chunk) > 4<<20 {
			http.Error(w, "Incomplete upload chunk", 400)
			return
		}
		payload["data"] = base64.StdEncoding.EncodeToString(chunk)
	}
	data, e := s.imports.Call(r.Context(), action, payload)
	s.importReply(w, data, e)
}
