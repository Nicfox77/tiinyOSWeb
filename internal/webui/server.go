package webui

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"pocket-console/internal/modellane"
	"pocket-console/internal/pocketops"
	"pocket-console/internal/site"
	"strings"
	"sync"
	"time"

	"pocket-console/internal/adminauth"
	"pocket-console/web"
)

//go:embed templates
var templateFS embed.FS

// themeCookie carries an explicit theme choice for browsers without
// JavaScript. It is a convenience only: the localStorage preference set by
// the header toggle always wins, and with neither set the operating system
// preference is used.
const themeCookie = "pc-theme"

// themeKey is the localStorage key holding the explicit theme preference.
const themeKey = "pocket-console.theme"

// nonceKey is the context key holding the per-request CSP nonce.
type nonceKey struct{}

// Options configures a Server.
type Options struct {
	LocalLane       *modellane.Lane
	Observe         bool
	Site            site.Config
	Pocket          *pocketops.Client
	MaintenanceFile string
	ModelStoreDir   string // Optional trusted, private tiinyOS renderer directory.
	// Provider supplies read-only device state. Defaults to SampleProvider.
	Provider Provider
	// Logger receives request and render errors. Defaults to slog.Default().
	Logger *slog.Logger
	// Version is shown in the footer and the health endpoint.
	Version               string
	Auth                  *adminauth.Auth
	AppManager            AppManager
	ModelManager          ModelManager
	SettingsManager       SettingsManager
	AdministrationManager AdministrationManager
	Imports               ImportService
	Benchmarks            BenchmarkService
}

// Server renders the Pocket Console pages.
//
// A Server is safe for concurrent use: the template sets are parsed once at
// construction and never mutated afterwards.
type Server struct {
	localLane       *modellane.Lane
	observe         bool
	site            site.Config
	pocket          *pocketops.Client
	deviceWrite     sync.Mutex
	vendorState     vendorJob
	desktopEnabled  bool
	libraryMu       sync.Mutex
	maintenanceFile string
	modelStoreDir   string
	provider        Provider
	logger          *slog.Logger
	version         string
	pages           map[string]*template.Template
	fragments       *template.Template
	auth            *adminauth.Auth
	appManager      AppManager
	modelManager    ModelManager
	settingsManager SettingsManager
	administration  AdministrationManager
	confirmations   confirmations
	imports         ImportService
	benchmarks      BenchmarkService
}

