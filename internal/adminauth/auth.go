// Package adminauth protects the console with a locally provisioned password.
// No device bearer key is accepted by or returned to the browser.
package adminauth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const iterations = 600000
const sessionCookie = "pc-session"
const loginCookie = "pc-login"

type Credential struct {
	Version    int    `json:"version"`
	Salt       []byte `json:"salt"`
	Hash       []byte `json:"password_hash"`
	Iterations int    `json:"iterations"`
}

// Provision creates a new private credential file exclusively, so repeating
// setup cannot replace an existing admin password. The password is never saved.
func Provision(path string, password string) error {
	if len(password) < 16 || len(password) > 1024 {
		return errors.New("admin password must contain 16–1024 bytes")
	}
	salt := make([]byte, 32)
	if _, e := rand.Read(salt); e != nil {
		return e
	}
	hash, e := pbkdf2.Key(sha256.New, password, salt, iterations, 32)
	if e != nil {
		return e
	}
	dir := filepath.Dir(path)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	st, e := os.Stat(dir)
	if e != nil {
		return e
	}
	if st.Mode().Perm()&0077 != 0 {
		return errors.New("credential directory must be private (0700)")
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return errors.New("cannot create admin file; existing credentials are never overwritten")
	}
	defer f.Close()
	if e = json.NewEncoder(f).Encode(Credential{1, salt, hash, iterations}); e != nil {
		os.Remove(path)
		return e
	}
	return f.Sync()
}

// ReadPrivate rejects symlinks and files accessible to other users. Open first,
// then compare the file identity to avoid following a swapped symlink.
func ReadPrivate(path string) ([]byte, error) {
	return readPrivateLimit(path, 16384)
}

func readPrivateLimit(path string, limit int64) ([]byte, error) {
	before, e := os.Lstat(path)
	if e != nil {
		return nil, errors.New("private credential file unavailable")
	}
	if !before.Mode().IsRegular() || before.Mode().Perm()&0077 != 0 {
		return nil, errors.New("credential must be a regular private 0600 file")
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, errors.New("private credential file unavailable")
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !os.SameFile(before, st) || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		return nil, errors.New("credential file changed while opening")
	}
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil || int64(len(b)) > limit {
		return nil, errors.New("invalid credential file size")
	}
	return b, nil
}

type session struct {
	csrf    string
	expires time.Time
	created time.Time
	agent   string
}
type attempts struct {
	count int
	until time.Time
}
type Auth struct {
	base, cookiePrefix string
	maxBody            int64
	formLimits         map[string]int64
	credential         Credential
	path               string
	origins            map[string]bool
	hosts              map[string]bool
	secure             bool
	mu                 sync.Mutex
	sessions           map[string]session
	attempts           map[string]attempts
}

