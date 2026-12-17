// Package bootgateway serves Pocket Console before and after storage unlock.
// The gateway has no filesystem state and runs without administrative privileges.
package bootgateway

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed assets/*
var assets embed.FS

var page = template.Must(template.ParseFS(assets, "assets/unlock.html"))

var errConsoleStarting = errors.New("console data services still starting")

type Config struct {
	MaintenanceBackend string
	InferenceBackend   string
	Device             Device
	Backend            string
	AllowedHost        func(string) bool
	Version            string
}

type attempt struct {
	count int
	until time.Time
}

type Gateway struct {
	maintenance http.Handler
	inference   http.Handler
	device      Device
	backend     *url.URL
	allowedHost func(string) bool
	version     string
	proxy       *httputil.ReverseProxy
	probe       *http.Client
	mu          sync.Mutex
	pending     bool
	attempts    map[string]attempt
}

func New(cfg Config) (*Gateway, error) {
	u, err := url.Parse(cfg.Backend)
	if err != nil || u.Scheme != "http" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || cfg.Device == nil || cfg.AllowedHost == nil {
		return nil, errors.New("device, HTTP backend origin and host policy required")
	}
	transport := &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 16, ResponseHeaderTimeout: 60 * time.Second}
	g := &Gateway{
		device: cfg.Device, backend: u, allowedHost: cfg.AllowedHost, version: cfg.Version,
		probe: &http.Client{Transport: transport, Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		attempts: map[string]attempt{},
	}
	if cfg.InferenceBackend != "" {
		handler, e := NewInferenceProxy(cfg.InferenceBackend)
		if e != nil {
			return nil, e
		}
		g.inference = handler
	}
	if cfg.MaintenanceBackend != "" {
		m, e := url.Parse(cfg.MaintenanceBackend)
		if e != nil || m.Scheme != "http" || m.Hostname() != "127.0.0.1" || m.Port() == "" || m.User != nil || m.Path != "" || m.RawQuery != "" || m.Fragment != "" {
			return nil, errors.New("maintenance requires a fixed loopback HTTP origin")
		}
		g.maintenance = &httputil.ReverseProxy{Transport: transport, Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(m)
			p.Out.Host = p.In.Host
			for _, h := range []string{"Forwarded", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Forwarded-For"} {
				p.Out.Header.Del(h)
			}
		}, ErrorLog: log.New(io.Discard, "", 0), ErrorHandler: func(w http.ResponseWriter, r *http.Request, e error) {
			http.Error(w, "The native maintenance service is unavailable. Owner SSH remains the recovery channel.", 503)
		}}
	}
	g.proxy = &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(u)
			p.Out.Host = u.Host
			if p.In.TLS == nil {
				p.Out.Header.Del("X-Tiiny-Access")
			}
			// External Host/Origin were checked before this translation. The
			// existing console continues to enforce its own sessions and CSRF.
			if p.In.Header.Get("Origin") != "" {
				p.Out.Header.Set("Origin", u.Scheme+"://"+u.Host)
			}
			p.Out.Header.Del("Forwarded")
			p.Out.Header.Del("X-Forwarded-Host")
			p.Out.Header.Del("X-Forwarded-Proto")
			p.Out.Header.Del("X-Forwarded-For")
		},
		ModifyResponse: func(res *http.Response) error {
			if res.Request.Header.Get("X-Tiiny-Access") != "" {
				cookies := res.Header.Values("Set-Cookie")
				res.Header.Del("Set-Cookie")
				for _, cookie := range cookies {
					res.Header.Add("Set-Cookie", cookie+"; Secure")
				}
			}
			if res.StatusCode == http.StatusServiceUnavailable && documentRequest(res.Request) {
				return errConsoleStarting
			}
			// The console uses relative redirects, but keep absolute redirects
			// on this browser origin too if a future release introduces them.
			if location := res.Header.Get("Location"); strings.HasPrefix(location, u.String()+"/") {
				res.Header.Set("Location", strings.TrimPrefix(location, u.String()))
			}
			return nil
		},
		ErrorLog: log.New(io.Discard, "", 0),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, errConsoleStarting) || documentRequest(r) {
				g.render(w, r, http.StatusServiceUnavailable)
				return
			}
			// A failed mutation is not redirected or replayed.
			http.Error(w, "The console is unavailable. Refresh its status before trying again.", http.StatusBadGateway)
		},
	}
	return g, nil
}

// LocalHostPolicy accepts local interface IPs and explicitly configured names,
// never arbitrary Host headers or client-supplied forwarded headers. Interface
// addresses are refreshed so DHCP and later tailnet interfaces can change.
func LocalHostPolicy(port string, names []string) func(string) bool {
	var mu sync.Mutex
	var expires time.Time
	var addresses map[string]bool
	explicit := map[string]bool{}
	for _, name := range names {
		explicit[strings.ToLower(name)] = true
	}
	return func(host string) bool {
		name, actualPort, err := net.SplitHostPort(host)
		if err != nil && (port == "443" || port == "80") && !strings.ContainsAny(host, ":[]") {
			name, actualPort, err = host, port, nil
		}
		if err != nil || actualPort != port {
			return false
		}
		name = strings.ToLower(name)
		if explicit[name] {
			return true
		}
		ip := net.ParseIP(name)
		if ip == nil || ip.IsUnspecified() || ip.IsMulticast() {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		if time.Now().After(expires) {
			addresses = map[string]bool{"127.0.0.1": true, "::1": true}
			if list, e := net.InterfaceAddrs(); e == nil {
				for _, address := range list {
					if value, _, e := net.ParseCIDR(address.String()); e == nil {
						addresses[value.String()] = true
					}
				}
			}
			expires = time.Now().Add(5 * time.Second)
		}
		return addresses[ip.String()]
	}
}

func sameOrigin(r *http.Request) bool {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return r.Header.Get("Origin") == scheme+"://"+r.Host &&
		(r.Header.Get("Sec-Fetch-Site") == "" || r.Header.Get("Sec-Fetch-Site") == "same-origin")
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if !g.allowedHost(r.Host) {
		http.Error(w, "unrecognized host", http.StatusForbidden)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/v1/") && g.inference != nil {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(401)
			w.Write([]byte(`{"error":{"message":"An API bearer key is required"}}`))
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		g.inference.ServeHTTP(w, r)
		return
	}
	unsafe := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
	if unsafe && !sameOrigin(r) {
		http.Error(w, "same-origin request required", http.StatusForbidden)
		return
	}
	if g.maintenance != nil && (r.URL.Path == "/maintenance" || strings.HasPrefix(r.URL.Path, "/maintenance/")) {
		g.maintenance.ServeHTTP(w, r)
		return
	}
	switch r.URL.Path {
	case "/unlock/healthz":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			method(w, "GET, HEAD")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": g.version})
		return
	case "/unlock/style.css", "/unlock/app.js":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			method(w, "GET, HEAD")
			return
		}
		name, mime := "assets/style.css", "text/css; charset=utf-8"
		if r.URL.Path == "/unlock/app.js" {
			name, mime = "assets/app.js", "text/javascript; charset=utf-8"
		}
		b, _ := assets.ReadFile(name)
		w.Header().Set("Content-Type", mime)
		if r.Method != http.MethodHead {
			_, _ = w.Write(b)
		}
		return
	case "/unlock":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			method(w, "GET, HEAD")
			return
		}
		g.render(w, r, http.StatusOK)
		return
	case "/unlock/state":
		if r.Method != http.MethodGet {
			method(w, "GET")
			return
		}
		s, err := g.state(r.Context())
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"storage": "unknown", "ready": false})
			return
		}
		cookie, _ := r.Cookie("pc-session")
		writeJSON(w, http.StatusOK, map[string]any{"storage": s, "ready": s == "unlocked" && g.backendReady(r.Context(), cookie)})
		return
	case "/unlock/submit":
		if r.Method != http.MethodPost {
			method(w, "POST")
			return
		}
		g.unlock(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/unlock/") {
		http.NotFound(w, r)
		return
	}
	state, err := g.state(r.Context())
	if err != nil || state != "unlocked" {
		if unsafe {
			writeJSON(w, http.StatusLocked, map[string]string{"error": "Storage is locked or unavailable. Open the console to check its status."})
		} else {
			g.render(w, r, http.StatusServiceUnavailable)
		}
		return
	}
	if !unsafe && !g.backendReady(r.Context(), nil) {
		g.render(w, r, http.StatusServiceUnavailable)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/speech/stream" {
		// The authenticated console stream has its own bounded generation
		// deadline. Preserve it across the outer native HTTPS proxy.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(220 * time.Second))
	}
	g.proxy.ServeHTTP(w, r)
}

func (g *Gateway) state(ctx context.Context) (string, error) {
	s, err := g.device.State(ctx)
	if err != nil {
		return "unknown", err
	}
	g.mu.Lock()
	if s.Storage == "unlocked" {
		g.pending = false
	} else if g.pending && s.Storage == "locked" {
		s.Storage = "pending"
	}
	g.mu.Unlock()
	return s.Storage, nil
}

func documentRequest(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html")
}

func (g *Gateway) backendReady(ctx context.Context, session *http.Cookie) bool {
	healthCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(healthCtx, http.MethodGet, g.backend.String()+"/healthz", nil)
	res, err := g.probe.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var health struct{ Status, Mode string }
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&health) != nil || health.Status != "ok" || health.Mode != "live" {
		return false
	}
	if session == nil {
		return true
	}
	// The listener can be healthy before the model/device services are ready.
	// While an authenticated browser is on the waiting page, verify that its
	// actual overview can render. No credential file or device key is needed.
	// Normal UI/asset requests do not trigger this additional probe.
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, g.backend.String()+"/", nil)
	req.AddCookie(session)
	res, err = g.probe.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode == http.StatusOK || (res.StatusCode == http.StatusSeeOther && res.Header.Get("Location") == "/login")
}

func (g *Gateway) render(w http.ResponseWriter, r *http.Request, status int) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		http.Error(w, "unlock page unavailable", http.StatusServiceUnavailable)
		return
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	http.SetCookie(w, &http.Cookie{Name: "pc-unlock", Value: token, Path: "/unlock", MaxAge: 600, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	if status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "2")
	}
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_ = page.Execute(w, struct{ CSRF string }{token})
	}
}

func (g *Gateway) allowAttempt(address string) bool {
	now := time.Now()
	for key, value := range g.attempts {
		if now.After(value.until) {
			delete(g.attempts, key)
		}
	}
	if len(g.attempts) >= 1024 {
		return false
	}
	for key, limit := range map[string]int{"global": 30, "ip:" + address: 5} {
		if g.attempts[key].count >= limit {
			return false
		}
	}
	for _, key := range []string{"global", "ip:" + address} {
		value := g.attempts[key]
		if value.until.IsZero() {
			value.until = now.Add(time.Minute)
		}
		value.count++
		g.attempts[key] = value
	}
	return true
}

func (g *Gateway) unlock(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if r.ParseForm() != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid unlock form."})
		return
	}
	cookie, err := r.Cookie("pc-unlock")
	csrf := r.PostForm.Get("csrf")
	if err != nil || len(csrf) != 43 || len(cookie.Value) != 43 || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(csrf)) != 1 {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Reload the unlock page and try again."})
		return
	}
	password := r.PostForm.Get("password")
	r.PostForm.Del("password")
	r.Form.Del("password")
	if password == "" || len(password) > 1024 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Enter the device password."})
		return
	}
	state, err := g.device.State(r.Context())
	if err != nil || state.DeviceID == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "The device is not ready. Check its status before trying again."})
		return
	}
	if state.Storage != "locked" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "An unlock is not needed. Check the device status."})
		return
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	g.mu.Lock()
	if g.pending {
		g.mu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{"error": "An unlock was already requested. Wait for its status; do not submit again."})
		return
	}
	if !g.allowAttempt(ip) {
		g.mu.Unlock()
		w.Header().Set("Retry-After", "60")
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many attempts. Wait a minute and try again."})
		return
	}
	g.pending = true
	g.mu.Unlock()
	err = g.device.Unlock(r.Context(), password, state.DeviceID)
	password = ""
	if errors.Is(err, ErrPassword) {
		g.mu.Lock()
		g.pending = false
		g.mu.Unlock()
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "The device did not accept that password."})
		return
	}
	if err != nil {
		// A timeout may follow successful delivery. Keep the guard until a
		// read confirms unlocked; never automatically replay a submission.
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "The unlock outcome is not confirmed. Waiting for device status; do not submit again."})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"storage": "unlocking"})
}

func method(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

func writeJSON(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}

// ListenPort also validates that an externally reachable service uses a
// nonprivileged port. Native root privileges are unnecessary for this gateway.
func ListenPort(address string) (string, error) {
	_, port, err := net.SplitHostPort(address)
	value, parseErr := strconv.Atoi(port)
	if err != nil || parseErr != nil || value < 1 || value > 65535 {
		return "", errors.New("listen address must use a port between 1 and 65535")
	}
	return port, nil
}