// New builds a Server and parses the embedded templates.
func New(opts Options) (*Server, error) {
	provider := opts.Provider
	if provider == nil {
		provider = NewSampleProvider()
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	version := opts.Version
	if version == "" {
		version = "0.1.0-dev"
	}

	s := &Server{
		localLane: opts.LocalLane, observe: opts.Observe, maintenanceFile: opts.MaintenanceFile,
		pocket:        opts.Pocket,
		modelStoreDir: opts.ModelStoreDir, site: opts.Site,
		provider:        &snapshotCache{source: provider, ttl: 2 * time.Second},
		logger:          logger,
		version:         version,
		pages:           map[string]*template.Template{},
		auth:            opts.Auth,
		appManager:      opts.AppManager,
		modelManager:    opts.ModelManager,
		settingsManager: opts.SettingsManager,
		administration:  opts.AdministrationManager,
		imports:         opts.Imports,
		benchmarks:      opts.Benchmarks,
	}
	if s.auth != nil {
		s.auth.FormLimit("/imports/action", 6<<20)
	}

	for _, page := range []string{"overview", "models", "imports", "benchmarks", "apps", "network", "settings", "notfound", "error", "app_confirm", "control_confirm", "administration"} {
		tmpl, err := parsePage(page)
		if err != nil {
			return nil, fmt.Errorf("parse template %q: %w", page, err)
		}
		s.pages[page] = tmpl
	}

	fragments, err := parseFragments()
	if err != nil {
		return nil, fmt.Errorf("parse fragment templates: %w", err)
	}
	s.fragments = fragments

	return s, nil
}

// parsePage parses the shared layout, the shared partials and one page
// template into a single template set.
func parsePage(page string) (*template.Template, error) {
	return template.New("pocket-console").Funcs(templateFuncs()).ParseFS(
		templateFS,
		"templates/layout.gohtml",
		"templates/partials/*.gohtml",
		"templates/pages/"+page+".gohtml",
	)
}

// parseFragments parses the shared partials on their own, for the HTMX
// endpoints that swap a fragment into the page.
func parseFragments() (*template.Template, error) {
	return template.New("pocket-console-fragments").Funcs(templateFuncs()).ParseFS(
		templateFS,
		"templates/partials/*.gohtml",
	)
}

// Handler returns the HTTP handler for the console.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /{$}", s.handleOverview)
	mux.HandleFunc("GET /models", s.handleModels)
	s.mountModelStore(mux)
	mux.HandleFunc("GET /models/imports", s.handleImports)
	mux.HandleFunc("GET /models/benchmarks", s.handleBenchmarks)
	mux.HandleFunc("GET /benchmarks/state", s.handleBenchmarkState)
	mux.HandleFunc("POST /benchmarks/start", s.handleBenchmarkStart)
	mux.HandleFunc("POST /benchmarks/stop", s.handleBenchmarkStop)
	mux.HandleFunc("GET /benchmarks/results/{id}", s.handleBenchmarkDownload)
	mux.HandleFunc("GET /imports/state", s.handleImportState)
	mux.HandleFunc("POST /imports/confirm", s.handleImportTicket)
	mux.HandleFunc("POST /imports/action", s.handleImportAction)
	mux.HandleFunc("GET /apps", s.handleApps)
	mux.HandleFunc("GET /apps/confirm", s.handleAppConfirm)
	mux.HandleFunc("POST /apps/action", s.handleAppAction)
	mux.HandleFunc("GET /network", s.handleNetwork)
	mux.HandleFunc("GET /settings", s.handleSettings)
	for _, path := range []string{"/settings/access", "/settings/account", "/network/wifi", "/apps/manage"} {
		mux.HandleFunc("GET "+path, s.handleAdministration)
	}
	mux.HandleFunc("POST /administration/action", s.handleAdministrationAction)
	mux.HandleFunc("GET /administration/status", s.handleAdministrationStatus)
	mux.HandleFunc("GET /controls/confirm", s.handleControlConfirm)
	mux.HandleFunc("POST /controls/action", s.handleControlAction)
	mux.HandleFunc("GET /partials/model-controls", s.handleModelControls)
	mux.HandleFunc("GET /firmware/status", s.handleFirmwareStatus)
	mux.HandleFunc("POST /firmware/check", s.handleFirmwareCheck)

	// HTMX fragments. Both are read-only or produce an explicit, honest
	// outcome; neither changes device state.
	mux.HandleFunc("GET /partials/models", s.handleModelsFragment)
	mux.HandleFunc("POST /partials/action", s.handleActionFragment)

	mux.HandleFunc("GET /healthz", s.handleHealth)

	if handler, err := s.staticHandler(); err == nil {
		mux.Handle("GET /static/", http.StripPrefix("/static/", handler))
	} else {
		s.logger.Error("static assets unavailable", "error", err)
	}

	mux.HandleFunc("/", s.handleNotFound)

	var handler http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.observe && r.Method != http.MethodGet && r.Method != http.MethodHead {
			// Authentication handles login and logout before reaching the application.
			http.Error(w, "Observation mode. Changes are disabled.", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost {
			if s.maintenanceFile != "" {
				if _, e := os.Lstat(s.maintenanceFile); !os.IsNotExist(e) {
					http.Error(w, "Native maintenance is working or needs recovery. Open Maintenance and recovery before making changes.", 503)
					return
				}
			}
			defer s.provider.(*snapshotCache).invalidate()
		}
		mux.ServeHTTP(w, r)
	})
	if s.auth != nil {
		handler = s.auth.Handler(handler)
	}
	return s.withSecurityHeaders(handler)
}

// staticHandler serves the embedded static asset tree.
func (s *Server) staticHandler() (http.Handler, error) {
	sub, err := fs.Sub(web.Static, "static")
	if err != nil {
		return nil, err
	}
	return http.FileServer(http.FS(sub)), nil
}

