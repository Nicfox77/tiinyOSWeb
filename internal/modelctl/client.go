package modelctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const GatewayVirtualHost = "p8800.api.tiiny"

// Config selects exactly one preconfigured gateway route. There is no discovery,
// account authentication, transport fallback, environment or credential-file IO.
type Config struct {
	// BaseURL is required: an http(s) origin, e.g. http://127.0.0.1:8800.
	// Credentials, paths, queries and fragments are forbidden.
	BaseURL string
	// Direct selects the gateway port without a virtual Host header. Otherwise
	// requests use GatewayVirtualHost on the explicitly supplied origin.
	Direct      bool
	KeyProvider func() (string, error)
	Key         string
	// Secrets are additional in-memory strings to redact from typed results.
	// Device error text and raw responses are never returned at all.
	Secrets    []string
	Authorize  Authorizer
	Features   Features
	HTTPClient *http.Client
	// RequestTimeout defaults to 30s; MutationTimeout to 120s. OperationTimeout
	// defaults to 5m and bounds the whole action including lock wait/readiness.
	RequestTimeout   time.Duration
	MutationTimeout  time.Duration
	OperationTimeout time.Duration
	PollInterval     time.Duration // defaults to 1s
	MaxBodyBytes     int64         // defaults to 4 MiB
}

// Client is safe for concurrent use. Share one Client per physical device across
// all handlers; its lane serializes preflight, mutation and verification. This
// is an in-process lock, not coordination with other processes or device clients.
type Client struct {
	keyProvider func() (string, error)
	http        *http.Client
	base        string
	direct      bool
	key         string
	secrets     []string
	authorize   Authorizer
	features    Features

	requestTimeout   time.Duration
	mutationTimeout  time.Duration
	operationTimeout time.Duration
	pollInterval     time.Duration
	maxBody          int64

	lane    chan struct{}
	pending *pendingOperation // accessed only while holding lane
}

func (*Client) String() string   { return "modelctl.Client" }
func (*Client) GoString() string { return "modelctl.Client" }

// New validates configuration without making any requests. A missing Authorize
// permits explicit reads but denies every mutation before HTTP preflight.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return nil, failure(ErrInvalid)
	}
	if strings.ContainsAny(cfg.BaseURL, "?#") || u.RawPath != "" {
		return nil, failure(ErrInvalid)
	}
	if !validHeader(cfg.Key) || cfg.Key == "" {
		return nil, failure(ErrInvalid)
	}
	if cfg.RequestTimeout < 0 || cfg.MutationTimeout < 0 || cfg.OperationTimeout < 0 || cfg.PollInterval < 0 || cfg.MaxBodyBytes < 0 || cfg.MaxBodyBytes == math.MaxInt64 {
		return nil, failure(ErrInvalid)
	}
	if cfg.RequestTimeout == 0 {
		cfg.RequestTimeout = 30 * time.Second
	}
	if cfg.MutationTimeout == 0 {
		cfg.MutationTimeout = 120 * time.Second
	}
	if cfg.OperationTimeout == 0 {
		cfg.OperationTimeout = 5 * time.Minute
	}
	if cfg.PollInterval == 0 {
		cfg.PollInterval = time.Second
	}
	if cfg.MaxBodyBytes == 0 {
		cfg.MaxBodyBytes = 4 << 20
	}
	hc := &http.Client{}
	if cfg.HTTPClient != nil {
		*hc = *cfg.HTTPClient
	}
	// Redirects can both leak credentials and replay a mutation. Do not follow
	// any redirect, including same-origin 307/308, even on an injected client.
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	secrets := append([]string{cfg.Key}, cfg.Secrets...)
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	return &Client{http: hc, base: strings.TrimSuffix(cfg.BaseURL, "/"), direct: cfg.Direct,
		key: cfg.Key, keyProvider: cfg.KeyProvider, secrets: secrets, authorize: cfg.Authorize, features: cfg.Features,
		requestTimeout: cfg.RequestTimeout, mutationTimeout: cfg.MutationTimeout,
		operationTimeout: cfg.OperationTimeout, pollInterval: cfg.PollInterval,
		maxBody: cfg.MaxBodyBytes, lane: make(chan struct{}, 1)}, nil
}

