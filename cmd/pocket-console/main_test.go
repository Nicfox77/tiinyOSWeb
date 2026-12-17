package main

import "testing"

func TestIsLoopback(t *testing.T) {
	cases := []struct {
		addr string
		want bool
	}{
		{"127.0.0.1:8787", true},
		{"127.0.0.1:0", true},
		{"localhost:8787", true},
		{"[::1]:8787", true},
		{"", false},
		{"0.0.0.0:8787", false},
		{"192.168.1.10:8787", false},
		{"tiiny-pocket.local:8787", false},
		// An address that cannot be parsed is treated as external, so the
		// command warns instead of staying quiet about an unknown bind.
		{"::1:8787", false},
	}
	for _, tc := range cases {
		if got := isLoopback(tc.addr); got != tc.want {
			t.Errorf("isLoopback(%q) = %v, want %v", tc.addr, got, tc.want)
		}
	}
}

func TestDefaultAddressIsLoopback(t *testing.T) {
	if !isLoopback(defaultAddr) {
		t.Errorf("the default address %q is not a loopback address", defaultAddr)
	}
}

func TestFailClosedConfiguration(t *testing.T) {
	for _, tc := range []struct{ mode, addr, origins string }{
		{"demo", "0.0.0.0:8431", ""},
		{"demo", ":8431", ""},
		{"other", "127.0.0.1:8431", ""},
		{"live", "0.0.0.0:8431", ""},
		{"live", "127.0.0.1:8431", ""},
	} {
		if _, _, e := configure(tc.mode, tc.addr, "127.0.0.1", "/missing-key", "/missing-admin", tc.origins); e == nil {
			t.Errorf("accepted unsafe configuration %+v", tc)
		}
	}
	if p, a, e := configure("demo", "127.0.0.1:8431", "", "", "", ""); e != nil || p == nil || a != nil {
		t.Fatal("explicit loopback demo unavailable", e)
	}
}