// New requires exact public origins. Forwarded headers are deliberately ignored.
// Plain HTTP must be explicitly scoped to the owner's USB link or an SSH tunnel.
func New(path string, origins []string) (*Auth, error) {
	raw, e := ReadPrivate(path)
	if e != nil {
		return nil, e
	}
	var c Credential
	if json.Unmarshal(raw, &c) != nil || c.Version != 1 || len(c.Salt) != 32 || len(c.Hash) != 32 || c.Iterations != iterations {
		return nil, errors.New("invalid admin password record")
	}
	a := &Auth{credential: c, path: path, origins: map[string]bool{}, hosts: map[string]bool{}, secure: true, sessions: map[string]session{}, attempts: map[string]attempts{}}
	for _, origin := range origins {
		u, e := url.Parse(origin)
		if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
			return nil, errors.New("public origin must be an exact http(s) origin without a path")
		}
		a.origins[origin] = true
		a.hosts[u.Host] = true
		if u.Scheme != "https" {
			a.secure = false
		}
	}
	if len(a.origins) == 0 {
		return nil, errors.New("at least one public origin is required")
	}
	return a, nil
}
func token() string {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		panic("secure randomness unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
func digest(s string) string {
	v := sha256.Sum256([]byte(s))
	return base64.RawURLEncoding.EncodeToString(v[:])
}
func equal(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
func (a *Auth) setCookie(w http.ResponseWriter, name, value string, age int) {
	path := a.base
	if path == "" {
		path = "/"
	}
	http.SetCookie(w, &http.Cookie{Name: a.cookiePrefix + name, Value: value, Path: path, MaxAge: age, HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteStrictMode})
}

// Scoped creates a separate recovery login, cookie namespace and upload budget.
// Call before serving; the caller strips base from incoming URL paths.
func (a *Auth) Scoped(base string, maxBody int64) {
	a.base = base
	a.cookiePrefix = "maintenance-"
	a.maxBody = maxBody
}

// FormLimit grants an authenticated multipart budget to one exact route.
// Configure before serving. Other routes retain their smaller default budget.
func (a *Auth) FormLimit(path string, size int64) {
	if a.formLimits == nil {
		a.formLimits = map[string]int64{}
	}
	a.formLimits[path] = size
}
func (a *Auth) cookie(r *http.Request, name string) (*http.Cookie, error) {
	return r.Cookie(a.cookiePrefix + name)
}
func (a *Auth) lookup(r *http.Request) (session, bool) {
	c, e := a.cookie(r, sessionCookie)
	if e != nil {
		return session{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[digest(c.Value)]
	if ok && time.Now().Before(s.expires) {
		return s, true
	}
	delete(a.sessions, digest(c.Value))
	return session{}, false
}

// CSRF returns a token bound to the current authenticated session.
func (a *Auth) CSRF(r *http.Request) string { s, _ := a.lookup(r); return s.csrf }
func (a *Auth) permitLogin(r *http.Request) bool {
	host, _, e := net.SplitHostPort(r.RemoteAddr)
	if e != nil {
		host = r.RemoteAddr
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	for k, v := range a.attempts {
		if now.After(v.until) {
			delete(a.attempts, k)
		}
	}
	for _, key := range []string{"global", "ip:" + host} {
		v := a.attempts[key]
		limit := 5
		if key == "global" {
			limit = 30
		}
		if v.count >= limit && now.Before(v.until) {
			return false
		}
	}
	if len(a.attempts) > 1024 {
		return false
	}
	for _, key := range []string{"global", "ip:" + host} {
		v := a.attempts[key]
		if now.After(v.until) {
			v = attempts{until: now.Add(time.Minute)}
		}
		v.count++
		a.attempts[key] = v
	}
	return true
}

// Handler protects every UI route, including future additions, and enforces
// same-origin plus session-bound CSRF for every unsafe request.
func (a *Auth) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !a.hosts[r.Host] {
			http.Error(w, "unrecognized host", http.StatusForbidden)
			return
		}
		unsafe := r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS"
		largeForm := r.URL.Path != "/login" && (a.maxBody > 0 || a.formLimits[r.URL.Path] > 0)
		if unsafe && largeForm {
			if _, ok := a.lookup(r); !ok {
				http.Error(w, "login required", http.StatusUnauthorized)
				return
			}
		}
		if unsafe {
			origin := r.Header.Get("Origin")
			u, parseErr := url.Parse(origin)
			if !a.origins[origin] || parseErr != nil || u.Host != r.Host {
				http.Error(w, "same-origin request required", http.StatusForbidden)
				return
			}
			if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
				http.Error(w, "cross-origin request denied", http.StatusForbidden)
				return
			}
			limit := int64(24576)
			if a.maxBody > 0 && r.URL.Path != "/login" {
				limit = a.maxBody
			}
			if r.URL.Path != "/login" && a.formLimits[r.URL.Path] > 0 {
				limit = a.formLimits[r.URL.Path]
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			parseErr = nil
			if largeForm && strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;") {
				memory := int64(1 << 20)
				if a.formLimits[r.URL.Path] > 0 {
					memory = limit
				}
				parseErr = r.ParseMultipartForm(memory)
			} else {
				parseErr = r.ParseForm()
			}
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
			if parseErr != nil {
				http.Error(w, "invalid form", http.StatusBadRequest)
				return
			}
		}
		if r.URL.Path == "/healthz" || strings.HasPrefix(r.URL.Path, "/static/") {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/login" {
			a.login(w, r)
			return
		}
		s, ok := a.lookup(r)
		if !ok {
			if unsafe {
				http.Error(w, "login required", http.StatusUnauthorized)
			} else {
				w.Header().Set("HX-Redirect", a.base+"/login")
				http.Redirect(w, r, a.base+"/login", http.StatusSeeOther)
			}
			return
		}
		if unsafe && !equal(s.csrf, r.PostForm.Get("csrf")) {
			http.Error(w, "invalid CSRF token", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/logout" && r.Method == "POST" {
			c, _ := a.cookie(r, sessionCookie)
			a.mu.Lock()
			delete(a.sessions, digest(c.Value))
			a.mu.Unlock()
			a.setCookie(w, sessionCookie, "", -1)
			http.Redirect(w, r, a.base+"/login", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}
func (a *Auth) login(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case "GET":
		t := token()
		a.setCookie(w, loginCookie, t, 600)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = loginPage.Execute(w, loginView{CSRF: t, Base: a.base})
	case "POST":
		c, e := a.cookie(r, loginCookie)
		if e != nil || len(c.Value) != 43 || !equal(c.Value, r.PostForm.Get("csrf")) {
			http.Error(w, "invalid login form; reload login", http.StatusForbidden)
			return
		}
		if !a.permitLogin(r) {
			w.Header().Set("Retry-After", "60")
			http.Error(w, "too many login attempts; try again in a minute", http.StatusTooManyRequests)
			return
		}
		password := r.PostForm.Get("password")
		if len(password) > 1024 {
			w.WriteHeader(http.StatusUnauthorized)
			_ = loginPage.Execute(w, loginView{Base: a.base, CSRF: c.Value, Error: "Invalid credentials. Use the administrator password for this login."})
			return
		}
		a.mu.Lock()
		credential := a.credential
		a.mu.Unlock()
		hash, e := pbkdf2.Key(sha256.New, password, credential.Salt, credential.Iterations, 32)
		if e != nil || subtle.ConstantTimeCompare(hash, credential.Hash) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			_ = loginPage.Execute(w, loginView{Base: a.base, CSRF: c.Value, Error: "Invalid credentials. Use the administrator password for this login."})
			return
		}
		t := token()
		now := time.Now()
		a.mu.Lock()
		if subtle.ConstantTimeCompare(credential.Hash, a.credential.Hash) != 1 {
			a.mu.Unlock()
			http.Error(w, "Credentials changed; log in again", 401)
			return
		}
		for k, s := range a.sessions {
			if now.After(s.expires) {
				delete(a.sessions, k)
			}
		}
		if len(a.sessions) >= 128 {
			a.mu.Unlock()
			http.Error(w, "session capacity reached", http.StatusServiceUnavailable)
			return
		}
		// A new login rotates any session presented by this browser.
		if old, e := a.cookie(r, sessionCookie); e == nil {
			delete(a.sessions, digest(old.Value))
		}
		a.sessions[digest(t)] = session{csrf: token(), expires: now.Add(8 * time.Hour), created: now, agent: boundedAgent(r.UserAgent())}
		a.mu.Unlock()
		a.setCookie(w, sessionCookie, t, 8*3600)
		a.setCookie(w, loginCookie, "", -1)
		http.Redirect(w, r, a.base+"/", http.StatusSeeOther)
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

//go:embed login.html
var loginFS embed.FS

type loginView struct{ CSRF, Error, Base string }

var loginPage = template.Must(template.New("login.html").ParseFS(loginFS, "login.html"))

// OriginList parses the comma-separated CLI option without accepting an empty origin.
func OriginList(raw string) ([]string, error) {
	var out []string
	for _, v := range strings.Split(raw, ",") {
		v = strings.TrimSpace(v)
		if v == "" {
			return nil, fmt.Errorf("empty public origin")
		}
		out = append(out, v)
	}
	return out, nil
}
