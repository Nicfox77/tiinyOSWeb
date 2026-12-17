package webui

import (
	"context"
	"net/http"
	"time"
)

// AppManager is the narrow administrative boundary. The device app adapter is
// wired only by live mode after authentication and provisioning have succeeded.
const appActionTimeout = 35 * time.Second

type AppManager interface {
	Catalog() []GalleryApp
	Action(context.Context, string, string) (AppResult, error)
}
type GalleryApp struct {
	ID, ServiceID, Name, Summary string
	ManagementURL                string
	InstallReady, Installed      bool
	Status                       string
}
type AppResult struct {
	Message string
	Unknown bool
}

func (s *Server) handleAppConfirm(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil || s.appManager == nil {
		http.Error(w, "app administration unavailable", http.StatusForbidden)
		return
	}
	id, action := r.URL.Query().Get("id"), r.URL.Query().Get("action")
	if !s.allowedApp(id, action) {
		http.Error(w, "app or operation is protected", http.StatusForbidden)
		return
	}
	data, err := s.baseView(r, "Confirm app operation", "apps")
	if err != nil {
		s.handleDataError(w, r, err)
		return
	}
	data.AppID = id
	data.AppTarget = s.appTarget(id)
	data.Action = action
	s.render(w, r, http.StatusOK, "app_confirm", data)
}
func (s *Server) allowedApp(id, action string) bool {
	if s.administration != nil {
		return false
	} // All live app writes use the shared administration journal.
	if s.appManager == nil {
		return false
	}
	switch action {
	case "install", "start", "stop", "remove":
	default:
		return false
	}
	for _, app := range s.appManager.Catalog() {
		if app.ID == id {
			return true
		}
	}
	return false
}
func (s *Server) handleAppAction(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil || s.appManager == nil {
		http.Error(w, "app administration unavailable", http.StatusForbidden)
		return
	}
	id, action := r.PostForm.Get("id"), r.PostForm.Get("action")
	if !s.allowedApp(id, action) || r.PostForm.Get("confirm") != action+":"+id {
		http.Error(w, "explicit confirmation required", http.StatusBadRequest)
		return
	}
	// The manager serializes mutations and retains uncertain outcomes. Requests
	// are never retried here, including when the browser disconnects.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), appActionTimeout)
	defer cancel()
	result, err := s.appManager.Action(ctx, id, action)
	data, readErr := s.baseView(r, "App operation result", "apps")
	if readErr != nil {
		data = view{Title: "App operation result", Build: Build{Version: s.version, Mode: "live"}, SourceLabel: s.provider.Describe(), CSRF: s.auth.CSRF(r), Authenticated: true}
	}
	data.AppID = id
	data.AppTarget = s.appTarget(id)
	data.Action = action
	data.AppResult = &result
	status := http.StatusOK
	if err != nil {
		data.ErrorMessage = "The app manager could not verify this operation. Check its current status before trying again."
		status = http.StatusBadGateway
	}
	s.render(w, r, status, "app_confirm", data)
}

func (s *Server) appTarget(id string) string {
	if s.appManager != nil {
		for _, app := range s.appManager.Catalog() {
			if app.ID == id && app.ServiceID != "" {
				return app.ServiceID
			}
		}
	}
	return id
}
