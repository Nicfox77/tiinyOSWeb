package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var storeAsset = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*\.(js|css|svg|png|jpg|jpeg|webp|woff2?|wasm|json|gif|ico|avif|ttf)$`)

// Serve only the operator-supplied renderer entry point and regular assets.
func (s *Server) mountModelStore(mux *http.ServeMux) {
	if s.auth == nil || s.modelManager == nil || s.modelStoreDir == "" {
		return
	}
	mux.HandleFunc("GET /models/store/{$}", s.serveRenderer)
	if f, err := os.Stat(filepath.Join(s.modelStoreDir, "desktop.js")); err == nil && f.Mode().IsRegular() {
		s.desktopEnabled = true
		mux.HandleFunc("GET /desktop/models", s.desktopModelList)
		if s.pocket != nil {
			s.auth.FormLimit("/desktop/guest", 3<<20)
			mux.HandleFunc("POST /desktop/guest", s.guestAction)
			mux.HandleFunc("GET /desktop/terminal", s.guestTerminal)
			mux.HandleFunc("GET /desktop/manage/{section}", s.manageRead)
			mux.HandleFunc("POST /desktop/manage/{step}", s.manageChange)
		}
		mux.HandleFunc("GET /desktop/artwork", s.desktopArtwork)
		mux.HandleFunc("GET /desktop/details", s.desktopDetails)
		mux.HandleFunc("GET /desktop/report/{section}", s.desktopReport)
		mux.HandleFunc("GET /desktop/{$}", s.serveRenderer)
		mux.HandleFunc("GET /desktop/usage", s.desktopUsage)
		mux.HandleFunc("GET /desktop/resources", s.desktopResources)
		s.auth.FormLimit("/desktop/chat", 256<<10)
		s.auth.FormLimit("/desktop/main", 384<<10)
		s.auth.FormLimit("/desktop/library", 768<<10)
		s.auth.FormLimit("/desktop/vault", 9<<20)
		s.auth.FormLimit("/desktop/memory", 32<<10)
		mux.HandleFunc("GET /desktop/memory/session", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
		mux.HandleFunc("GET /desktop/memory", s.desktopMemory)
		mux.HandleFunc("POST /desktop/memory", s.desktopMemory)
		mux.HandleFunc("POST /desktop/vault", s.desktopUpload)
		mux.HandleFunc("POST /desktop/library", s.desktopLibrary)
		mux.HandleFunc("POST /desktop/main", s.desktopMain)
		mux.HandleFunc("GET /desktop/chat", s.desktopChat)
		mux.HandleFunc("POST /desktop/chat", s.desktopChat)
		mux.HandleFunc("POST /desktop/preference", s.desktopPreference)
		mux.HandleFunc("GET /desktop/desktop.js", func(w http.ResponseWriter, r *http.Request) {
			http.ServeFile(w, r, filepath.Join(s.modelStoreDir, "desktop.js"))
		})
	}
	mux.HandleFunc("GET /models/store/state", s.handleModelStoreState)
	mux.HandleFunc("GET /models/store/assets/{asset}", s.serveAsset)
	mux.HandleFunc("GET /desktop/assets/{asset}", s.serveAsset)
}

func (s *Server) desktopUsage(w http.ResponseWriter, r *http.Request) {
	live, ok := s.provider.(*snapshotCache).source.(*LiveProvider)
	if !ok {
		http.Error(w, "Usage unavailable", 503)
		return
	}
	reader, ok := live.client.(interface {
		WeeklyUsage(context.Context, string, bool) (json.RawMessage, error)
	})
	if !ok {
		http.Error(w, "Usage unavailable", 503)
		return
	}
	usage, err := reader.WeeklyUsage(r.Context(), r.URL.Query().Get("start"), r.URL.Query().Get("section") == "agents")
	if err != nil {
		http.Error(w, "Usage unavailable", 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(usage)
}

func (s *Server) serveRenderer(w http.ResponseWriter, r *http.Request) {
	root, err := os.OpenRoot(s.modelStoreDir)
	if err != nil {
		http.Error(w, "Model Store renderer unavailable", 503)
		return
	}
	defer root.Close()
	index, err := root.ReadFile("index.html")
	if err != nil || bytes.Count(index, []byte("</head>")) != 1 {
		http.Error(w, "Model Store renderer unavailable", 503)
		return
	}
	if r.URL.Path == "/desktop/" {
		if s.observe {
			index = bytes.Replace(index, []byte("</head>"), []byte(`<meta name="pocket-observe" content="true"></head>`), 1)
		}
		w.Header().Set("Content-Security-Policy", strings.Replace(w.Header().Get("Content-Security-Policy"), "img-src ", "frame-src 'self' "+s.site.Origin("9443")+"; img-src blob: ", 1))
		w.Header().Set("Cache-Control", "no-store")
		index = bytes.Replace(index, []byte("</head>"), []byte(`<meta name="csrf" content="`+s.auth.CSRF(r)+`"></head>`), 1)
		index = bytes.Replace(index, []byte("</head>"), []byte(`<link rel="stylesheet" href="/static/css/desktop.css"><script src="/static/js/desktop-chat.js"></script><script src="/static/js/qr.js"></script><script src="/static/js/desktop-manage.js"></script><script src="/static/js/desktop-services.js"></script><script src="/static/js/desktop.js"></script><script src="/desktop/desktop.js"></script></head>`), 1)
	} else {
		index = bytes.Replace(index, []byte("</head>"), []byte(`<link rel="stylesheet" href="/static/css/model-store.css"><script src="/static/js/model-store.js"></script></head>`), 1)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(index)
}
func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("asset")
	if !storeAsset.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	root, err := os.OpenRoot(s.modelStoreDir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	f, err := root.Open(filepath.Join("assets", name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, name, info.ModTime(), f)

}

type storeRow struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Status   string `json:"status,omitempty"`
	Action   string `json:"action,omitempty"`
	Resident bool   `json:"resident"`
}

func (s *Server) handleModelStoreState(w http.ResponseWriter, r *http.Request) {
	c := s.modelManager.Models(r.Context())
	blocked := c.Blocked
	if s.maintenanceFile != "" {
		if _, err := os.Lstat(s.maintenanceFile); !os.IsNotExist(err) {
			blocked = "Native maintenance or recovery is in progress."
		}
	}
	installed, online := []storeRow{}, []storeRow{}
	for _, m := range c.Installed {
		status := m.Status
		if c.Blocked != "" && c.BudgetUsed == nil {
			status = "unknown"
		}
		action := ""
		if blocked == "" && !c.Pending {
			want := "load"
			if m.Resident {
				want = "unload"
			}
			if m.Action == want {
				action = want
			}
			for _, a := range m.Actions {
				if a == want {
					action = want
				}
			}
		}
		installed = append(installed, storeRow{m.ID, m.Name, status, action, m.Resident})
	}
	for _, m := range c.Online {
		online = append(online, storeRow{ID: m.ID, Label: m.Name})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Installed   []storeRow `json:"installed"`
		Online      []storeRow `json:"online"`
		Blocked     string     `json:"blocked"`
		OnlineError string     `json:"onlineError"`
		Pending     bool       `json:"pending"`
	}{installed, online, blocked, c.OnlineError, c.Pending})
}

func (s *Server) desktopArtwork(w http.ResponseWriter, r *http.Request) {
	files := []string{}
	valid := regexp.MustCompile(`^agent-[0-9a-f]{64}\.webp$`)
	entries, _ := os.ReadDir(filepath.Join(s.modelStoreDir, "assets"))
	for _, entry := range entries {
		if entry.Type().IsRegular() && valid.MatchString(entry.Name()) {
			files = append(files, entry.Name())
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(files)
}
