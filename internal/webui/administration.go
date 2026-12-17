package webui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

type AdminRequest struct {
	Action, Target, Value, Current, Password, Email, Code string
	Image, ContainerPort, HostPort, DataPath, Environment string
	OwnerUID, OwnerGID                                    string
}
type AdminNetwork struct {
	SSID      string
	Signal    int
	Connected bool
}
type AdminJob struct{ Action, Target, State, Message, Started string }
type ManagedApp struct {
	ID, Name, Image, Status, Port, DataPath string
	OpenURL                                 string
	OwnerUID, OwnerGID                      int
	Backups                                 []string
}
type Administration struct {
	Section, Name, Email, SSID, Address, Message string
	Ready, Enabled, Connected                    bool
	PasswordReady                                bool
	CredentialReady                              bool
	AppDataReady                                 bool
	Networks                                     []AdminNetwork
	Jobs                                         []AdminJob
	Current                                      *AdminJob
	Apps                                         []ManagedApp
}
type AdministrationManager interface {
	Administration(context.Context, string, bool) Administration
	AdminAction(context.Context, AdminRequest) (string, error)
	GatewayKey() (string, error)
}

var adminActions = map[string][]string{
	"access":  {"console-password", "revoke-others", "revoke-session", "reveal-key"},
	"account": {"display-name", "device-password", "email-send", "email-bind", "email-update-send", "email-update", "device-password-verify", "device-repair"},
	"wifi":    {"wifi-connect", "wifi-disconnect", "wifi-on", "wifi-off", "wifi-test"},
	"apps":    {"app-setup", "app-install", "app-repair", "app-create", "app-update", "app-rollback", "app-health", "app-start", "app-stop", "app-remove", "app-forget", "app-data-owner"},
}

func adminSection(path string) string {
	switch path {
	case "/settings/access":
		return "access"
	case "/settings/account":
		return "account"
	case "/network/wifi":
		return "wifi"
	case "/apps/manage":
		return "apps"
	}
	return ""
}
func (s *Server) administrationView(w http.ResponseWriter, r *http.Request, section, message, key string, status int) {
	nav := "settings"
	if section == "wifi" {
		nav = "network"
	}
	if section == "apps" {
		nav = "apps"
	}
	title := map[string]string{"access": "Console access and API", "account": "Device account", "wifi": "Wi-Fi setup", "apps": "App maintenance"}[section]
	data, e := s.baseView(r, title, nav)
	if e != nil {
		pref, attr := themePreference(r)
		data = view{Title: title, ActiveNav: nav, Build: Build{Version: s.version, Mode: "live"}, Authenticated: true, CSRF: s.auth.CSRF(r), ThemePref: pref, ThemeAttr: attr, Path: r.URL.Path, SourceLabel: "Device status unavailable", ErrorMessage: "Device status is unavailable. You can still repair device access here."}
	}
	data.Administration = &Administration{Section: section}
	if s.administration != nil && section != "access" {
		v := s.administration.Administration(r.Context(), section, r.URL.Query().Get("scan") == "1")
		data.Administration = &v
	}
	data.Administration.Section = section
	if message != "" {
		data.ErrorMessage = message
	}
	data.APIKey = key
	data.APIBase = "/v1"
	data.Sessions = s.auth.Sessions(r)
	s.confirmations.forget(s.auth.CSRF(r), "administration", section)
	data.AdminTickets = map[string]string{}
	for _, action := range adminActions[section] {
		token, e := s.confirmations.issue(confirmation{Session: s.auth.CSRF(r), Area: "administration", ID: section, Action: action})
		if e == nil {
			data.AdminTickets[action] = token
		}
	}
	s.render(w, r, status, "administration", data)
}
func (s *Server) handleAdministration(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		http.Error(w, "Administration requires sign-in", 403)
		return
	}
	section := adminSection(r.URL.Path)
	if section == "" {
		http.NotFound(w, r)
		return
	}
	s.administrationView(w, r, section, "", "", 200)
}
func (s *Server) handleAdministrationAction(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		http.Error(w, "Administration requires sign-in", 403)
		return
	}
	section, action := r.PostForm.Get("section"), r.PostForm.Get("action")
	valid := false
	for _, a := range adminActions[section] {
		if a == action {
			valid = true
		}
	}
	if !valid || !s.confirmations.consume(r.PostForm.Get("ticket"), confirmation{Session: s.auth.CSRF(r), Area: "administration", ID: section, Action: action}) {
		http.Error(w, "Fresh operation ticket required", 400)
		return
	}
	req := AdminRequest{Action: action, Target: r.PostForm.Get("target"), Value: r.PostForm.Get("value"), Current: r.PostForm.Get("current"), Password: r.PostForm.Get("password"), Email: r.PostForm.Get("email"), Code: r.PostForm.Get("code"), Image: r.PostForm.Get("image"), ContainerPort: r.PostForm.Get("container_port"), HostPort: r.PostForm.Get("host_port"), DataPath: r.PostForm.Get("data_path"), Environment: r.PostForm.Get("environment"), OwnerUID: r.PostForm.Get("owner_uid"), OwnerGID: r.PostForm.Get("owner_gid")}
	// Remove submitted secrets from the request before any subsequent rendering.
	r.PostForm.Del("current")
	r.PostForm.Del("password")
	r.PostForm.Del("code")
	r.Form.Del("current")
	r.Form.Del("password")
	r.Form.Del("code")
	fail := func(message string) { s.administrationView(w, r, section, message, "", 400) }
	if section == "access" {
		if action == "console-password" {
			if req.Password != r.PostForm.Get("repeat") {
				fail("The new passwords do not match.")
				return
			}
			if e := s.auth.ChangePassword(r, req.Current, req.Password); e != nil {
				fail(e.Error())
				return
			}
			http.Redirect(w, r, "/login", 303)
			return
		}
		if !s.auth.Reauthenticate(r, req.Current) {
			fail("Console password verification failed or too many attempts. Try again after one minute.")
			return
		}
		switch action {
		case "revoke-others":
			s.auth.RevokeOthers(r)
		case "revoke-session":
			s.auth.Revoke(req.Target)
		case "reveal-key":
			if s.administration == nil {
				fail("Application API access is not configured.")
				return
			}
			key, e := s.administration.GatewayKey()
			if e != nil {
				fail("The application API credential is unavailable.")
				return
			}
			if strings.Contains(r.Header.Get("Accept"), "application/json") {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{"key": key})
				return
			}
			s.administrationView(w, r, section, "", key, 200)
			return
		}
		http.Redirect(w, r, "/settings/access", 303)
		return
	}
	if s.administration == nil {
		fail("Device administration is not configured.")
		return
	}
	if action == "device-password" && req.Password != r.PostForm.Get("repeat") {
		fail("The new passwords do not match.")
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	_, e := s.administration.AdminAction(ctx, req)
	if e != nil {
		fail(e.Error())
		return
	}
	path := map[string]string{"account": "/settings/account", "wifi": "/network/wifi", "apps": "/apps/manage"}[section]
	if path == "" {
		fail(errors.New("Unknown administration section").Error())
		return
	}
	http.Redirect(w, r, path, 303)
}
func (s *Server) handleAdministrationStatus(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil || s.administration == nil {
		http.Error(w, "Unavailable", 403)
		return
	}
	section := r.URL.Query().Get("section")
	if section != "wifi" && section != "account" && section != "apps" {
		http.Error(w, "Invalid section", 400)
		return
	}
	a := s.administration.Administration(r.Context(), section, false)
	s.renderFragment(w, r, 200, "administration-status", view{Administration: &a})
}
