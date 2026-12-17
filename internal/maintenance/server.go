package maintenance

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"pocket-console/internal/adminauth"
	"pocket-console/web"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Config struct {
	Store, Helper, AdminFile string
	PublicOrigins            []string
	PublisherKey             []byte
}
type Job struct{ ID, Action, Target, State, Message, Started string }
type SavedBackup struct {
	ID, Scope, Created string
	Size               int64
}
type operationRefused string
type restoreDataKey struct{}

func readPrivateSized(path string, limit int64) ([]byte, error) {
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > limit {
		return nil, errors.New("private file is unsafe or too large")
	}
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil || int64(len(b)) > limit {
		return nil, errors.New("private file read failed")
	}
	return b, nil
}

func (e operationRefused) Error() string { return string(e) }

type ticket struct {
	action, target, csrf string
	expires              time.Time
}
type Server struct {
	cfg     Config
	version string
	auth    *adminauth.Auth
	mu      sync.Mutex
	jobs    []Job
	tickets map[string]ticket
	busy    bool
	run     func(context.Context, string, string, string) ([]byte, error)
}

func Load(path, version string) (*Server, error) {
	raw, e := adminauth.ReadPrivate(path)
	if e != nil {
		return nil, e
	}
	var cfg Config
	if json.Unmarshal(raw, &cfg) != nil {
		return nil, errors.New("invalid maintenance configuration")
	}
	return New(cfg, version)
}
func New(cfg Config, version string) (*Server, error) {
	if !filepath.IsAbs(cfg.Store) || !filepath.IsAbs(cfg.Helper) || len(cfg.PublisherKey) != ed25519.PublicKeySize {
		return nil, errors.New("invalid installed maintenance paths or signing key")
	}
	st, e := os.Lstat(cfg.Store)
	if e != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return nil, errors.New("private native store required")
	}
	a, e := adminauth.New(cfg.AdminFile, cfg.PublicOrigins)
	if e != nil {
		return nil, e
	}
	a.Scoped("/maintenance", MaxArtifact+(2<<20))
	s := &Server{cfg: cfg, version: version, auth: a, tickets: map[string]ticket{}}
	if raw, e := readPrivateSized(filepath.Join(cfg.Store, "jobs.json"), 256<<10); e == nil {
		if json.Unmarshal(raw, &s.jobs) != nil {
			return nil, errors.New("maintenance history needs owner inspection")
		}
	} else if !os.IsNotExist(e) {
		return nil, errors.New("maintenance history needs owner inspection")
	}
	for i := range s.jobs {
		if s.jobs[i].State == "working" {
			s.jobs[i].State = "unknown"
			s.jobs[i].Message = "Maintenance restarted. Inspect status and use verified rollback if needed; the action was not replayed."
		}
	}
	for _, j := range s.jobs {
		if j.Action == "backup" && j.State == "completed" {
			dir := filepath.Join(cfg.Store, "work", j.ID)
			if st, e := os.Stat(filepath.Join(dir, "backup.pcbackup")); e == nil {
				if _, e := os.Stat(filepath.Join(dir, "backup.json")); os.IsNotExist(e) {
					b, _ := json.Marshal(SavedBackup{j.ID, j.Target, j.Started, st.Size()})
					if e := adminauth.ReplacePrivate(filepath.Join(dir, "backup.json"), b); e != nil {
						return nil, e
					}
				}
			}
		}
	}
	for _, name := range []string{"restore.plain", "snapshot.plain"} {
		files, _ := filepath.Glob(filepath.Join(cfg.Store, "work", "*", name))
		for _, f := range files {
			os.Remove(f)
		}
	}
	s.run = func(ctx context.Context, action, target, id string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "/usr/bin/python3", cfg.Helper, action, target, id)
		if raw, ok := ctx.Value(restoreDataKey{}).([]byte); ok && action == "restore" {
			cmd.Stdin = bytes.NewReader(raw)
		}
		out, e := cmd.Output()
		if e != nil {
			var result struct{ Message string }
			if json.Unmarshal(out, &result) == nil && result.Message != "" {
				return nil, operationRefused(result.Message)
			}
		}
		if len(out) > MaxArtifact {
			return nil, errors.New("maintenance output exceeds its limit")
		}
		return out, e
	}
	return s, nil
}
func randomID() string {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		panic("randomness unavailable")
	}
	return hex.EncodeToString(b)
}
func (s *Server) save() error {
	b, e := json.Marshal(s.jobs)
	if e != nil {
		return e
	}
	return adminauth.ReplaceHistory(filepath.Join(s.cfg.Store, "jobs.json"), b)
}
func (s *Server) spaceFor(size int) error {
	var st syscall.Statfs_t
	if e := syscall.Statfs(s.cfg.Store, &st); e != nil {
		return operationRefused("Native archive storage is unavailable")
	}
	if st.Bavail*uint64(st.Bsize) < uint64(size)+(512<<20) {
		return operationRefused("Keep at least 512 MiB free on system storage. Download and remove older device backups or staged release packages first")
	}
	return nil
}
func (s *Server) backups() []SavedBackup {
	out := []SavedBackup{}
	files, _ := filepath.Glob(filepath.Join(s.cfg.Store, "work", "*", "backup.json"))
	for _, p := range files {
		raw, e := adminauth.ReadPrivate(p)
		var b SavedBackup
		if e != nil || json.Unmarshal(raw, &b) != nil || len(b.ID) != 32 || !safeID.MatchString(b.ID) || filepath.Base(filepath.Dir(p)) != b.ID {
			continue
		}
		st, e := os.Lstat(filepath.Join(filepath.Dir(p), "backup.pcbackup"))
		if e == nil && st.Mode().IsRegular() && st.Mode().Perm()&0077 == 0 {
			b.Size = st.Size()
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	return out
}
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.FileServer(http.FS(web.Static)))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "ok", "version": s.version})
	})
	mux.HandleFunc("GET /{$}", s.page)
	mux.HandleFunc("POST /action", s.action)
	mux.HandleFunc("GET /diagnostics", s.diagnostics)
	mux.HandleFunc("GET /backup/{id}", s.download)
	auth := s.auth.Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		if r.URL.Path == "/maintenance" {
			http.Redirect(w, r, "/maintenance/", 303)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/maintenance/") {
			http.NotFound(w, r)
			return
		}
		clone := r.Clone(r.Context())
		u := *r.URL
		u.Path = strings.TrimPrefix(u.Path, "/maintenance")
		clone.URL = &u
		auth.ServeHTTP(w, clone)
	})
}
func (s *Server) issue(action, target, csrf string) string {
	now := time.Now()
	for id, t := range s.tickets {
		if now.After(t.expires) || (t.csrf == csrf && t.action == action && t.target == target) {
			delete(s.tickets, id)
		}
	}
	if len(s.tickets) > 1024 {
		return ""
	}
	id := randomID()
	s.tickets[id] = ticket{action, target, csrf, now.Add(15 * time.Minute)}
	return id
}