func validHeader(s string) bool {
	for _, r := range s {
		if r < 0x20 || r > 0x7e {
			return false
		}
	}
	return true
}

func validID(id string) bool {
	if id == "" || len(id) > 1024 || !utf8.ValidString(id) || strings.TrimSpace(id) != id || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// modelPath matches urllib.parse.quote(safe="") exactly, including escaping
// slash, percent, plus, question mark and colon. PathEscape alone leaves some
// punctuation literal; QueryEscape alone encodes spaces as plus signs.
func modelPath(id, suffix string) string {
	segment := strings.ReplaceAll(url.QueryEscape(id), "+", "%20")
	segment = strings.ReplaceAll(segment, "%7E", "~")
	return "/api/v1/models/" + segment + suffix
}

func (c *Client) scrub(s string) string {
	if c.keyProvider != nil {
		if key, e := c.keyProvider(); e == nil && key != "" {
			s = strings.ReplaceAll(s, key, "[redacted]")
		}
	}
	for _, secret := range c.secrets {
		if secret == "" {
			continue
		}
		for _, variant := range []string{secret, url.QueryEscape(secret), url.PathEscape(secret)} {
			s = strings.ReplaceAll(s, variant, "[redacted]")
		}
	}
	return s
}

func contextCause(ctx context.Context, err error) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return context.DeadlineExceeded
	}
	return nil
}

func (c *Client) request(ctx context.Context, method, path string, out any) error {
	if ctx == nil {
		return failure(ErrInvalid)
	}
	mutation := method != http.MethodGet
	timeout := c.requestTimeout
	if mutation {
		timeout = c.mutationTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return &Error{Kind: ErrTransport, cause: err}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, nil)
	if err != nil {
		return failure(ErrInvalid)
	}
	if !c.direct {
		req.Host = GatewayVirtualHost
	}
	key := c.key
	if c.keyProvider != nil {
		var e error
		key, e = c.keyProvider()
		if e != nil || !validHeader(key) || key == "" {
			return failure(ErrUnauthorized)
		}
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return &Error{Kind: ErrTransport, Ambiguous: mutation, cause: contextCause(ctx, err)}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBody+1))
	if err != nil {
		return &Error{Kind: ErrTransport, Status: resp.StatusCode, Ambiguous: mutation, cause: contextCause(ctx, err)}
	}
	if int64(len(raw)) > c.maxBody {
		return &Error{Kind: ErrTooLarge, Status: resp.StatusCode, Ambiguous: mutation}
	}
	raw = bytes.TrimSpace(raw)
	// Recognize all reference error envelopes without ever exposing their text.
	var envelope struct {
		Code  int             `json:"code"`
		Error json.RawMessage `json:"error"`
	}
	decodeErr := json.Unmarshal(raw, &envelope)
	if len(raw) > 0 && raw[0] == '{' && decodeErr != nil {
		return &Error{Kind: ErrResponse, Status: resp.StatusCode, Ambiguous: mutation}
	}
	code, apiError := envelope.Code, envelope.Code != 0
	if len(envelope.Error) > 0 && string(envelope.Error) != "null" {
		apiError = true
		var nested struct {
			Code int `json:"code"`
		}
		if json.Unmarshal(envelope.Error, &nested) == nil && nested.Code != 0 {
			code = nested.Code
		}
	}
	if code == 150004 {
		return &Error{Kind: ErrBusy, Status: resp.StatusCode, Code: code}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &Error{Kind: ErrHTTP, Status: resp.StatusCode, Code: code,
			Ambiguous: mutation && (resp.StatusCode >= 500 || resp.StatusCode == 408)}
	}
	if apiError {
		return &Error{Kind: ErrAPI, Status: resp.StatusCode, Code: code}
	}
	if out == nil {
		// Empty successful mutation replies are acceptance only, never proof of
		// completion. Nonempty replies must be JSON objects, not HTML/scalars.
		if len(raw) == 0 {
			return nil
		}
		if decodeErr != nil || string(raw) == "null" {
			return &Error{Kind: ErrResponse, Status: resp.StatusCode, Ambiguous: mutation}
		}
		return nil
	}
	if json.Unmarshal(raw, out) != nil {
		return &Error{Kind: ErrResponse, Status: resp.StatusCode}
	}
	return nil
}
