package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"pocket-console/internal/bootgateway"
)

const directPort = "18443"

var physical = regexp.MustCompile(`^(wlan[0-9]+|eth[0-9]+|wl[a-z0-9]+|en[a-z0-9]+)$`)
var hostLabel = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,61}[a-z0-9]$`)
var tailRange = netip.MustParsePrefix("100.64.0.0/10")
var modes = map[string][]string{"local": {"lan", "usb"}, "all": {"lan", "usb", "mesh"}, "mesh": {"mesh"}, "ssh": {}, "lan": {"lan"}, "usb": {"usb"}, "lan-mesh": {"lan", "mesh"}, "usb-mesh": {"usb", "mesh"}}

type endpoint struct {
	Kind    string       `json:"kind"`
	Device  string       `json:"device"`
	URL     string       `json:"url"`
	Network netip.Prefix `json:"-"`
}

func classify(name string, p netip.Prefix) string {
	ip := p.Addr()
	if !ip.Is4() {
		return ""
	}
	if name == "tailscale0" || name == "owner-mesh0" {
		if tailRange.Contains(ip) {
			return "mesh"
		}
		return ""
	}
	if !ip.IsPrivate() || p.Bits() < 8 {
		return ""
	}
	if name == "usb0" || name == "usb1" {
		return "usb"
	}
	if physical.MatchString(name) {
		return "lan"
	}
	return ""
}
func discover(mode string) []endpoint {
	var found []endpoint
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			k := classify(i.Name, p)
			if !slices.Contains(modes[mode], k) {
				continue
			}
			found = append(found, endpoint{k, i.Name, "https://" + net.JoinHostPort(p.Addr().String(), directPort) + "/", p})
		}
	}
	slices.SortFunc(found, func(a, b endpoint) int { return strings.Compare(a.URL, b.URL) })
	return found
}
func (e endpoint) permits(remote string) bool {
	a, err := netip.ParseAddrPort(remote)
	if err != nil {
		return false
	}
	if e.Kind == "mesh" {
		return tailRange.Contains(a.Addr())
	}
	return a.Addr().IsPrivate() && e.Network.Contains(a.Addr())
}
func atomicFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".access-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err != nil {
		return err
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), path)
}
func identity(dir string, ends []endpoint, hostname string) (tls.Certificate, error) {
	path := filepath.Join(dir, "device.pem")
	var key *ecdsa.PrivateKey
	if b, err := os.ReadFile(path); err == nil {
		old, err := tls.X509KeyPair(b, b)
		if err != nil {
			return tls.Certificate{}, err
		}
		key, _ = old.PrivateKey.(*ecdsa.PrivateKey)
		leaf, err := x509.ParseCertificate(old.Certificate[0])
		if err != nil {
			return tls.Certificate{}, err
		}
		valid := time.Until(leaf.NotAfter) > 7*24*time.Hour && time.Now().After(leaf.NotBefore)
		for _, e := range ends {
			valid = valid && leaf.VerifyHostname(e.Network.Addr().String()) == nil
		}
		if hostname != "" {
			valid = valid && leaf.VerifyHostname(hostname) == nil
		}
		if valid {
			old.Leaf = leaf
			return old, nil
		}
	} else if !os.IsNotExist(err) {
		return tls.Certificate{}, err
	}
	if key == nil {
		var err error
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return tls.Certificate{}, err
		}
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
	if err != nil {
		return tls.Certificate{}, err
	}
	c := &x509.Certificate{SerialNumber: serial, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(365 * 24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if hostname != "" {
		c.DNSNames = []string{hostname}
	}
	for _, e := range ends {
		c.IPAddresses = append(c.IPAddresses, net.IP(e.Network.Addr().AsSlice()))
	}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, err
	}
	data := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})...)
	if err = atomicFile(path, data); err != nil {
		return tls.Certificate{}, err
	}
	return tls.X509KeyPair(data, data)
}

type accessManager struct {
	sync.Mutex
	dir, mode, name string
	handler         http.Handler
	active          map[endpoint]*http.Server
	cert, custom    *tls.Certificate
	failed          bool
}

func (m *accessManager) reconcile() {
	m.Lock()
	defer m.Unlock()
	ends := discover(m.mode)
	m.failed = false
	for e, s := range m.active {
		if !slices.Contains(ends, e) {
			delete(m.active, e)
			go s.Close()
		}
	}
	if len(ends) == 0 {
		return
	}
	cert, err := identity(m.dir, ends, m.name)
	if err != nil {
		m.failed = true
		return
	}
	m.cert = &cert
	for _, e := range ends {
		if m.active[e] != nil {
			continue
		}
		cfg := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
			var opt error
			err := c.Control(func(fd uintptr) {
				opt = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, e.Device)
			})
			if err != nil {
				return err
			}
			return opt
		}}
		ln, err := cfg.Listen(context.Background(), "tcp4", net.JoinHostPort(e.Network.Addr().String(), directPort))
		if err != nil {
			m.failed = true
			continue
		}
		srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 35 * time.Second, WriteTimeout: 75 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384, ErrorLog: log.New(io.Discard, "", 0)}
		srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			m.Lock()
			defer m.Unlock()
			if !e.permits(hello.Conn.RemoteAddr().String()) {
				return nil, errors.New("outside permitted network")
			}
			if m.custom != nil && hello.ServerName != "" && m.custom.Leaf.VerifyHostname(hello.ServerName) == nil {
				return m.custom, nil
			}
			return m.cert, nil
		}}
		srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			m.Lock()
			allowed := m.active[e] == srv && e.permits(r.RemoteAddr) && m.validHost(e, r.Host)
			m.Unlock()
			if !allowed {
				http.Error(w, "Network or host unavailable", 403)
				return
			}
			// Carry the actual ingress route through the loopback reverse proxy.
			r.Header.Set("X-Tiiny-Access", e.Kind)
			m.handler.ServeHTTP(w, r)
		})
		m.active[e] = srv
		go func() {
			_ = srv.ServeTLS(ln, "", "")
			m.Lock()
			defer m.Unlock()
			if m.active[e] == srv {
				delete(m.active, e)
			}
		}()
	}
}
func (m *accessManager) validHost(e endpoint, host string) bool {
	n, p, err := net.SplitHostPort(host)
	if err != nil || p != directPort || n == "" {
		return false
	}
	if n == e.Network.Addr().String() || e.Kind != "mesh" && strings.EqualFold(n, m.name) {
		return true
	}
	return m.custom != nil && slices.Contains(m.custom.Leaf.DNSNames, strings.ToLower(n))
}
func (m *accessManager) control(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		mode := r.URL.Query().Get("mode")
		if _, ok := modes[mode]; !ok {
			http.Error(w, "Invalid mode", 400)
			return
		}
		if err := atomicFile(filepath.Join(m.dir, "mode"), []byte(mode)); err != nil {
			http.Error(w, "Write failed", 500)
			return
		}
		m.Lock()
		m.mode = mode
		m.Unlock()
		m.reconcile()
	} else if r.Method != "GET" {
		http.Error(w, "Invalid method", 405)
		return
	}
	m.Lock()
	defer m.Unlock()
	rows := []endpoint{}
	for e := range m.active {
		rows = append(rows, e)
	}
	slices.SortFunc(rows, func(a, b endpoint) int { return strings.Compare(a.URL, b.URL) })
	var fp string
	if m.cert != nil {
		fp = fmt.Sprintf("%X", sha256.Sum256(m.cert.Certificate[0]))
	}
	var names []string
	if m.custom != nil {
		names = m.custom.Leaf.DNSNames
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"mode": m.mode, "addresses": rows, "hostname": m.name, "fingerprint": fp, "names": names, "failed": m.failed})
}
func startAccess(ctx context.Context, uid int, mode string, device bootgateway.Device, backend string) error {
	if uid <= 0 {
		return errors.New("invalid access owner")
	}
	dir, run := os.Getenv("STATE_DIRECTORY"), os.Getenv("RUNTIME_DIRECTORY")
	if !filepath.IsAbs(dir) || !filepath.IsAbs(run) {
		return errors.New("access directories unavailable")
	}
	if b, err := os.ReadFile(filepath.Join(dir, "mode")); err == nil {
		mode = string(b)
	} else if !os.IsNotExist(err) {
		return err
	}
	if _, ok := modes[mode]; !ok {
		return errors.New("invalid access mode")
	}
	name, _ := os.Hostname()
	name = strings.ToLower(strings.Split(name, ".")[0])
	if hostLabel.MatchString(name) && name != "localhost" {
		name += ".local"
	} else {
		name = ""
	}
	g, err := bootgateway.New(bootgateway.Config{Device: device, Backend: backend, Version: version, AllowedHost: func(string) bool { return true }})
	if err != nil {
		return err
	}
	m := &accessManager{dir: dir, name: name, mode: mode, handler: g, active: map[endpoint]*http.Server{}}
	if base := os.Getenv("CREDENTIALS_DIRECTORY"); base != "" {
		path := filepath.Join(base, "https.pem")
		pair, err := tls.LoadX509KeyPair(path, path)
		if err != nil {
			return err
		}
		pair.Leaf, err = x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return err
		}
		m.custom = &pair
	}
	path := filepath.Join(run, "control.sock")
	os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err = os.Chmod(path, 0666); err != nil {
		ln.Close()
		return err
	}
	control := &http.Server{ReadHeaderTimeout: 3 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 4096, Handler: http.HandlerFunc(m.control),
		ConnState: func(conn net.Conn, state http.ConnState) {
			if state != http.StateNew {
				return
			}
			raw, err := conn.(*net.UnixConn).SyscallConn()
			allowed := false
			if err == nil {
				err = raw.Control(func(fd uintptr) {
					cred, e := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
					allowed = e == nil && (cred.Uid == 0 || int(cred.Uid) == uid)
				})
			}
			if err != nil || !allowed {
				conn.Close()
			}
		}}
	go control.Serve(ln)
	m.reconcile()
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				control.Close()
				m.Lock()
				for _, s := range m.active {
					go s.Close()
				}
				m.Unlock()
				return
			case <-ticker.C:
				m.reconcile()
			}
		}
	}()
	return nil
}