// withSecurityHeaders sets the response headers for every request.
//
// The content security policy allows only same-origin assets and a single
// per-request nonce for the inline theme bootstrap script, so the console
// never reaches out to a CDN or any third party.
func (s *Server) withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce := newNonce()
		w.Header().Set("Content-Security-Policy", fmt.Sprintf(
			"default-src 'none'; media-src 'self' blob:; img-src 'self' data:; style-src 'self'; "+
				"script-src 'self' 'nonce-%s'; connect-src 'self'; font-src 'self'; "+
				"form-action 'self'; base-uri 'none'; frame-ancestors 'none'",
			nonce))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		// Only the authenticated management documents can be embedded by our own workspace.
		if s.desktopEnabled && r.Header.Get("Sec-Fetch-Dest") == "iframe" && r.Header.Get("Sec-Fetch-Site") == "same-origin" {
			switch r.URL.Path {
			case "/settings", "/settings/account", "/settings/access", "/network", "/network/wifi", "/apps", "/apps/manage", "/apps/confirm", "/models/imports", "/models/benchmarks", "/models", "/controls/confirm":
				w.Header().Set("X-Frame-Options", "SAMEORIGIN")
				w.Header().Set("Content-Security-Policy", strings.Replace(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'", "frame-ancestors 'self'", 1))
			}
		}
		// Browsers ignore COOP on plain HTTP private addresses and emit a
		// console warning. Apply it where the origin can support it.
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		ip := net.ParseIP(host)
		if r.TLS != nil || host == "localhost" || (ip != nil && ip.IsLoopback()) {
			w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		}
		r = r.WithContext(context.WithValue(r.Context(), nonceKey{}, nonce))
		next.ServeHTTP(w, r)
	})
}

// newNonce returns a random base64 nonce for the content security policy.
//
// The nonce uses the URL safe base64 alphabet. The standard alphabet can
// contain '+' and '/', which the HTML template escapes when the nonce is
// written into the script attribute; the escaped and unescaped forms then
// differ in the raw response even though a browser resolves them to the
// same value. The URL safe alphabet needs no escaping, so the header and the
// document always carry the identical nonce.
func newNonce() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		// A failure here would only weaken the policy nonce, never break the
		// page: fall back to a fixed value and let the request continue.
		return "pocket-console-static-nonce"
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

// nonceFrom returns the CSP nonce attached to the request.
func nonceFrom(ctx context.Context) string {
	if nonce, ok := ctx.Value(nonceKey{}).(string); ok {
		return nonce
	}
	return ""
}

// baseView returns a view pre-filled with the values every page needs.
func (s *Server) baseView(r *http.Request, title, active string) (view, error) {
	snapshot, err := s.provider.Snapshot(r.Context())
	if err != nil {
		return view{}, err
	}
	pref, attr := themePreference(r)
	mode := "live"
	if snapshot.Source != "live" {
		mode = "preview"
	}
	csrf := ""
	if s.auth != nil {
		csrf = s.auth.CSRF(r)
	}
	return view{
		Title:         title,
		ActiveNav:     active,
		Snapshot:      snapshot,
		SourceLabel:   s.provider.Describe(),
		Sample:        snapshot.Source != "live",
		Build:         Build{Version: s.version, Mode: mode},
		CSRF:          csrf,
		Authenticated: s.auth != nil,
		ThemePref:     pref,
		ThemeAttr:     attr,
		Path:          r.URL.Path,
	}, nil
}

// themePreference reads the appearance preference stored in the cookie.
//
// The cookie is only a fallback for browsers without JavaScript: the page
// script prefers the localStorage value and overwrites the cookie when the
// user changes the theme. An empty attribute means the operating system
// preference decides, which is the default for a first visit.
func themePreference(r *http.Request) (pref, attr string) {
	pref = "system"
	if cookie, err := r.Cookie(themeCookie); err == nil {
		if value, ok := themeFromQuery(cookie.Value); ok {
			pref = value
		}
	}
	attr = ""
	if pref == "light" || pref == "dark" {
		attr = pref
	}
	return pref, attr
}

