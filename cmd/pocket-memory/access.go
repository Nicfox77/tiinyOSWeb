package main

import (
	"crypto/tls"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"pocket-console/internal/pocketmemory"
	"pocket-console/internal/site"
	"strings"
	"time"
)

var location site.Config

const cert = "/var/lib/pocket-console-gateway/tls/current.pem"

var sessions = &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func authorized(r *http.Request) bool {
	cookie, err := r.Cookie("pc-session")
	if err != nil {
		return false
	}
	req, _ := http.NewRequestWithContext(r.Context(), "GET", "http://127.0.0.1:8431/desktop/memory/session", nil)
	req.AddCookie(cookie)
	resp, err := sessions.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == 204
}

func agentRequest(r *http.Request) bool {
	if r.URL.RawQuery != "" || r.URL.RawPath != "" || r.Method != "POST" || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return false
	}
	switch r.URL.Path {
	case pocketmemory.Bank + "/memories", pocketmemory.Bank + "/memories/recall", pocketmemory.Bank + "/reflect":
		return true
	}
	return false
}

func access(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	onMesh := location.Peer(ip, false)
	if r.Host != location.Host+":9443" || (!onMesh && !location.Peer(ip, true)) {
		http.Error(w, "Private endpoint", 403)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/v1/") {
		cfg, err := pocketmemory.Load(private + pocketmemory.File)
		auth := r.Header.Get("Authorization")
		if err != nil || !strings.HasPrefix(auth, "Bearer ") || !cfg.Allows(strings.TrimPrefix(auth, "Bearer ")) {
			http.Error(w, "Unauthorized", 401)
			return
		}
		if !agentRequest(r) {
			http.Error(w, "Shared bank only", 403)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		proxy(w, r, pocketmemory.API, "")
		return
	}
	if !onMesh || !authorized(r) {
		http.Error(w, "Sign in to TiinyOS first", 401)
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("Origin") != location.Origin("9443") {
		http.Error(w, "Invalid origin", 403)
		return
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" || r.Header.Get("Service-Worker") != "" {
		http.Error(w, "Invalid source", 403)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 9<<20)
	proxy(w, r, "http://10.230.78.2:9999", "")
}

func serve(addr string) {
	for {
		s := server(addr+":9443", access)
		s.ErrorLog = log.New(io.Discard, "", 0)
		s.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			pair, e := tls.LoadX509KeyPair(cert, cert)
			return &pair, e
		}}
		log.Print(s.ListenAndServeTLS("", ""))
		time.Sleep(15 * time.Second)
	}
}
func startAccess() {
	if os.Getenv("POCKET_MEMORY_ACCESS") == "private" {
		go serve(location.Address)
		if location.Guest != "" {
			go serve(location.Guest)
		}
	}
}
