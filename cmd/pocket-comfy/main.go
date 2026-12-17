// Private ComfyUI browser proxy and a separate, image-only Tiiny API relay.
package main

import (
	"crypto/tls"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"pocket-console/internal/site"
	"strings"
	"time"
)

const (
	certificate = "/var/lib/pocket-console-gateway/tls/current.pem"
	appIP       = "10.230.79.2"
)

var location site.Config
var quiet = log.New(io.Discard, "", 0)
var sessions = &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func signedIn(r *http.Request) bool {
	c, err := r.Cookie("pc-session")
	if err != nil {
		return false
	}
	q, _ := http.NewRequestWithContext(r.Context(), "GET", "http://127.0.0.1:8431/desktop/memory/session", nil)
	q.AddCookie(c)
	res, err := sessions.Do(q)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode == http.StatusNoContent
}

func forward(w http.ResponseWriter, r *http.Request, base, key string) {
	target, _ := url.Parse(base)
	p := httputil.ReverseProxy{ErrorLog: quiet, Rewrite: func(q *httputil.ProxyRequest) {
		q.SetURL(target)
		q.Out.Header = make(http.Header)
		for _, h := range []string{"Content-Type", "Accept", "Range", "Accept-Language", "Comfy-User", "User-Agent"} {
			if v := r.Header.Get(h); v != "" {
				q.Out.Header.Set(h, v)
			}
		}
		if key != "" {
			q.Out.Header.Set("Authorization", "Bearer "+key)
		} else if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			q.Out.Header.Set("Connection", "Upgrade")
			q.Out.Header.Set("Upgrade", "websocket")
			for _, h := range []string{"Sec-WebSocket-Key", "Sec-WebSocket-Version", "Sec-WebSocket-Protocol"} {
				if v := r.Header.Get(h); v != "" {
					q.Out.Header.Set(h, v)
				}
			}
		}
	}, ModifyResponse: func(res *http.Response) error {
		for h := range res.Header {
			if strings.HasPrefix(strings.ToLower(h), "access-control-") {
				res.Header.Del(h)
			}
		}
		for _, h := range []string{"Set-Cookie", "Clear-Site-Data", "Service-Worker-Allowed", "Refresh", "Alt-Svc"} {
			res.Header.Del(h)
		}
		res.Header.Set("Referrer-Policy", "no-referrer")
		res.Header.Set("Cache-Control", "private, no-store")
		res.Header.Set("Content-Security-Policy", "frame-ancestors 'none'; connect-src 'self' wss://"+location.Host+":9444"+" blob: data:; form-action 'self'; base-uri 'self'; object-src 'none'")
		if res.Header.Get("Location") != "" {
			loc, err := res.Location()
			if err != nil || strings.HasPrefix(loc.Path, "//") || key != "" {
				res.Header.Del("Location")
			} else {
				res.Header.Set("Location", loc.RequestURI())
			}
		}
		return nil
	}}
	p.ServeHTTP(w, r)
}
func browser(w http.ResponseWriter, r *http.Request) {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)

	if !location.Peer(ip, false) || r.Host != location.Host+":9444" || r.Header.Get("Sec-Fetch-Site") == "cross-site" || r.Header.Get("Service-Worker") != "" {
		http.Error(w, "Private endpoint", 403)
		return
	}
	if (r.Method != "GET" && r.Method != "HEAD" || r.Header.Get("Upgrade") != "") && r.Header.Get("Origin") != location.Origin("9444") {
		http.Error(w, "Invalid origin", 403)
		return
	}
	if !signedIn(r) {
		http.Error(w, "Sign in to TiinyOS before opening ComfyUI.", 401)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	forward(w, r, "http://"+appIP+":8188", "")
}

func relay(w http.ResponseWriter, r *http.Request) {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip != appIP || r.URL.RawQuery != "" || r.URL.RawPath != "" || r.Header.Get("Upgrade") != "" ||
		!(r.Method == "GET" && r.URL.Path == "/v1/models" || r.Method == "POST" && r.URL.Path == "/v1/image/generate" && r.Header.Get("Content-Type") == "application/json") {
		http.Error(w, "Image API only", 403)
		return
	}
	raw, err := os.ReadFile("/data/backend/pocket-console/private/open-webui.json")
	var cfg struct {
		Key string `json:"openai_api_key"`
	}
	if err != nil || json.Unmarshal(raw, &cfg) != nil || cfg.Key == "" {
		http.Error(w, "API unavailable", 503)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	forward(w, r, "http://127.0.0.1:8430", cfg.Key)
}

func main() {
	var err error
	location, err = site.Load(site.HostFile)
	if err != nil {
		log.Fatal("configure site.json before starting ComfyUI")
	}
	go func() {
		for {
			s := &http.Server{Addr: location.Address + ":9444", Handler: http.HandlerFunc(browser), ReadHeaderTimeout: 6 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 60 * time.Second, ErrorLog: quiet, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
				pair, err := tls.LoadX509KeyPair(certificate, certificate)
				return &pair, err
			}}}
			log.Print(s.ListenAndServeTLS("", ""))
			time.Sleep(10 * time.Second)
		}
	}()
	s := &http.Server{Addr: "10.230.79.1:8190", Handler: http.HandlerFunc(relay), ReadTimeout: 10 * time.Second, WriteTimeout: 11 * time.Minute, ErrorLog: quiet}
	log.Fatal(s.ListenAndServe())
}