// render writes a full page.
func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, page string, data view) {
	tmpl, ok := s.pages[page]
	if !ok {
		s.logger.Error("missing page template", "page", page)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	data.Observe = s.observe
	data.DesktopEnabled = s.desktopEnabled
	data.ModelStoreEnabled = s.modelStoreDir != "" && s.modelManager != nil && s.auth != nil
	data.Nonce = nonceFrom(r.Context())

	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		s.logger.Error("render page failed", "page", page, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if _, err := buf.WriteTo(w); err != nil {
		s.logger.Error("write response failed", "page", page, "error", err)
	}
}

// renderFragment writes an HTMX fragment.
func (s *Server) renderFragment(w http.ResponseWriter, r *http.Request, status int, name string, data any) {
	var buf bytes.Buffer
	if err := s.fragments.ExecuteTemplate(&buf, name, data); err != nil {
		s.logger.Error("render fragment failed", "fragment", name, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if _, err := buf.WriteTo(w); err != nil {
		s.logger.Error("write response failed", "fragment", name, "error", err)
	}
}

// handleOverview renders the dashboard.
func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	data, err := s.baseView(r, "Overview", "overview")
	if err != nil {
		s.handleDataError(w, r, err)
		return
	}
	data.Stats = summaryStats(data.Snapshot)
	data.Actions = quickActions()
	if s.auth != nil {
		links := map[string]string{"check-updates": "/settings#firmware-heading", "install-app": "/apps#gallery-heading", "upload-model": "/models", "open-chat": "/apps#apps-heading"}
		for i := range data.Actions {
			data.Actions[i].Href = links[data.Actions[i].ID]
		}
	}
	data.DeviceFields = deviceFields(data.Snapshot)
	data.RecentModels = firstModels(data.Snapshot.Models, 2)
	data.InstalledApps = firstApps(data.Snapshot.Apps, 3)
	s.render(w, r, http.StatusOK, "overview", data)
}

// handleModels renders the model library.
func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	var catalog *ModelCatalog
	var reads sync.WaitGroup
	reads.Go(func() { catalog = s.controlCatalog(r) })
	data, err := s.baseView(r, "Models", "models")
	reads.Wait()
	if err != nil {
		s.handleDataError(w, r, err)
		return
	}
	data.ModelCatalog = catalog

	data.ModelState = r.URL.Query().Get("state")
	if r.URL.Query().Get("operation") == "unverified" {
		data.ErrorMessage = "Operation not completed or outcome unverified. Review the current status below. No automatic retry was made."
	}
	data.Query = strings.TrimSpace(r.URL.Query().Get("q"))
	data.Models = filterModels(data.Snapshot.Models, data.Query)
	s.render(w, r, http.StatusOK, "models", data)
}

// handleApps renders the installed application list.
func (s *Server) handleApps(w http.ResponseWriter, r *http.Request) {
	data, err := s.baseView(r, "Apps", "apps")
	if err != nil {
		s.handleDataError(w, r, err)
		return
	}
	data.Apps = data.Snapshot.Apps
	if s.auth != nil && s.appManager != nil {
		data.Gallery = s.appManager.Catalog()
		for i := range data.Gallery {
			for _, a := range data.Apps {
				target := data.Gallery[i].ServiceID
				if target == "" {
					target = data.Gallery[i].ID
				}
				if a.ID == target {
					data.Gallery[i].Installed = true
					data.Gallery[i].Status = a.Status
				}
			}
		}
	}
	data.InstalledApps = firstApps(data.Snapshot.Apps, 3)
	s.render(w, r, http.StatusOK, "apps", data)
}

// handleNetwork renders the read-only network view.
func (s *Server) handleNetwork(w http.ResponseWriter, r *http.Request) {
	data, err := s.baseView(r, "Network", "network")
	if err != nil {
		s.handleDataError(w, r, err)
		return
	}
	data.Interfaces = data.Snapshot.Interfaces
	data.DNS = data.Snapshot.DNS
	data.Gateway = data.Snapshot.Gateway
	s.render(w, r, http.StatusOK, "network", data)
}

// handleSettings renders the settings page.
//
// With JavaScript the appearance choice is applied immediately and stored in
// localStorage. Without JavaScript the form submits here and the choice is
// stored in a cookie, so the preference still survives a reload.
func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if theme, ok := themeFromQuery(r.URL.Query().Get("theme")); ok {
		http.SetCookie(w, &http.Cookie{
			Name:     themeCookie,
			Value:    theme,
			Path:     "/",
			MaxAge:   60 * 60 * 24 * 365,
			SameSite: http.SameSiteLaxMode,
			HttpOnly: true,
		})
		http.Redirect(w, r, "/settings", http.StatusSeeOther)
		return
	}

	var settings *DeviceSettings
	var reads sync.WaitGroup
	if s.auth != nil && s.settingsManager != nil {
		reads.Go(func() { v := s.settingsManager.Settings(r.Context()); settings = &v })
	}
	data, err := s.baseView(r, "Settings", "settings")
	reads.Wait()
	if err != nil {
		s.handleDataError(w, r, err)
		return
	}
	data.ThemeOptions = themeOptions()
	data.DeviceSettings = settings
	if r.URL.Query().Get("operation") == "unverified" {
		data.ErrorMessage = "The operation could not be verified. No automatic retry was sent. Review current status before another explicit check."
	}
	s.render(w, r, http.StatusOK, "settings", data)
}

// handleModelsFragment returns the filtered model list for HTMX.
func (s *Server) handleModelsFragment(w http.ResponseWriter, r *http.Request) {
	if s.auth != nil && s.modelManager != nil {
		s.handleModelControls(w, r)
		return
	}
	snapshot, err := s.provider.Snapshot(r.Context())
	if err != nil {
		s.handleDataError(w, r, err)
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	data := view{
		Query:       query,
		Models:      filterModels(snapshot.Models, query),
		SourceLabel: s.provider.Describe(),
		Sample:      snapshot.Source != "live",
	}
	s.renderFragment(w, r, http.StatusOK, "models-list", data)
}

// handleActionFragment answers a quick action.
//
// No action reaches a device. The response is an explicit statement of what
// would have happened and a pointer to the page where the real work lives.
func (s *Server) handleActionFragment(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	action := strings.TrimSpace(r.PostFormValue("action"))
	outcome, ok := actionOutcomes[action]
	if !ok {
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	if _, live := s.provider.(*snapshotCache).source.(*LiveProvider); live {
		outcome.Body = "This operation is unavailable in this build. No device state was changed."
		if action == "install-app" {
			outcome.Body = "Open Apps to review the gallery and confirm an app operation."
		}
	}
	s.renderFragment(w, r, http.StatusOK, "action-result", ActionOutcome{
		Title:    outcome.Title,
		Body:     outcome.Body,
		Link:     outcome.Link,
		LinkText: outcome.LinkText,
	})
}

// handleHealth answers a small JSON health document.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	payload := map[string]string{
		"status":  "ok",
		"mode":    "live",
		"source":  s.provider.Describe(),
		"version": s.version,
	}
	if _, ok := s.provider.(*snapshotCache).source.(*SampleProvider); ok {
		payload["mode"] = "preview"
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		s.logger.Error("write health failed", "error", err)
	}
}

// handleNotFound renders the not found page, or a method error when the path
// exists but the method does not.
func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	if methods, ok := allowedMethods(r.URL.Path); ok {
		w.Header().Set("Allow", strings.Join(methods, ", "))
		data := view{
			Title:        "Method not allowed",
			SourceLabel:  s.provider.Describe(),
			Build:        Build{Version: s.version, Mode: "preview"},
			ErrorMessage: "This address only answers " + strings.Join(methods, " and ") + " requests.",
		}
		s.render(w, r, http.StatusMethodNotAllowed, "error", data)
		return
	}

	data, err := s.baseView(r, "Page not found", "notfound")
	if err != nil {
		data = view{
			Title:       "Page not found",
			Build:       Build{Version: s.version, Mode: "preview"},
			SourceLabel: s.provider.Describe(),
			Path:        r.URL.Path,
		}
	}
	s.render(w, r, http.StatusNotFound, "notfound", data)
}

