// Package pocketops owns the fixed TiinyOS power and vendor app operations.
package pocketops

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

type Client struct {
	HTTP *http.Client
	Key  func() (string, error)
	Apps bool
}

const apps = "agent-services.api.tiiny"

var unavailable = errors.New("device operation unavailable or unconfirmed")
var identifier = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,79}$")

func (c *Client) request(ctx context.Context, host, path, method, body string) (io.ReadCloser, error) {
	key, e := c.Key()
	if e != nil || key == "" {
		return nil, unavailable
	}
	req, e := http.NewRequestWithContext(ctx, method, "http://127.0.0.1"+path, strings.NewReader(body))
	if e != nil {
		return nil, e
	}
	req.Host = host
	req.Header.Set("Authorization", "Bearer "+key)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if strings.HasSuffix(path, "/stream") {
		req.Header.Set("Accept", "text/event-stream")
	}
	h := *c.HTTP
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	r, e := h.Do(req)
	if e != nil {
		return nil, unavailable
	}
	if r.StatusCode < 200 || r.StatusCode >= 300 {
		r.Body.Close()
		return nil, unavailable
	}
	return r.Body, nil
}
func (c *Client) get(ctx context.Context, host, path string, out any) error {
	r, e := c.request(ctx, host, path, "GET", "")
	if e != nil {
		return e
	}
	defer r.Close()
	return json.NewDecoder(io.LimitReader(r, 8<<20)).Decode(out)
}
func (c *Client) Power(ctx context.Context) (bool, error) {
	var p struct {
		On     *bool `json:"ac_power"`
		Status string
	}
	if c.get(ctx, "api.tiiny", "/api/v1/sys/ac_power", &p) != nil || p.On == nil || p.Status != "" && p.Status != "ok" {
		return false, unavailable
	}
	return *p.On, nil
}
func (c *Client) SetPower(ctx context.Context, op string) error {
	path, body := "/api/v1/sys/", ""
	switch op {
	case "restart":
		path += "reboot"
	case "shutdown":
		path += "shutdown/"
	case "ac-on", "ac-off":
		path += "ac_power"
		body = `{"switch":0}`
		if op == "ac-on" {
			body = `{"switch":1}`
		}
	default:
		return unavailable
	}
	r, e := c.request(ctx, "api.tiiny", path, "POST", body)
	if e != nil {
		return e
	}
	defer r.Close()
	var out struct {
		Status  string
		Success *bool
	}
	if json.NewDecoder(io.LimitReader(r, 16384)).Decode(&out) != nil || out.Status != "ok" || out.Success != nil && !*out.Success {
		return unavailable
	}
	if body != "" {
		select {
		case <-ctx.Done():
			return unavailable
		case <-time.After(300 * time.Millisecond):
		}
		on, e := c.Power(ctx)
		if e != nil || on != (op == "ac-on") {
			return unavailable
		}
	}
	return nil
}

type App struct {
	ID, Name, Target, Version, Status, Service string
	Bytes                                      int64
	Actions                                    []string
}

