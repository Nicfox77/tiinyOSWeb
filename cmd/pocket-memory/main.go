// Pocket memory keeps the device credential out of Hindsight and its web UI.
package main

import (
	"crypto/subtle"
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

const private = "/data/backend/pocket-console/private/"

func proxy(w http.ResponseWriter, r *http.Request, base, auth string) {
	target, _ := url.Parse(base)
	p := httputil.ReverseProxy{Rewrite: func(q *httputil.ProxyRequest) {
		q.SetURL(target)
		q.Out.Header = make(http.Header)
		for _, k := range []string{"Accept", "Content-Type", "Rsc", "Next-Router-State-Tree", "Next-Url", "Next-Router-Prefetch", "Next-Action", "Accept-Language", "User-Agent"} {
			if v := r.Header.Get(k); v != "" {
				q.Out.Header.Set(k, v)
			}
		}
		if auth != "" {
			q.Out.Header.Set("Authorization", "Bearer "+auth)
		}
	}, ModifyResponse: filter, ErrorLog: log.New(io.Discard, "", 0)}
	p.ServeHTTP(w, r)
}
func filter(resp *http.Response) error {
	for k := range resp.Header {
		if strings.HasPrefix(strings.ToLower(k), "access-control-") {
			resp.Header.Del(k)
		}
	}
	for _, k := range []string{"Set-Cookie", "Clear-Site-Data", "X-Frame-Options", "Service-Worker-Allowed", "Refresh", "Alt-Svc"} {
		resp.Header.Del(k)
	}
	resp.Header.Set("Cache-Control", "private, no-store")
	resp.Header.Set("Referrer-Policy", "no-referrer")
	resp.Header.Set("Content-Security-Policy", "frame-ancestors "+location.Origin("")+"; connect-src 'self'; form-action 'self'; base-uri 'self'; object-src 'none'")
	if loc, err := resp.Location(); err == nil && resp.Header.Get("Location") != "" {
		resp.Header.Set("Location", loc.RequestURI())
	}
	return nil
}

func relay(w http.ResponseWriter, r *http.Request) {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	key, err := os.ReadFile("relay.key")
	if err != nil || ip != "10.230.78.2" || len(key) < 64 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+strings.TrimSpace(string(key)))) != 1 {
		http.Error(w, "Unauthorized", 401)
		return
	}
	if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	var body struct{ Model string }
	if err != nil || json.Unmarshal(raw, &body) != nil || body.Model != location.Model {
		http.Error(w, "Invalid model", 400)
		return
	}
	data, err := os.ReadFile(private + "open-webui.json")
	var config map[string]string
	if err != nil || json.Unmarshal(data, &config) != nil || config["openai_api_key"] == "" {
		http.Error(w, "Unavailable", 503)
		return
	}
	r.Body = io.NopCloser(strings.NewReader(string(raw)))
	proxy(w, r, "http://127.0.0.1:8430", config["openai_api_key"])
}

func server(addr string, handler http.HandlerFunc) *http.Server {
	return &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 6 * time.Second, ReadTimeout: 35 * time.Second, IdleTimeout: 40 * time.Second, WriteTimeout: 180 * time.Second, MaxHeaderBytes: 64 << 10}
}
func main() {
	var err error
	location, err = site.Load(site.HostFile)
	if err != nil || location.Model == "" {
		log.Fatal("configure site.json and memory_model before starting Hindsight")
	}
	startAccess()
	log.Fatal(server("10.230.78.1:18999", relay).ListenAndServe())
}