// allowedMethods reports the methods a known address answers. It is used to
// turn a wrong method into a clear 405 instead of a 404.
func allowedMethods(path string) ([]string, bool) {
	switch path {
	case "/", "/models", "/apps", "/network", "/settings", "/healthz", "/partials/models":
		return []string{http.MethodGet}, true
	case "/partials/action":
		return []string{http.MethodPost}, true
	default:
		return nil, false
	}
}

// handleDataError renders the error page.
func (s *Server) handleDataError(w http.ResponseWriter, r *http.Request, cause error) {
	s.logger.Error("device data unavailable", "error", cause)
	data := view{
		Title:        "Device data unavailable",
		SourceLabel:  s.provider.Describe(),
		Build:        Build{Version: s.version, Mode: "preview"},
		ErrorMessage: "The device adapter did not return any state, so this page has nothing to show.",
	}
	s.render(w, r, http.StatusServiceUnavailable, "error", data)
}

// themeFromQuery validates a theme choice submitted by the settings form.
func themeFromQuery(value string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "system", "light", "dark":
		return strings.ToLower(strings.TrimSpace(value)), true
	default:
		return "", false
	}
}

// firstModels returns at most n models.
func firstModels(models []ModelInfo, n int) []ModelInfo {
	if len(models) <= n {
		return models
	}
	return models[:n]
}

// firstApps returns at most n apps.
func firstApps(apps []AppInfo, n int) []AppInfo {
	if len(apps) <= n {
		return apps
	}
	return apps[:n]
}
