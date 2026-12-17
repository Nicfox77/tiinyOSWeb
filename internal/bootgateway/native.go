package bootgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"
)

// State deliberately omits account information and administrative credentials.
type State struct {
	Storage  string `json:"storage"`
	DeviceID string `json:"-"`
}

type Device interface {
	State(context.Context) (State, error)
	Unlock(context.Context, string, string) error
}

var (
	ErrPassword = errors.New("password refused")
	ErrUnknown  = errors.New("unlock outcome unknown")
)

// Native talks directly to authd. It needs neither nginx, Docker nor a key file.
// Redirects and HTTP proxies are disabled so a password stays on this connection.
type Native struct {
	base   string
	client *http.Client
}

func NewNative(base string) (*Native, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("auth URL must be an HTTP origin")
	}
	return &Native{base: base, client: &http.Client{
		Transport:     &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 4, ResponseHeaderTimeout: 25 * time.Second},
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (n *Native) call(ctx context.Context, path, host string, payload any, deviceID string) (int, []byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, ErrUnknown
	}
	defer clear(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.base+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, ErrUnknown
	}
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	if deviceID != "" {
		req.Header.Set("x-device-id", deviceID)
	}
	res, err := n.client.Do(req)
	if err != nil {
		return 0, nil, ErrUnknown
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil || len(raw) > 65536 {
		clear(raw)
		return res.StatusCode, nil, ErrUnknown
	}
	return res.StatusCode, raw, nil
}

func (n *Native) State(ctx context.Context) (State, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	code, raw, err := n.call(ctx, "/api/v1/connect", "auth.api.tiiny.local", struct{}{}, "")
	defer clear(raw)
	var data struct {
		Storage  string `json:"data_state"`
		DeviceID string `json:"device_id"`
	}
	if err != nil || code != http.StatusOK || json.Unmarshal(raw, &data) != nil || data.DeviceID == "" {
		return State{}, errors.New("device state unavailable")
	}
	switch data.Storage {
	case "locked", "unlocking", "unlocked":
		return State{Storage: data.Storage, DeviceID: data.DeviceID}, nil
	default:
		return State{}, errors.New("device state unrecognized")
	}
}

func (n *Native) Unlock(ctx context.Context, password, deviceID string) error {
	if password == "" || len(password) > 1024 || deviceID == "" {
		return ErrUnknown
	}
	code, raw, err := n.call(ctx, "/api/v1/account/auth", "auth.api.tiiny", map[string]string{
		"password": password, "device_id": deviceID,
	}, deviceID)
	defer clear(raw)
	if code == http.StatusForbidden || code == http.StatusUnauthorized {
		return ErrPassword
	}
	var answer struct {
		Key string `json:"auth_key"`
	}
	if err != nil || code != http.StatusOK || json.Unmarshal(raw, &answer) != nil || answer.Key == "" {
		return ErrUnknown
	}
	// The key is never returned to the gateway, browser, a file or a log.
	return nil
}
