package main

import (
	"bytes"
	"crypto/x509"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

func TestBoundNetworks(t *testing.T) {
	for _, c := range []struct{ name, cidr, kind string }{
		{"wlan0", "192.168.7.1/24", "lan"}, {"enp1s0", "10.50.1.1/16", "lan"}, {"usb0", "172.16.1.1/30", "usb"},
		{"owner-mesh0", "100.101.1.2/32", "mesh"}, {"tailscale0", "100.64.1.1/32", "mesh"},
		{"wlan0", "203.0.113.1/24", ""}, {"wlan0", "10.0.0.1/0", ""}, {"lo", "127.0.0.1/8", ""},
		{"docker0", "172.17.0.1/16", ""}, {"pocketbr0", "10.0.0.1/24", ""}, {"eth0", "100.64.1.1/32", ""},
		{"wlan0", "fd00::1/64", ""}, {"tailscale0", "192.168.0.1/32", ""},
	} {
		if k := classify(c.name, netip.MustParsePrefix(c.cidr)); k != c.kind {
			t.Errorf("%s %s classified %s", c.name, c.cidr, k)
		}
	}
	local := endpoint{Network: netip.MustParsePrefix("192.168.7.1/24"), Kind: "lan"}
	if !local.permits("192.168.7.50:1234") || local.permits("192.168.8.50:1234") || local.permits("203.0.113.11:1234") {
		t.Fatal("source policy")
	}
	m := accessManager{name: "pocket.local"}
	if !m.validHost(local, "pocket.local:18443") || m.validHost(local, "bad.invalid:18443") || m.validHost(local, "192.168.7.1:18430") {
		t.Fatal("host policy")
	}
}
func TestCertificateAndMode(t *testing.T) {
	dir := t.TempDir()
	rows := []endpoint{{Network: netip.MustParsePrefix("192.168.2.3/24")}}
	first, err := identity(dir, rows, "pocket.local")
	if err != nil {
		t.Fatal(err)
	}
	again, err := identity(dir, rows, "pocket.local")
	if err != nil || !bytes.Equal(first.Certificate[0], again.Certificate[0]) {
		t.Fatal("lost identity")
	}
	rows = append(rows, endpoint{Network: netip.MustParsePrefix("100.65.1.1/32")})
	renewed, err := identity(dir, rows, "pocket.local")
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(renewed.Certificate[0])
	if err != nil || leaf.VerifyHostname("100.65.1.1") != nil || leaf.VerifyHostname("pocket.local") != nil || leaf.VerifyHostname("192.168.2.3") != nil {
		t.Fatal("address rotation")
	}
	st, err := os.Stat(filepath.Join(dir, "device.pem"))
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("identity permissions")
	}
	m := accessManager{dir: dir, mode: "local"}
	for _, v := range []struct {
		value string
		code  int
	}{{"public", 400}, {"ssh", 200}, {"unknown", 400}} {
		w := httptest.NewRecorder()
		m.control(w, httptest.NewRequest("POST", "/?mode="+v.value, nil))
		if w.Code != v.code {
			t.Fatal(v.value, w.Code)
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "mode"))
	if err != nil || string(b) != "ssh" {
		t.Fatal("mode not saved")
	}
}
