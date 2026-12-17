package main

import (
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWizardBoundary(t *testing.T) {
	const origin = "http://127.0.0.1:21431"
	calls := make(chan []string, 1)
	finish := make(chan struct{})
	defer close(finish)
	a := &assistant{origin: origin, root: "/nonce/", launch: func(args []string) error { calls <- args; <-finish; return nil }}
	submit := func(url, source, body string) int {
		req := httptest.NewRequest("POST", url, strings.NewReader(body))
		req.Header.Set("Origin", source)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Setup", "1")
		rec := httptest.NewRecorder()
		a.ServeHTTP(rec, req)
		return rec.Code
	}
	url := origin + "/nonce/start"
	body := "action=check&host=owner@fixture&path=/data/owner"
	for _, v := range []struct {
		u, o, b string
		code    int
	}{
		{origin + "/start", origin, body, 404},
		{url, "https://example.invalid", body, 403},
		{"http://example.invalid/nonce/start", origin, body, 404},
		{url, origin, strings.Replace(body, "check", "uninstall", 1), 400},
		{url, origin, strings.Replace(body, "check", "manage", 1), 400},
		{url, origin, strings.Replace(body, "check", "manage", 1) + "&confirm=manage+other+/data/owner", 400},
		{url, origin, strings.Replace(body, "owner@fixture", "-Fconfig", 1), 400},
		{url, origin, body + "/../other", 400},
		{url, origin, body, 202},
		{url, origin, body, 409},
	} {
		if got := submit(v.u, v.o, v.b); got != v.code {
			t.Fatalf("got %d want %d", got, v.code)
		}
	}
	select {
	case args := <-calls:
		if strings.Join(args, " ") != "check owner@fixture /data/owner" {
			t.Fatal(args)
		}
	case <-time.After(time.Second):
		t.Fatal("launch timeout")
	}
}

func TestOwnerDestination(t *testing.T) {
	for _, bad := range []string{"host:0", "host:", "host:65536", "host:-F", "-F:22", "host:22:23", "host:00022", "host:22;id"} {
		if _, _, err := destination(bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	for _, good := range []string{"alias", "user@host", "user@192.0.2.1:3588"} {
		h, p, err := destination(good)
		if err != nil || h == "" || (good == "user@192.0.2.1:3588" && p != "3588") {
			t.Fatal(good)
		}
	}
}

func TestPocketDefaults(t *testing.T) {
	for input, want := range map[string]string{
		"172.16.122.81":    "tiiny@172.16.122.81:3588",
		"192.168.1.5:2200": "tiiny@192.168.1.5:2200",
		"owner@host:42":    "owner@host:42",
		"tiiny-pocket":     "tiiny-pocket",
	} {
		if got := pocketTarget(input); got != want {
			t.Fatalf("%q: got %q want %q", input, got, want)
		}
	}
	for addr, want := range map[string]bool{"172.16.122.82/30": true, "172.16.122.81/30": false, "172.16.122.82/24": false, "192.168.1.2/30": false} {
		ip, network, err := net.ParseCIDR(addr)
		if err != nil {
			t.Fatal(err)
		}
		network.IP = ip
		if usbLink(network) != want {
			t.Fatal(addr)
		}
	}
}

func TestEnrollmentInputs(t *testing.T) {
	for _, s := range []string{"-oProxyCommand=x", "localhost", "127.0.0.1", "::ffff:192.168.1.4", "user@172.16.122.81", "192.168.0.1:3588", "8.8.8.8"} {
		if enrollmentIP(s) {
			t.Fatalf("invalid enrollment address %q", s)
		}
	}
	if !enrollmentIP(usbHost) {
		t.Fatal("USB enrollment rejected")
	}
	h, p, err := destination(usbHost)
	if err != nil || h != "tiiny@172.16.122.81" || p != "3588" {
		t.Fatal(h, p, err)
	}
}
