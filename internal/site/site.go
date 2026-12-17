// Package site holds owner-supplied, non-secret addresses. Never build a
// browser destination or bind address from an incoming Host header.
package site

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"regexp"
	"strings"
)

const Filename = "site.json"
const HostFile = "/data/backend/pocket-console/private/" + Filename

type Config struct {
	USB          string `json:"usb_address,omitempty"`
	Host         string `json:"hostname"`
	Address      string `json:"mesh_address"`
	Network      string `json:"mesh_network"`
	Guest        string `json:"guest_address,omitempty"`
	GuestNetwork string `json:"guest_network,omitempty"`
	Model        string `json:"memory_model,omitempty"`
}

var hostname = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
var model = regexp.MustCompile(`^[a-zA-Z0-9_.-]+(?:/[a-zA-Z0-9_.-]+)*$`)
var mesh = netip.MustParsePrefix("100.64.0.0/10")
var invalid = errors.New("invalid site configuration")

func validRange(ip, network string, tail bool) bool {
	a, err := netip.ParseAddr(ip)
	p, e := netip.ParsePrefix(network)
	if err != nil || e != nil || !a.Is4() || p.Masked() != p || !p.Contains(a) || p.Addr() == a || p.Bits() > 30 || !p.Contains(a.Next()) {
		return false
	}
	if tail {
		return mesh.Contains(a) && p.Bits() >= mesh.Bits()
	}
	return a.IsPrivate() && p.Bits() >= 16 &&
		!p.Overlaps(netip.MustParsePrefix("10.230.78.0/29")) &&
		!p.Overlaps(netip.MustParsePrefix("10.230.79.0/29"))
}
func (c Config) Validate() error {
	if c.USB != "" {
		ip, err := netip.ParseAddr(c.USB)
		if err != nil || !ip.Is4() || !ip.IsPrivate() || ip.As4()[3]%4 != 1 || c.Peer(c.USB, true) {
			return invalid
		}
	}
	if !hostname.MatchString(c.Host) || len(c.Host) > 253 || strings.HasSuffix(c.Host, ".localhost") || !validRange(c.Address, c.Network, true) {
		return invalid
	}
	if (c.Guest != "" || c.GuestNetwork != "") && !validRange(c.Guest, c.GuestNetwork, false) {
		return invalid
	}
	for _, part := range strings.Split(c.Model, "/") {
		if part == "." || part == ".." {
			return invalid
		}
	}
	if c.Model != "" && (!model.MatchString(c.Model) || len(c.Model) > 200) {
		return invalid
	}
	return nil
}
func Load(path string) (Config, error) {
	var c Config
	f, err := os.Open(path)
	if err != nil {
		return c, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(raw) > 4096 {
		return c, invalid
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF || c.Validate() != nil {
		return Config{}, invalid
	}
	return c, nil
}
func (c Config) Origin(port string) string {
	if c.Host == "" {
		return ""
	}
	if port != "" {
		port = ":" + port
	}
	return "https://" + c.Host + port
}
func (c Config) Peer(ip string, guest bool) bool {
	cidr := c.Network
	if guest {
		cidr = c.GuestNetwork
	}
	p, e := netip.ParsePrefix(cidr)
	a, err := netip.ParseAddr(ip)
	return e == nil && err == nil && p.Contains(a)
}