func (c *Client) Catalog(ctx context.Context) ([]App, error) {
	var catalog struct {
		Rows []struct {
			ID        string `json:"app_id"`
			Name      string `json:"app_name"`
			Target    string `json:"runtime_platform"`
			Soon      bool   `json:"coming_soon"`
			Platforms []struct {
				Version string `json:"app_version"`
				Bytes   int64  `json:"app_size"`
			}
		} `json:"app"`
	}
	if c.get(ctx, apps, "/api/services/apps/metadata", &catalog) != nil || catalog.Rows == nil {
		return nil, unavailable
	}
	var services []struct {
		ID, Status string
		Cloud      string `json:"cloud_app_id"`
	}
	known := c.get(ctx, apps, "/api/services", &services) == nil && services != nil
	result := []App{}
	for _, row := range catalog.Rows {
		a := App{ID: row.ID, Name: row.Name, Target: row.Target, Status: "Computer required"}
		if len(row.Platforms) > 0 {
			a.Bytes = row.Platforms[0].Bytes
			a.Version = row.Platforms[0].Version
		}
		id, web := strings.CutPrefix(row.ID, "wa-")
		if row.Target == "Tiiny Pocket" {
			a.Status = "Unavailable"
			if c.Apps && known && web && identifier.MatchString(id) && !row.Soon && !protected(id) && a.Version != "" {
				a.Status = "Available"
				a.Actions = []string{"install"}
				for _, v := range services {
					if v.Cloud != id {
						if v.ID == id || v.ID == row.ID {
							a.Actions = nil
							a.Status = "Managed separately"
							break
						}
						continue
					}
					if a.Service != "" || !identifier.MatchString(v.ID) || protected(v.ID) {
						a.Actions = nil
						a.Status = "Check installed apps"
						break
					}
					a.Service = v.ID
					a.Status = v.Status
					a.Actions = nil
					switch v.Status {
					case "running":
						a.Actions = []string{"stop"}
					case "stopped", "downloaded":
						a.Actions = []string{"start"}
					}
				}
			}
		}
		result = append(result, a)
	}
	return result, nil
}
func protected(id string) bool {
	switch strings.TrimPrefix(id, "wa-") {
	case "pocket-console", "pocket-audio", "ainode-pocket", "ainode-local-models", "tailscale", "tiiny_model", "pocket-tiinyos-services", "pocket-comfyui":
		return true
	}
	return false
}

// Validate against fresh metadata and bind lifecycle actions to a single cloud installation.
func (c *Client) Vendor(ctx context.Context, op string, a App) error {
	id, ok := strings.CutPrefix(a.ID, "wa-")
	if !c.Apps || !ok || !identifier.MatchString(id) || protected(id) || a.Target != "Tiiny Pocket" {
		return unavailable
	}
	path, body := "/api/services/", ""
	if op == "install" && a.Service == "" {
		path += "download/stream"
		body = `{"app_id":"` + id + `"}`
	} else if identifier.MatchString(a.Service) && !protected(a.Service) {
		path += a.Service
		switch op {
		case "start":
			path += "/start/stream"
		case "stop":
			path += "/stop"
		default:
			return unavailable
		}
	} else {
		return unavailable
	}
	r, e := c.request(ctx, apps, path, "POST", body)
	if e != nil {
		return e
	}
	defer r.Close()
	if op == "stop" {
		return nil
	}
	return terminal(r, id)
}
func terminal(r io.Reader, id string) error {
	scan := bufio.NewScanner(io.LimitReader(r, 32<<20))
	event, data := "", ""
	for scan.Scan() {
		line := scan.Text()
		switch {
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(line[6:])
		case strings.HasPrefix(line, "data:"):
			data = strings.TrimSpace(line[5:])
		case line == "":
			var v struct {
				ID            string `json:"app_id"`
				Success       *bool
				Phase, Status string
			}
			if data != "" && (json.Unmarshal([]byte(data), &v) != nil || v.ID != "" && v.ID != id || v.Success != nil && !*v.Success) {
				return unavailable
			}
			switch event {
			case "error", "interrupted", "conflict", "pause", "paused":
				return unavailable
			case "done":
				if v.Status == "paused" || v.Phase == "paused" {
					return unavailable
				}
				return nil
			}
			event, data = "", ""
		}
	}
	return unavailable
}

func (c *Client) Idle(ctx context.Context) bool {
	var v struct {
		Running, Pending []string
		Instances        map[string][]struct {
			Model  string `json:"model_id"`
			Active *int   `json:"active_request_count"`
			Status string
		}
	}
	if c.get(ctx, "p8800.api.tiiny", "/api/v1/models/running", &v) != nil || v.Running == nil || v.Pending == nil || len(v.Pending) > 0 || v.Instances == nil {
		return false
	}
	// Current firmware groups instances by state. Require a positive idle
	// reading for every resident model and reject unfamiliar populated groups.
	seen := map[string]bool{}
	for state, all := range v.Instances {
		if state != "running" && len(all) > 0 {
			return false
		}
		for _, m := range all {
			if m.Model == "" || m.Active == nil || *m.Active != 0 || m.Status != "running" {
				return false
			}
			seen[m.Model] = true
		}
	}
	for _, id := range v.Running {
		if !seen[id] {
			return false
		}
	}
	return len(seen) == len(v.Running)
}
