package webui

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"html/template"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed terminal.gohtml
var terminalHTML string

var terminalTemplate = template.Must(template.New("terminal").Parse(terminalHTML))
var guestToken = regexp.MustCompile("^[0-9a-f]{32}$")

func (s *Server) guestTerminal(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if !validEnvID(id) {
		http.NotFound(w, r)
		return
	}
	// xterm builds its own font and colour rules. Keep that permission local
	// to this page and keep scripts external, same-origin and non-evaluated.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; font-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = terminalTemplate.Execute(w, map[string]string{"ID": id, "CSRF": s.auth.CSRF(r)})
}

type guestRequest struct {
	Action string `json:"action"`
	Token  string `json:"token"`
	Path   string `json:"path"`
	Rows   int    `json:"rows"`
	Cols   int    `json:"cols"`
	Data   string `json:"data"`
	Size   int    `json:"size"`
	Offset int    `json:"offset"`
}

func guestPayload(r *http.Request, session string) (guestRequest, bool) {
	f := r.PostForm
	id, nonce := f.Get("id"), f.Get("nonce")
	if session == "" || !validEnvID(id) || !guestToken.MatchString(nonce) {
		return guestRequest{}, false
	}
	// A tab cannot attach to a different login or a different environment.
	key := sha256.Sum256([]byte(session + "\x00" + id + "\x00" + nonce))
	g := guestRequest{Action: f.Get("action"), Token: hex.EncodeToString(key[:]), Path: f.Get("path"), Data: f.Get("data")}
	if len(g.Path) > 300 || strings.ContainsRune(g.Path, 0) || len(g.Data) > 699052 {
		return g, false
	}
	switch g.Action {
	case "close":
		return g, g.Data == ""
	case "poll", "open":
		g.Rows, _ = strconv.Atoi(f.Get("rows"))
		g.Cols, _ = strconv.Atoi(f.Get("cols"))
		return g, g.Rows >= 2 && g.Rows <= 240 && g.Cols >= 10 && g.Cols <= 500 && len(g.Data) <= 32768
	case "list":
		return g, strings.HasPrefix(g.Path, "/") && g.Data == ""
	case "upload", "download":
		var e1, e2 error
		g.Size, e1 = strconv.Atoi(f.Get("size"))
		g.Offset, e2 = strconv.Atoi(f.Get("offset"))
		return g, e1 == nil && e2 == nil && g.Size >= 0 && g.Size <= 128<<20 && g.Offset >= 0 && g.Offset <= g.Size && g.Offset%(512<<10) == 0 && strings.HasPrefix(g.Path, "/")
	}
	return g, false
}

func (s *Server) guestAction(w http.ResponseWriter, r *http.Request) {
	g, ok := guestPayload(r, s.auth.CSRF(r))
	if !ok {
		http.Error(w, "Invalid guest request", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	data, e := s.hostRequest(ctx, "guest", r.PostForm.Get("id"), g)
	if e != nil {
		http.Error(w, "Guest unavailable or access disabled. Check the environment before retrying.", 409)
		return
	}
	desktopData(w, data)
}
