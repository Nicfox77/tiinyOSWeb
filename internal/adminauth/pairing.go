package adminauth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"pocket-console/internal/device"
)

// PairingPayload carries only a password verifier, never the login password.
// The bearer key is supplied in the Authorization header by the host helper.
type PairingPayload struct {
	Admin     Credential        `json:"admin"`
	OpenWebUI map[string]string `json:"open_webui,omitempty"`
}

func validCredential(c Credential) bool {
	return c.Version == 1 && len(c.Salt) == 32 && len(c.Hash) == 32 && c.Iterations == iterations
}

// PairUSB runs a one-shot provisioning endpoint on the device's actual USB
// address. Only its directly attached host may connect; a valid device bearer
// key is required. The receiver exits after atomically creating the private
// directory. No browser UI, URL parameter, compose environment, or log receives
// the key. The existing vendor API also uses HTTP on this trusted USB link.
func PairUSB(ctx context.Context, addr, directory, deviceHost string) error {
	httpClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	probe, e := device.New(device.Config{Host: deviceHost, HTTPClient: httpClient, Timeout: 5 * time.Second})
	if e != nil {
		return e
	}
	identity, e := probe.DeviceJSON(ctx)
	if e != nil {
		return errors.New("USB identity unavailable; pairing refused")
	}
	bind, _, e := net.SplitHostPort(addr)
	if e != nil {
		return errors.New("pairing requires an explicit USB address and port")
	}
	if identity.USB.Active != 1 || identity.USB.Interface != "usb0" || net.ParseIP(bind) == nil || bind != identity.USB.DeviceIP || net.ParseIP(identity.USB.HostIP) == nil {
		return errors.New("pairing must bind the active device USB address")
	}
	if _, e = os.Lstat(directory); e == nil {
		return errors.New("private directory already exists; pairing never overwrites it")
	} else if !os.IsNotExist(e) {
		return e
	}
	done := make(chan struct{})
	verify := func(ctx context.Context, key string) bool {
		client, e := device.New(device.Config{Host: deviceHost, Key: key, Timeout: 8 * time.Second, HTTPClient: httpClient})
		if e != nil {
			return false
		}
		apps, e := client.Apps(ctx)
		if e != nil {
			return false
		}
		for _, app := range apps {
			if app.ID == "pocket-console" {
				return true
			}
		}
		return false
	}
	handler := pairingHandler(directory, identity.USB.HostIP, verify, done)
	listener, e := net.Listen("tcp", addr)
	if e != nil {
		return e
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 10 * time.Second}
	errCh := make(chan error, 1)
	go func() { errCh <- server.Serve(listener) }()
	select {
	case <-ctx.Done():
		e = ctx.Err()
	case <-done:
		e = nil
	case e = <-errCh:
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdown)
	return e
}
func pairingHandler(directory, usbHost string, verify func(context.Context, string) bool, done chan struct{}) http.Handler {
	var once sync.Once
	var mu sync.Mutex
	lastAttempt := time.Time{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		remote, _, e := net.SplitHostPort(r.RemoteAddr)
		if e != nil || remote != usbHost {
			http.Error(w, "USB host required", 403)
			return
		}
		if r.URL.Path == "/healthz" && r.Method == "GET" {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"status":"awaiting_usb_provisioning"}`)
			return
		}
		if r.URL.Path != "/provision" || r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
			http.Error(w, "host provisioning tool required", 403)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if time.Since(lastAttempt) < 2*time.Second {
			http.Error(w, "retry later", 429)
			return
		}
		lastAttempt = time.Now()
		if _, e := os.Lstat(directory); !os.IsNotExist(e) {
			http.Error(w, "already provisioned", 409)
			return
		}
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") || len(auth) > 8192 || strings.TrimSpace(strings.TrimPrefix(auth, "Bearer ")) == "" {
			http.Error(w, "device authentication required", 401)
			return
		}
		key := strings.TrimPrefix(auth, "Bearer ")
		if !verify(r.Context(), key) {
			http.Error(w, "device authentication failed", 401)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		var payload PairingPayload
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if dec.Decode(&payload) != nil || !validCredential(payload.Admin) || dec.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid password verifier", 400)
			return
		}
		if payload.OpenWebUI != nil {
			if len(payload.OpenWebUI) != 2 || payload.OpenWebUI["openai_api_key"] == "" || payload.OpenWebUI["webui_secret_key"] == "" {
				http.Error(w, "invalid app credential record", 400)
				return
			}
			for _, value := range payload.OpenWebUI {
				if len(value) > 4096 || value == key {
					http.Error(w, "invalid app credential record", 400)
					return
				}
			}
		}
		if e = writePairBundle(directory, payload.Admin, key, payload.OpenWebUI); e != nil {
			http.Error(w, "private provisioning failed", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"provisioned"}`)
		once.Do(func() { close(done) })
	})
	return handler
}

func writePair(directory string, c Credential, key string) error {
	return writePairBundle(directory, c, key, nil)
}
func writePairBundle(directory string, c Credential, key string, app map[string]string) error {
	parent := filepath.Dir(directory)
	tmp, e := os.MkdirTemp(parent, ".pairing-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(tmp)
	files := map[string][]byte{"admin.json": nil, "device-key": []byte(key)}
	if app != nil {
		b, e := json.Marshal(app)
		if e != nil {
			return e
		}
		files["open-webui.json"] = b
	}
	for name, value := range files {
		if name == "admin.json" {
			value, e = json.Marshal(c)
			if e != nil {
				return e
			}
		}
		f, e := os.OpenFile(filepath.Join(tmp, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		_, e = f.Write(value)
		if e == nil {
			e = f.Sync()
		}
		ce := f.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return ce
		}
	}
	// A directory created concurrently is never replaced, even if empty.
	if _, e := os.Lstat(directory); !os.IsNotExist(e) {
		return errors.New("private directory already exists")
	}
	return os.Rename(tmp, directory)
}