type form struct{ Action, Target, Nonce, Title, Note string }
type view struct {
	Backups       []SavedBackup
	CSRF, Version string
	Busy          bool
	Jobs          []Job
	Forms         []form
	Releases      []Release
	Status        string
}

func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	raw, e := s.run(ctx, "status", "", "")
	if e != nil || !json.Valid(raw) {
		raw = []byte(`{"state":"Native status unavailable. No action was repeated."}`)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v := view{CSRF: s.auth.CSRF(r), Version: s.version, Busy: s.busy, Jobs: append([]Job{}, s.jobs...), Status: string(raw)}
	v.Backups = s.backups()
	// Status is rendered as escaped text, never inserted as executable JavaScript.
	for _, a := range []form{{Action: "backup", Target: "console-config", Title: "Create encrypted configuration backup", Note: "Briefly pauses the console. Includes its login, managed device/app credentials and saved app configuration. Models, app databases, chats, VPN identity and TLS keys are excluded."}, {Action: "restore", Target: "console-config", Title: "Restore console configuration", Note: "Restores the console login and valid managed device/app credentials. Saved service specifications are reference copies; installed services and journals are kept. Requires the backup passphrase and matching device. Current configuration is preserved first. Active or unresolved operations block restoration."}, {Action: "restart", Target: "console", Title: "Restart console", Note: "Restarts only the Docker console. Model and app data are retained."}, {Action: "rollback", Target: "console", Title: "Roll back console", Note: "Restores the last saved service record and verifies health. It does not roll back databases or credentials."}, {Action: "rollback", Target: "gateway", Title: "Roll back gateway", Note: "Restores the previous native gateway unit. HTTPS briefly reconnects; the maintenance worker stays running."}, {Action: "reconcile", Target: "operations", Title: "Recheck interrupted operations", Note: "Observes native state and resolves only outcomes that can be proven. It never resends the original command."}} {
		a.Nonce = s.issue(a.Action, a.Target, v.CSRF)
		v.Forms = append(v.Forms, a)
	}
	v.Forms = append(v.Forms, form{Action: "repair-key", Target: "managed-device-access", Nonce: s.issue("repair-key", "managed-device-access", v.CSRF), Title: "Repair managed device credentials", Note: "Verifies an existing saved credential and repairs the console/shared copies. No native password or account is changed, and unresolved operation guards are retained. Useful when a missing key file prevents the console from starting."})
	var observed struct {
		Apps []struct {
			ID      string `json:"id"`
			Running bool   `json:"running"`
		} `json:"backup_apps"`
	}
	if json.Unmarshal(raw, &observed) == nil {
		for _, app := range observed.Apps {
			if !safeID.MatchString(app.ID) {
				continue
			}
			target := "app-data/" + app.ID
			if app.Running {
				continue
			}
			for _, action := range []string{"backup", "restore"} {
				v.Forms = append(v.Forms, form{Action: action, Target: target, Nonce: s.issue(action, target, v.CSRF), Title: strings.Title(action) + " stopped app data: " + app.ID, Note: "The selected app must stay stopped. Includes up to 64 MiB / 10000 ordinary files and directories; links and special files are refused. Restore preserves the previous data directory and checks the exact app and device identity. Models are excluded."})
			}
		}
	}
	files, _ := filepath.Glob(filepath.Join(s.cfg.Store, "releases", "*", "release.json"))
	for _, backup := range v.Backups {
		v.Forms = append(v.Forms, form{Action: "remove-backup", Target: backup.ID, Nonce: s.issue("remove-backup", backup.ID, v.CSRF), Title: "Remove saved device backup " + backup.ID, Note: "Download it first if you want to keep it. Removes only the selected encrypted archive from this device; downloaded copies and app data are retained."})
	}
	for _, p := range files {
		raw, e := os.ReadFile(p)
		var rel Release
		if e == nil && json.Unmarshal(raw, &rel) == nil {
			v.Releases = append(v.Releases, rel)
			v.Forms = append(v.Forms, form{Action: "apply", Target: rel.SHA256, Nonce: s.issue("apply", rel.SHA256, v.CSRF), Title: "Install " + rel.Component + " " + rel.Version, Note: "Signed release. The previous configuration is saved and restored if health verification fails."})
			v.Forms = append(v.Forms, form{Action: "remove-release", Target: rel.SHA256, Nonce: s.issue("remove-release", rel.SHA256, v.CSRF), Title: "Remove staged package: " + rel.Component + " " + rel.Version, Note: "Removes only the uploaded package cache. Installed binaries and rollback configurations are retained."})
		}
	}
	v.Forms = append(v.Forms, form{Action: "stage", Target: "signed-release", Nonce: s.issue("stage", "signed-release", v.CSRF), Title: "Upload signed console or gateway release", Note: "Only packages signed by the publisher enrolled during native installation are accepted. Maximum 64 MiB."})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if s.busy {
		w.Header().Set("Refresh", "3; url=/maintenance/")
	}
	if e := maintenancePage.Execute(w, v); e != nil {
		return
	}
}
func (s *Server) action(w http.ResponseWriter, r *http.Request) {
	action, target := r.PostForm.Get("action"), r.PostForm.Get("target")
	if action == "password" {
		if e := s.auth.ChangePassword(r, r.PostForm.Get("current"), r.PostForm.Get("next")); e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		http.Redirect(w, r, "/maintenance/login", 303)
		return
	}
	if !s.auth.Reauthenticate(r, r.PostForm.Get("current")) {
		http.Error(w, "Maintenance password was not verified. Reload before trying again.", 401)
		return
	}
	s.mu.Lock()
	nonce := r.PostForm.Get("nonce")
	t, ok := s.tickets[nonce]
	delete(s.tickets, nonce)
	valid := ok && t.action == action && t.target == target && t.csrf == s.auth.CSRF(r) && time.Now().Before(t.expires) && r.PostForm.Get("confirmed") == target
	if !valid || s.busy {
		s.mu.Unlock()
		http.Error(w, "Confirmation expired, target changed, or maintenance is busy. Reload its current status.", 409)
		return
	}
	id := randomID()
	job := Job{ID: id, Action: action, Target: target, State: "working", Message: "Accepted once. Waiting for device verification.", Started: time.Now().UTC().Format(time.RFC3339)}
	dir := filepath.Join(s.cfg.Store, "work", id)
	if e := os.MkdirAll(dir, 0700); e != nil {
		s.mu.Unlock()
		http.Error(w, "Private working directory unavailable", 503)
		return
	}
	var uploaded []byte
	var err error
	if action == "stage" || action == "restore" {
		f, _, e := r.FormFile("file")
		if e != nil {
			err = e
		} else {
			uploaded, err = io.ReadAll(io.LimitReader(f, MaxArtifact+129))
			f.Close()
			if len(uploaded) > MaxArtifact+128 {
				err = errors.New("file too large")
			}
		}
	}
	phrase := r.PostForm.Get("phrase")
	if (action == "backup" || action == "restore") && (len(phrase) < 16 || len(phrase) > 1024) {
		err = errors.New("Use a backup passphrase of 16–1024 bytes")
	}
	if err != nil {
		s.mu.Unlock()
		http.Error(w, "A valid file and passphrase are required where shown; reload the form.", 400)
		return
	}
	if len(s.jobs) >= 100 {
		s.jobs = s.jobs[:99]
	}
	s.jobs = append([]Job{job}, s.jobs...)
	s.busy = true
	if e := s.save(); e != nil {
		s.busy = false
		s.mu.Unlock()
		http.Error(w, "Could not save operation intent. Nothing was started.", 503)
		return
	}
	s.mu.Unlock()
	go s.execute(id, action, target, phrase, uploaded)
	http.Redirect(w, r, "/maintenance/", 303)
}
func (s *Server) execute(id, action, target, phrase string, uploaded []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	dir := filepath.Join(s.cfg.Store, "work", id)
	message := "Verified completion"
	var err error
	switch action {
	case "stage":
		var rel Release
		var binary []byte
		rel, binary, err = VerifyRelease(uploaded, s.cfg.PublisherKey)
		if err == nil {
			err = s.spaceFor(len(binary))
		}
		if err == nil {
			release := filepath.Join(s.cfg.Store, "releases", rel.SHA256)
			err = os.MkdirAll(release, 0700)
			if err == nil {
				err = os.WriteFile(filepath.Join(release, "binary"), binary, 0700)
			}
			if err == nil {
				b, _ := json.Marshal(rel)
				err = os.WriteFile(filepath.Join(release, "release.json"), b, 0600)
			}
			message = "Verified publisher signature, manifest checksum and ARM64 executable. Review the release before installing."
		}
	case "backup":
		var raw []byte
		raw, err = s.run(ctx, "snapshot", target, id)
		if err == nil {
			var sealed []byte
			sealed, err = SealBackup(raw, phrase)
			if err == nil {
				err = s.spaceFor(len(sealed))
			}
			if err == nil {
				err = adminauth.ReplacePrivate(filepath.Join(dir, "backup.pcbackup"), sealed)
				if err == nil {
					b, _ := json.Marshal(SavedBackup{id, target, time.Now().UTC().Format(time.RFC3339), int64(len(sealed))})
					err = adminauth.ReplacePrivate(filepath.Join(dir, "backup.json"), b)
					if err != nil {
						os.Remove(filepath.Join(dir, "backup.pcbackup"))
					}
				}
			}
			message = "Encrypted backup ready. Save it and its passphrase separately."
		}
		os.Remove(filepath.Join(dir, "snapshot.plain"))
	case "restore":
		var raw []byte
		raw, err = OpenBackup(uploaded, phrase)
		if err == nil {
			_, err = s.run(context.WithValue(ctx, restoreDataKey{}, raw), "restore", target, id)
		}
		os.Remove(filepath.Join(dir, "restore.plain"))
		message = "Configuration restored and console health verified. Console browsers must log in again."
		if strings.HasPrefix(target, "app-data/") {
			message = "App data restored. The app stays stopped, and its previous data directory was preserved."
		}
	case "remove-backup":
		known := false
		for _, j := range s.backups() {
			if j.ID == target {
				known = true
			}
		}
		if !known || len(target) != 32 || !safeID.MatchString(target) {
			err = operationRefused("The selected backup is not available")
		} else {
			err = os.Remove(filepath.Join(s.cfg.Store, "work", target, "backup.pcbackup"))
			if err == nil {
				_ = os.Remove(filepath.Join(s.cfg.Store, "work", target, "backup.json"))
				s.mu.Lock()
				for i := range s.jobs {
					if s.jobs[i].ID == target {
						s.jobs[i].State = "removed"
						s.jobs[i].Message = "The device copy was explicitly removed. Downloaded copies and app data are retained."
					}
				}
				s.mu.Unlock()
			}
		}
		message = "Selected encrypted device backup removed. Downloaded copies and app data are retained."
	case "remove-release":
		if len(target) != 64 || !regexp.MustCompile(`^[a-f0-9]+$`).MatchString(target) {
			err = operationRefused("Invalid staged release target")
		} else {
			dir := filepath.Join(s.cfg.Store, "releases", target)
			var rel Release
			b, e := os.ReadFile(filepath.Join(dir, "release.json"))
			if e != nil || json.Unmarshal(b, &rel) != nil || rel.SHA256 != target {
				err = operationRefused("The selected release is not available")
			} else {
				err = os.Remove(filepath.Join(dir, "binary"))
				if err == nil {
					err = os.Remove(filepath.Join(dir, "release.json"))
				}
				if err == nil {
					err = os.Remove(dir)
				}
			}
		}
		message = "Staged package removed. Installed binaries and rollback configurations are retained."
	case "apply", "rollback", "restart", "reconcile", "repair-key":
		var raw []byte
		raw, err = s.run(ctx, action, target, id)
		if err == nil {
			var result struct{ Message string }
			if json.Unmarshal(raw, &result) == nil && result.Message != "" {
				message = result.Message
			}
		}
	default:
		err = errors.New("unsupported action")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.jobs {
		if s.jobs[i].ID == id {
			s.jobs[i].State = "completed"
			s.jobs[i].Message = message
			if err != nil {
				s.jobs[i].State = "failed"
				s.jobs[i].Message = "The operation did not verify. Inspect current status; use the saved rollback if available. No command will be repeated automatically."
				var refused operationRefused
				if errors.As(err, &refused) {
					s.jobs[i].Message = refused.Error() + ". No command will be repeated automatically."
				}
			}
		}
	}
	s.busy = false
	if s.save() != nil {
		s.busy = true
	}
}
func (s *Server) diagnostics(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	raw, e := s.run(ctx, "status", "", "")
	if e != nil || !json.Valid(raw) {
		http.Error(w, "Diagnostics unavailable", 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="pocket-diagnostics.json"`)
	w.Write(raw)
}
func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if len(id) != 32 || !safeID.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	valid := false
	for _, j := range s.backups() {
		if j.ID == id {
			valid = true
		}
	}
	if !valid {
		http.NotFound(w, r)
		return
	}
	raw, e := adminauth.ReadPrivate(filepath.Join(s.cfg.Store, "work", id, "backup.pcbackup"))
	if e != nil { // Backups may exceed the small credential-reader limit.
		f, e := os.Open(filepath.Join(s.cfg.Store, "work", id, "backup.pcbackup"))
		if e != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		st, e := f.Stat()
		if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > MaxArtifact+128 {
			http.Error(w, "Backup unavailable", 503)
			return
		}
		raw, e = io.ReadAll(io.LimitReader(f, MaxArtifact+129))
		if e != nil {
			http.Error(w, "Backup unavailable", 503)
			return
		}
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="pocket-config-`+id+`.pcbackup"`)
	w.Write(raw)
}

var maintenancePage = template.Must(template.New("maintenance").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="color-scheme" content="light dark"><title>Maintenance · Pocket Console</title><link rel="stylesheet" href="/maintenance/static/css/maintenance.css"><script src="/maintenance/static/js/login.js" defer></script></head><body><main><header><a href="/">Pocket Console</a><button id="theme-toggle" type="button">Theme</button></header><p class="eyebrow">NATIVE MAINTENANCE</p><h1>Maintenance and recovery</h1><p>This page runs independently of the Docker console. Maintenance password changes apply only here. {{.Version}}</p><nav><a href="#health">Health</a> · <a href="#history">Activity</a> · <a href="#actions">Updates and recovery</a> · <a href="/maintenance/diagnostics">Export diagnostics</a></nav><section id="health"><h2>Device health</h2><pre>{{.Status}}</pre><a href="/maintenance/">Refresh status</a></section><section><h2>Saved backups</h2>{{range .Backups}}<p>{{.Scope}} · {{.Created}} · {{.Size}} bytes · <a href="/maintenance/backup/{{.ID}}">Download encrypted backup</a></p>{{else}}<p>No encrypted backups stored on this device.</p>{{end}}</section><section id="history"><h2>Activity</h2>{{if .Busy}}<p role="status">Maintenance is working. This page refreshes automatically. Your submitted command will not be repeated.</p>{{end}}{{range .Jobs}}<details {{if eq .State "working"}}open{{end}}><summary>{{.Action}} · {{.State}} · {{.Started}}</summary><p>{{.Message}}</p>{{if and (eq .Action "backup") (eq .State "completed")}}<a href="/maintenance/backup/{{.ID}}">Download encrypted backup</a>{{end}}</details>{{else}}<p>No maintenance operations yet.</p>{{end}}</section><section id="actions"><h2>Updates and recovery</h2>{{range .Forms}}<details><summary>{{.Title}}</summary><p>{{.Note}}</p><form method="post" action="/maintenance/action" {{if or (eq .Action "stage") (eq .Action "restore")}}enctype="multipart/form-data"{{end}}><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="nonce" value="{{.Nonce}}"><input type="hidden" name="action" value="{{.Action}}"><input type="hidden" name="target" value="{{.Target}}">{{if or (eq .Action "stage") (eq .Action "restore")}}<label>File<input type="file" name="file" required></label>{{end}}{{if or (eq .Action "backup") (eq .Action "restore")}}<label>Backup passphrase<input type="password" name="phrase" required minlength="16" maxlength="1024" autocomplete="off"></label>{{end}}<label>Maintenance password<input type="password" name="current" required autocomplete="current-password"></label><label>Type <strong>{{.Target}}</strong> to confirm<input name="confirmed" required autocomplete="off"></label><button type="submit" {{if $.Busy}}disabled{{end}}>{{.Title}}</button></form></details>{{end}}<details><summary>Change maintenance password</summary><p>This independent login starts with the console password copied during installation. Later console password changes do not update it.</p><form method="post" action="/maintenance/action"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="action" value="password"><label>Current maintenance password<input type="password" name="current" required autocomplete="current-password"></label><label>New maintenance password<input type="password" name="next" required minlength="16" maxlength="1024" autocomplete="new-password"></label><button type="submit">Change maintenance password</button></form></details></section><p>Console configuration backups exclude models and app databases. Separate app-data backup/restore controls appear when a managed app is stopped. They preserve secrets only inside an encrypted archive. Diagnostics contain selected health fields and maintenance outcomes; raw vendor logs and credentials are excluded. Owner SSH remains the emergency channel for physical, network or native-service failures.</p><form method="post" action="/maintenance/logout"><input type="hidden" name="csrf" value="{{.CSRF}}"><button>Sign out of maintenance</button></form></main></body></html>`))
