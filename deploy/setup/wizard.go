package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

//go:embed wizard.html
var wizardHTML string
var tour []byte

// Only resolve local service names. The owner chooses the trusted SSH alias.
func suggestions() []string {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	var names []string
	for _, name := range []string{"tiiny.local", "tiiny-pocket.local"} {
		if ips, err := net.DefaultResolver.LookupIPAddr(ctx, name); err == nil {
			for _, ip := range ips {
				if ip.IP.IsPrivate() || ip.IP.IsLinkLocalUnicast() {
					names = append(names, name)
					break
				}
			}
		}
	}
	return names
}

type assistant struct {
	origin, root string
	mu           sync.Mutex
	state        string
	launch       func([]string) error
}

func (a *assistant) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	if "http://"+r.Host != a.origin || !strings.HasPrefix(r.URL.Path, a.root) {
		http.NotFound(w, r)
		return
	}
	resource := strings.TrimPrefix(r.URL.Path, a.root)
	if r.Method == "GET" {
		switch resource {
		case "":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, wizardHTML)
		case "tour":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write(tour)
		case "status":
			a.mu.Lock()
			defer a.mu.Unlock()
			fmt.Fprint(w, a.state)
		case "discover":
			fmt.Fprint(w, strings.Join(suggestions(), "\n"))
		default:
			http.NotFound(w, r)
		}
		return
	}
	if r.Method != "POST" || resource != "start" || r.Header.Get("Origin") != a.origin || r.Header.Get("X-Setup") != "1" {
		http.Error(w, "Invalid request", 403)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	if r.ParseForm() != nil {
		http.Error(w, "Check the form", 400)
		return
	}
	action, host, path := r.PostForm.Get("action"), r.PostForm.Get("host"), r.PostForm.Get("path")
	args := []string{action, host, path}
	confirmation := action + " " + host + " " + path
	if action == "enable" || action == "integrate" {
		mode := r.PostForm.Get("access")
		if !accessMode(mode) {
			http.Error(w, "Choose a network access mode", 400)
			return
		}
		args = append(args, mode)
		confirmation += " " + mode
	}
	allowed := action == "install" || action == "check" || action == "run" || action == "connect"
	if action == "manage" || action == "uninstall" || action == "enable" || action == "integrate" || action == "disable" {
		allowed = r.PostForm.Get("confirm") == confirmation
	}
	if _, _, err := destination(host); err != nil || !folder.MatchString(path) || !allowed {
		http.Error(w, "Enter a trusted SSH alias or user@host[:port] and a private directory under /data.", 400)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state == "working" {
		http.Error(w, "A session is active. Check the terminal.", 409)
		return
	}
	a.state = "working"
	go func() {
		err := a.launch(args)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.state = "done"
		if err != nil {
			fmt.Fprintln(os.Stderr, "Setup stopped:", err)
			a.state = "failed"
		}
	}()
	w.WriteHeader(202)
}

func wizard() error {
	if err := run([]string{"verify"}); err != nil {
		return err
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer l.Close()
	var secret [24]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return err
	}
	a := &assistant{origin: "http://" + l.Addr().String(), root: fmt.Sprintf("/%x/", secret), launch: run}
	url := a.origin + a.root
	fmt.Println("Open setup in your browser:", url)
	fmt.Println("Keep this terminal open for SSH and password prompts. Ctrl+C stops setup.")
	if os.Getenv("TIINY_NO_BROWSER") != "1" {
		var cmd *exec.Cmd
		switch runtime.GOOS {
		case "darwin":
			cmd = exec.Command("open", url)
		case "windows":
			cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
		default:
			cmd = exec.Command("xdg-open", url)
		}
		if cmd.Start() == nil {
			go cmd.Wait()
		}
	}
	server := &http.Server{Handler: a, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	return server.Serve(l)
}
