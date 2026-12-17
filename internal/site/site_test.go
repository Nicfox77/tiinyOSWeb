package site

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSite(t *testing.T) {
	c := Config{"172.22.4.1", "box.example.org", "100.86.0.8", "100.86.0.0/16", "10.0.1.1", "10.0.1.0/24", "provider/model"}
	if c.Validate() != nil || !c.Peer("100.86.4.1", false) || c.Peer("100.87.0.1", false) || c.Peer("10.0.1.5", false) || !c.Peer("10.0.1.5", true) || c.Origin("9444") != "https://box.example.org:9444" {
		t.Fatal(c)
	}
	for _, edit := range []func(*Config){
		func(c *Config) { c.USB = "0.0.0.0" }, func(c *Config) { c.USB = "10.0.1.1" }, func(c *Config) { c.Model = "../model" },
		func(c *Config) { c.Address = "100.86.255.255" },
		func(c *Config) { c.Guest = "10.230.78.1"; c.GuestNetwork = "10.230.78.0/24" },
		func(c *Config) { c.Host = "example.org; script-src *" }, func(c *Config) { c.Network = "0.0.0.0/0" }, func(c *Config) { c.Address = "8.8.8.8" }, func(c *Config) { c.GuestNetwork = "" }, func(c *Config) { c.Host = "owner@box.example.org" }, func(c *Config) { c.Model = "x\ny" },
	} {
		bad := c
		edit(&bad)
		if bad.Validate() == nil {
			t.Fatal(bad)
		}
	}
	path := filepath.Join(t.TempDir(), "site.json")
	for _, bad := range []string{`{}`, `{"hostname":"box.example.org","mesh_address":"100.86.0.8","mesh_network":"100.86.0.0/16","unexpected":true}`} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Fatal("accepted invalid site")
		}
	}
}
