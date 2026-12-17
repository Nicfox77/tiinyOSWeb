package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"pocket-console/internal/device"
	"strings"
	"sync"
	"syscall"
	"time"

	"pocket-console/internal/devicectl"
)

// Each console process starts after storage unlock. Pin the verified management
// plane for that process; never probe with a credential or replay an operation.
type managementTransport struct {
	transport http.RoundTripper
	mu        sync.Mutex
	endpoint  string
	modern    bool
}

var localManagement = &managementTransport{transport: &http.Transport{MaxIdleConnsPerHost: 16, IdleConnTimeout: 90 * time.Second}}

func managementHTTP() *http.Client {
	return &http.Client{Transport: localManagement, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (m *managementTransport) resolve(ctx context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.endpoint != "" {
		return m.endpoint, nil
	}
	for _, addr := range []string{"127.0.0.1:60000", "127.0.0.1:80"} {
		probe, cancel := context.WithTimeout(ctx, time.Second)
		req, _ := http.NewRequestWithContext(probe, http.MethodGet, "http://"+addr+"/api/v1/sys/device_info", nil)
		res, err := m.transport.RoundTrip(req)
		if err != nil {
			cancel()
			continue
		}
		var info struct {
			SKU      string `json:"sku_number"`
			Revision string `json:"device_model_version"`
			DNPU     string
			Storage  string
			Version  *string `json:"tiiny_os"`
			Model    string  `json:"device_model_name"`
		}
		raw, err := io.ReadAll(io.LimitReader(res.Body, 65537))
		res.Body.Close()
		cancel()
		if err == nil && len(raw) <= 65536 && res.StatusCode == 200 && json.Unmarshal(raw, &info) == nil && info.Model != "" {
			modern := info.Version == nil && strings.HasPrefix(info.Model, "Tiiny ") && info.SKU != "" && info.Revision != "" && info.DNPU != "" && info.Storage != ""
			if !modern && (info.Version == nil || devicectl.ValidateVersion(*info.Version) != nil) {
				continue
			}
			m.modern = modern
			m.endpoint = addr
			return addr, nil
		}
	}
	return "", errors.New("Tiiny management service unavailable")
}

func (m *managementTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "http" || r.URL.Host != "127.0.0.1:80" && r.URL.Host != "127.0.0.1" {
		return m.transport.RoundTrip(r)
	}
	addr, err := m.resolve(r.Context())
	if err != nil {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, err
	}
	req := r.Clone(r.Context())
	if req.Host == req.URL.Host {
		req.Host = addr
	}
	req.URL.Host = addr
	res, err := m.transport.RoundTrip(req)
	if err != nil || !m.modern || req.Method != "GET" || req.URL.Path != "/api/v1/sys/status" || res.StatusCode != 404 {
		return res, err
	}
	raw, err := localUsage("/proc/meminfo", "/data")
	if err != nil {
		return res, nil
	}
	res.Body.Close()
	return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(raw)), ContentLength: int64(len(raw)), Request: req}, nil
}

// Firmware 0.1.58 omits the custom device name and the status route.
func (r liveDeviceReader) DeviceInfo(ctx context.Context) (*device.DeviceInfo, error) {
	info, err := r.Client.DeviceInfo(ctx)
	if err == nil && info.DeviceName == "" && info.TiinyOS == "" && info.DeviceModelVersion != "" {
		info.DeviceName = info.DeviceModelName
	}
	return info, err
}

// Count reserved blocks as unavailable for managed downloads.
func localUsage(memfile, data string) ([]byte, error) {
	raw, err := os.ReadFile(memfile)
	if err != nil {
		return nil, err
	}
	var total, avail int64
	for _, line := range strings.Split(string(raw), "\n") {
		var key, unit string
		var value int64
		if n, _ := fmt.Sscan(line, &key, &value, &unit); n != 3 || unit != "kB" {
			continue
		}
		switch key {
		case "MemTotal:":
			total = value
		case "MemAvailable:":
			avail = value
		}
	}
	var fs syscall.Statfs_t
	if total <= 0 || avail <= 0 || avail > total || syscall.Statfs(data, &fs) != nil || fs.Blocks == 0 || fs.Bavail > fs.Blocks {
		return nil, errors.New("local resource usage unavailable")
	}
	return json.Marshal(map[string]map[string]int64{
		"memory": {"total_bytes": total * 1024, "used_bytes": (total - avail) * 1024},
		"disk":   {"total_bytes": int64(fs.Blocks) * int64(fs.Bsize), "used_bytes": int64(fs.Blocks-fs.Bavail) * int64(fs.Bsize)},
	})
}
