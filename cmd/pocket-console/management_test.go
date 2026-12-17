package main

import (
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

type managementProbe func(*http.Request) (*http.Response, error)

func (p managementProbe) RoundTrip(r *http.Request) (*http.Response, error) { return p(r) }
func TestManagementAddressSelection(t *testing.T) {
	for _, want := range []string{"127.0.0.1:60000", "127.0.0.1:80", ""} {
		t.Run(want, func(t *testing.T) {
			writes := 0
			transport := &managementTransport{transport: managementProbe(func(r *http.Request) (*http.Response, error) {
				if r.Method == "GET" {
					if r.Header.Get("Authorization") != "" || r.URL.Path != "/api/v1/sys/device_info" {
						t.Fatal("unsafe probe")
					}
					body := "{}"
					if r.URL.Host == want {
						body = `{"tiiny_os":"0.1.39","device_model_name":"Pocket"}`
						if want == "127.0.0.1:80" {
							body = `{"device_model_name":"Tiiny Pocket","device_model_version":"R31","sku_number":"test","dnpu":"test","storage":"test"}`
						}
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
				}
				writes++
				if r.URL.Host != want || r.Host != "hardware-upgrade.api.tiiny" || r.Header.Get("Authorization") != "Bearer test" {
					t.Fatal("incorrect routing")
				}
				return nil, errors.New("lost response")
			})}
			req, _ := http.NewRequest("POST", "http://127.0.0.1:80/api/v2/jobs", nil)
			req.Host = "hardware-upgrade.api.tiiny"
			req.Header.Set("Authorization", "Bearer test")
			if _, err := transport.RoundTrip(req); err == nil || (want != "" && writes != 1) || (want == "" && writes != 0) {
				t.Fatalf("writes=%d, err=%v", writes, err)
			}
		})
	}
}

func TestLocalUsage(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/meminfo"
	for _, tc := range []struct {
		input string
		valid bool
	}{
		{"MemTotal: 100 kB\nMemAvailable: 40 kB\n", true},
		{"MemTotal: 100 kB\n", false},
		{"MemTotal: 100 kB\nMemAvailable: 140 kB\n", false},
	} {
		if err := os.WriteFile(path, []byte(tc.input), 0600); err != nil {
			t.Fatal(err)
		}
		raw, err := localUsage(path, dir)
		if (err == nil) != tc.valid || tc.valid && !strings.Contains(string(raw), `"used_bytes":61440`) {
			t.Fatalf("usage %s: %v", raw, err)
		}
	}
}
