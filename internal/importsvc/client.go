// Package importsvc calls only the provisioned private import bridge.
package importsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"pocket-console/internal/adminauth"
	"strings"
	"time"
)

type Client struct {
	endpoint, key string
	http          *http.Client
}

func FromFile(path string) (*Client, error) {
	raw, e := adminauth.ReadPrivate(path)
	if e != nil {
		return nil, e
	}
	var cfg struct {
		URL string `json:"url"`
		Key string `json:"key"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return nil, errors.New("invalid import configuration")
	}
	u, e := url.Parse(cfg.URL)
	if e != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Path != "" || u.RawQuery != "" || u.User != nil || u.Fragment != "" || len(cfg.Key) < 32 || strings.ContainsAny(cfg.Key, "\r\n") {
		return nil, errors.New("private loopback import configuration required")
	}
	return &Client{endpoint: strings.TrimRight(cfg.URL, "/") + "/api/console-imports", key: cfg.Key, http: &http.Client{Timeout: 65 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func (c *Client) request(ctx context.Context, action string, payload map[string]any) (json.RawMessage, error) {
	method := "GET"
	var body io.Reader
	if action != "" {
		method = "POST"
		raw, e := json.Marshal(map[string]any{"action": action, "payload": payload})
		if e != nil {
			return nil, errors.New("invalid import request")
		}
		body = bytes.NewReader(raw)
	}
	req, e := http.NewRequestWithContext(ctx, method, c.endpoint, body)
	if e != nil {
		return nil, errors.New("import service unavailable")
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Content-Type", "application/json")
	response, e := c.http.Do(req)
	if e != nil {
		return nil, errors.New("Import service did not answer. Observe current jobs before repeating an action")
	}
	defer response.Body.Close()
	data, e := io.ReadAll(io.LimitReader(response.Body, 16<<20+1))
	if e != nil || len(data) > 16<<20 || !json.Valid(data) {
		return nil, errors.New("invalid import service response")
	}
	if response.StatusCode != 200 {
		var failure struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(data, &failure)
		message := failure.Error.Message
		if message == "" || len(message) > 1000 {
			message = "Import service refused the request"
		}
		return nil, errors.New(strings.ReplaceAll(message, c.key, "[redacted]"))
	}
	return data, nil
}
func (c *Client) Snapshot(ctx context.Context) (json.RawMessage, error) {
	return c.request(ctx, "", nil)
}
func (c *Client) Call(ctx context.Context, action string, payload map[string]any) (json.RawMessage, error) {
	return c.request(ctx, action, payload)
}
