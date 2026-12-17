package webui

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Control boundaries expose display-safe values only, never raw device JSON.
type ModelManager interface {
	Models(context.Context) ModelCatalog
	ModelAction(context.Context, string, string) error
}
type ModelJob struct {
	ID, Action, ModelID, State, Message, Started string
	Progress                                     *float64
}
type TaskInfo struct{ Name, ModelID, Source string }
type ModelCatalog struct {
	Storage, FreeSpace, UnloadAllID, TasksMessage string
	BatchTargets                                  []string
	CanInterruptAll, Watch                        bool
	Jobs, History                                 []ModelJob
	Tasks                                         []TaskInfo
	BudgetUsed                                    *float64
	Installed, Online                             []ControlModel
	Budget, Blocked, OnlineError, Message         string
	Pending                                       bool
}
type ControlModel struct {
	ID, Name, Kind, Capabilities, Cost, Status, Action, Size string
	Resident                                                 bool
	Actions                                                  []string
	Details                                                  []Field
}
type SettingsManager interface {
	Settings(context.Context) DeviceSettings
	CheckUpdates(context.Context) error
}
type DeviceSettings struct {
	Update                  *FirmwareView
	WiFi, Account, Firmware []Field
	Message                 string
}

type confirmation struct {
	Session, ID, Action, Area string
	Expires                   time.Time
}
type confirmations struct {
	mu      sync.Mutex
	entries map[string]confirmation
}

func (c *confirmations) issue(v confirmation) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]confirmation{}
	}
	for k, e := range c.entries {
		if time.Now().After(e.Expires) {
			delete(c.entries, k)
		}
	}
	if len(c.entries) >= 128 {
		return "", errors.New("too many confirmations")
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(b[:])
	v.Expires = time.Now().Add(5 * time.Minute)
	c.entries[token] = v
	return token, nil
}
func (c *confirmations) consume(token string, v confirmation) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[token]
	// A token is spent even if the request mismatches its original subject.
	delete(c.entries, token)
	return ok && time.Now().Before(e.Expires) && e.Session == v.Session && e.ID == v.ID && e.Action == v.Action && e.Area == v.Area
}
func (s *Server) controlCatalog(r *http.Request) *ModelCatalog {
	if s.auth == nil || s.modelManager == nil {
		return nil
	}
	c := s.modelManager.Models(r.Context())
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	filter := func(rows []ControlModel) []ControlModel {
		out := []ControlModel{}
		for _, m := range rows {
			if strings.Contains(strings.ToLower(m.ID+" "+m.Name+" "+m.Kind+" "+m.Capabilities), q) && (r.URL.Query().Get("state") != "loaded" || m.Resident) {
				out = append(out, m)
			}
		}
		return out
	}
	c.Installed, c.Online = filter(c.Installed), filter(c.Online)
	return &c
}
func (s *Server) handleControlConfirm(w http.ResponseWriter, r *http.Request) {
	area, id, action := r.URL.Query().Get("area"), r.URL.Query().Get("id"), r.URL.Query().Get("action")
	if s.auth == nil {
		http.Error(w, "controls require authenticated live mode", 403)
		return
	}
	allowed := false
	if area == "models" && s.modelManager != nil {
		c := s.modelManager.Models(r.Context())
		if c.Blocked == "" {
			for _, rows := range [][]ControlModel{c.Installed, c.Online} {
				for _, m := range rows {
					if m.ID == id {
						if m.Action == action && !c.Pending && (action == "load" || action == "unload") {
							allowed = true
						}
						for _, a := range m.Actions {
							if a == action {
								allowed = true
							}
						}
					}
				}
			}
			if action == "cancel-download" {
				for _, job := range c.Jobs {
					if job.ModelID == id && job.Action == "download" {
						allowed = true
					}
				}
			}
			if action == "unload-all" && id == c.UnloadAllID && id != "" {
				allowed = true
			}
			if action == "interrupt-all" && id == "all" && c.CanInterruptAll {
				allowed = true
			}
		}
	}
	if area == "settings" && s.settingsManager != nil && id == "firmware" && action == "check" {
		allowed = true
	}
	if area == "settings" && (action == "prepare" || action == "install") && s.firmwareManager() != nil {
		fw := s.firmwareManager().Firmware(r.Context())
		allowed = fw.Allows(action, id)
	}
	if !allowed {
		http.Error(w, "operation unavailable; coordination or owner interaction required", 403)
		return
	}
	token, err := s.confirmations.issue(confirmation{Session: s.auth.CSRF(r), ID: id, Action: action, Area: area})
	if err != nil {
		http.Error(w, "confirmation unavailable", 503)
		return
	}
	// A button click is sufficient consent for routine operations. The browser
	// still obtains a fresh, session/target/action-bound single-use ticket; this
	// read never dispatches an operation or bypasses manager admission checks.
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]string{"csrf": s.auth.CSRF(r), "ticket": token, "area": area, "id": id, "action": action})
		return
	}
	data, err := s.baseView(r, "Review operation", area)
	if err != nil {
		s.handleDataError(w, r, err)
		return
	}
	data.ControlID, data.Action, data.ControlArea, data.Confirmation = id, action, area, token
	if area == "models" && action == "unload-all" {
		c := s.modelManager.Models(r.Context())
		if c.UnloadAllID != id {
			http.Error(w, "Loaded models changed; review again", 409)
			return
		}
		data.ModelTargets = c.BatchTargets
	}
	s.render(w, r, 200, "control_confirm", data)
}
func (s *Server) handleControlAction(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		http.Error(w, "controls require authenticated live mode", 403)
		return
	}
	v := confirmation{Session: s.auth.CSRF(r), ID: r.PostForm.Get("id"), Action: r.PostForm.Get("action"), Area: r.PostForm.Get("area")}
	if !s.confirmations.consume(r.PostForm.Get("ticket"), v) {
		http.Error(w, "fresh operation ticket required", 400)
		return
	}
	// Continue the single authorized request if the browser disconnects; the
	// bounded manager persists intent before the sole device write.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	var err error
	switch {
	case v.Area == "settings" && (v.Action == "prepare" || v.Action == "install") && s.firmwareManager() != nil:
		err = s.firmwareManager().FirmwareAction(ctx, v.ID, v.Action)
	case v.Area == "models" && s.modelManager != nil && (v.Action == "load" || v.Action == "unload" || v.Action == "delete" || v.Action == "download" || v.Action == "cancel-download" || v.Action == "unload-all" || v.Action == "interrupt" || v.Action == "interrupt-all"):
		err = s.modelManager.ModelAction(ctx, v.ID, v.Action)
	case v.Area == "settings" && s.settingsManager != nil && v.ID == "firmware" && v.Action == "check":
		err = s.settingsManager.CheckUpdates(ctx)
	default:
		http.Error(w, "operation disabled", 403)
		return
	}
	if s.modelStoreDir != "" && v.Area == "models" && (v.Action == "load" || v.Action == "unload") && r.Header.Get("Accept") == "application/json" {
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusConflict)
		} else {
			w.WriteHeader(http.StatusAccepted)
		}
		_ = json.NewEncoder(w).Encode(map[string]bool{"accepted": err == nil})
		return
	}
	// PRG prevents reload from resubmitting; the ticket also blocks back/replay.
	dest := "/" + v.Area
	if err != nil {
		dest += "?operation=unverified"
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}
func (s *Server) handleModelControls(w http.ResponseWriter, r *http.Request) {
	c := s.controlCatalog(r)
	if c == nil {
		http.Error(w, "model controls unavailable", 403)
		return
	}
	s.renderFragment(w, r, 200, "model-controls", view{ModelCatalog: c, Query: r.URL.Query().Get("q"), ModelState: r.URL.Query().Get("state")})
}

func (c *confirmations) forget(session, area, id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, value := range c.entries {
		if value.Session == session && value.Area == area && value.ID == id {
			delete(c.entries, key)
		}
	}
}
