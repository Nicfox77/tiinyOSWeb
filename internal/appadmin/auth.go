package appadmin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// The device's account API hands out the device's own static admin key.
//
//	POST /api/v1/account/auth
//	Host: auth.api.tiiny
//	{"password": "<the device password>", "device_id": "<the device serial>"}
//
// The answer carries the key in its "auth_key" field, together with the
// account state:
//
//	{"status": "ok", "data_state": "unlocked", "auth_key": "<the key>"}
//
// A wrong password is answered with a status outside 2xx and an "error"
// field naming the reason.
const (
	// AuthVirtualHost addresses the device's account API.
	//
	// The account API lives behind its own virtual host on the management
	// port, the same way the app manager lives behind its own.
	AuthVirtualHost = "auth.api.tiiny"

	// AuthVirtualHostLocal is the account API under its local name.
	//
	// Two spellings have been recorded against the account API: the plain
	// one above, used by the reference client that obtains the key, and this
	// local one, used by the reference settings module for the other account
	// routes. The plain one is the default here, because it is the one the
	// key was obtained with; a caller on a firmware that wants the other
	// spelling can ask for it.
	AuthVirtualHostLocal = "auth.api.tiiny.local"

	// authPath is the account route that verifies the password.
	authPath = "/api/v1/account/auth"

	// DefaultAuthTimeout bounds one authentication call.
	DefaultAuthTimeout = 10 * time.Second

	// defaultAuthUserAgent identifies this client to the account API.
	defaultAuthUserAgent = "pocket-console-appadmin/1"
)

// AuthConfig describes the device's account API.
//
// The zero value is usable: every field has a default.
type AuthConfig struct {
	// BaseURL is the address of the account API. Defaults to
	// DefaultBaseURL.
	BaseURL string
	// VirtualHost is the Host header the account API is addressed with.
	// Defaults to AuthVirtualHost.
	VirtualHost string
	// Timeout bounds the call. Defaults to DefaultAuthTimeout.
	Timeout time.Duration
	// MaxBodyBytes caps the answer. Defaults to DefaultMaxBodyBytes.
	MaxBodyBytes int64
	// UserAgent is the User-Agent header value.
	UserAgent string
	// HTTPClient is the client used for the request. A nil value means a
	// fresh http.Client with no timeout of its own; the per-request context
	// is what bounds the call.
	HTTPClient *http.Client
}

// Authenticate asks the device for its own admin key.
//
// The device verifies the password against the device account and answers
// with the key that the rest of the device's API expects as a bearer token.
// The console uses that key for every call to the app manager.
//
// # The password
//
// The password is used once, in the request body, and is never logged, never
// stored and never put into an error message. The device's own answer can
// quote the request that produced it, so the password and the key are both
// taken out of any text that comes back before it reaches the caller.
//
// The password is never written to a file by this package, and the returned
// key is held in memory only.
//
// # What this helper does not do
//
// It does not store the key, and it does not collect the password from a
// browser. Both belong to a separate integration:
//
//   - The first-run browser login, which asks the owner for the device
//     password and passes it here.
//   - The secure persistence of the key afterwards, so that a later console
//     start does not ask again. The key has to land in a file only the owner
//     can read, or in the platform's own credential store.
//
// The seam for that integration is deliberately narrow: the caller supplies
// the password, gets the key back, and owns what happens to it next.
//
// # Errors
//
// A wrong password comes back as a status outside 2xx with the device's own
// reason. An unreachable device comes back as a transport error. Neither
// carries the password.
func Authenticate(ctx context.Context, cfg AuthConfig, deviceID, password string) (string, error) {
	const op = "Authenticate"

	serial, err := authDeviceID(deviceID)
	if err != nil {
		return "", err
	}
	if password == "" {
		return "", invalidError(op, "the device password is empty")
	}

	base, err := normalizeBaseURL(cfg.BaseURL)
	if err != nil {
		return "", err
	}
	virtualHost := strings.TrimSpace(cfg.VirtualHost)
	if virtualHost == "" {
		virtualHost = AuthVirtualHost
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = DefaultAuthTimeout
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody == 0 {
		maxBody = DefaultMaxBodyBytes
	}
	if maxBody < 0 {
		return "", errors.New("appadmin: AuthConfig.MaxBodyBytes cannot be negative")
	}
	if maxBody >= math.MaxInt64 {
		// The cap is read with a sentinel one byte over it, so a cap at the
		// top of the range would wrap the counter and read nothing at all.
		return "", errors.New("appadmin: AuthConfig.MaxBodyBytes is too large")
	}
	userAgent := strings.TrimSpace(cfg.UserAgent)
	if userAgent == "" {
		userAgent = defaultAuthUserAgent
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}

	if ctx == nil {
		ctx = context.Background()
	}
	actx := ctx
	cancel := func() {}
	if timeout > 0 {
		actx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()

	body, err := json.Marshal(map[string]string{
		"password":  password,
		"device_id": serial,
	})
	if err != nil {
		return "", &Error{Op: op, Kind: KindInvalid, Message: "the request could not be encoded", Err: err}
	}

	req, err := http.NewRequestWithContext(actx, http.MethodPost, base+authPath, bytes.NewReader(body))
	if err != nil {
		return "", &Error{Op: op, Kind: KindUnreachable, Message: "the request could not be built", Err: err}
	}
	req.Host = virtualHost
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	// The device reads the device identifier from the header as well as from
	// the body.
	req.Header.Set("x-device-id", serial)

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", authTransportError(op, ctx, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return "", &Error{Op: op, Kind: KindDecode, Message: "the response body could not be read", Err: err}
	}
	if int64(len(raw)) > maxBody {
		return "", &Error{
			Op:      op,
			Kind:    KindTooLarge,
			Status:  resp.StatusCode,
			Message: fmt.Sprintf("the device sent more than the %d byte limit", maxBody),
		}
	}

	// The answer is read before the status is judged, because a key can be
	// in the body whatever the status was, and it has to be taken out of
	// every message that comes back.
	var payload struct {
		AuthKey   string `json:"auth_key"`
		Status    string `json:"status"`
		DataState string `json:"data_state"`
		Error     string `json:"error"`
		Message   string `json:"message"`
	}
	decodeErr := error(nil)
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &payload); err != nil {
			decodeErr = err
		}
	}

	// The password and the key are both scrubbed out of any text that comes
	// back.
	//
	// The key is taken out of the raw body as well as out of the decoded
	// fields, so that an answer that is not JSON cannot carry it into a
	// message either.
	key := payload.AuthKey
	if key == "" {
		key = authKeyIn(raw)
	}
	scrub := func(text string) string {
		text = Redact(password, text)
		text = Redact(key, text)
		return scrubUUIDs(text)
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		message := authDetail(raw)
		if message == "" {
			message = http.StatusText(resp.StatusCode)
		}
		return "", &Error{
			Op:      op,
			Kind:    KindHTTP,
			Status:  resp.StatusCode,
			Message: scrub(message),
		}
	}

	if decodeErr != nil {
		return "", &Error{
			Op:      op,
			Kind:    KindDecode,
			Status:  resp.StatusCode,
			Message: scrub(truncateText(string(bytes.TrimSpace(raw)), 160)),
			Err:     decodeErr,
		}
	}

	if payload.Error != "" {
		return "", &Error{
			Op:      op,
			Kind:    KindAPI,
			Status:  resp.StatusCode,
			Message: scrub(payload.Error),
		}
	}
	if payload.AuthKey == "" {
		message := payload.Message
		if message == "" {
			message = "the device did not return an admin key"
		}
		return "", &Error{
			Op:      op,
			Kind:    KindAPI,
			Status:  resp.StatusCode,
			Message: scrub(message),
		}
	}
	return payload.AuthKey, nil
}

// uuidPattern finds a UUID.
//
// The device's key is a UUID, so a UUID-shaped token in the account API's own
// text is treated as a key and taken out. This is the last line of defence
// for a device that quotes a key back in a field this client does not model.
var uuidPattern = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// scrubUUIDs takes UUID-shaped tokens out of a text.
func scrubUUIDs(text string) string {
	return uuidPattern.ReplaceAllString(text, "[redacted]")
}

// authKeyIn finds a key in a body that is not JSON.
//
// The device's answer is JSON, so this only matters for a body that arrived
// damaged. It is a last line of defence: a key that is quoted back at the
// console must not reach an error message even then.
func authKeyIn(raw []byte) string {
	match := authKeyPattern.FindSubmatch(raw)
	if len(match) < 2 {
		return ""
	}
	return string(match[1])
}

// authKeyPattern finds the key field in a body.
var authKeyPattern = regexp.MustCompile(`"auth_key"\s*:\s*"([^"]{1,512})"`)

// authDeviceID checks the device identifier.
//
// The rule is looser than a service identifier: a device serial is whatever
// the vendor wrote on the box, and the recorded serials carry upper case
// letters. It only has to be a single line of printable text.
func authDeviceID(deviceID string) (string, error) {
	serial := strings.TrimSpace(deviceID)
	if serial == "" {
		return "", invalidError("Authenticate", "the device id is empty")
	}
	if len(serial) > 128 {
		return "", invalidError("Authenticate", "the device id is too long")
	}
	for _, r := range serial {
		if r < 0x20 || r == 0x7f {
			return "", invalidError("Authenticate", "the device id contains a control character")
		}
	}
	return serial, nil
}

// authDetail reads the device's own text out of an answer.
func authDetail(raw []byte) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	if trimmed[0] == '{' {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &fields); err == nil {
			for _, name := range []string{"error", "detail", "message", "msg"} {
				text, ok := fields[name]
				if !ok {
					continue
				}
				var value string
				if err := json.Unmarshal(text, &value); err == nil && value != "" {
					return truncateText(value, 300)
				}
			}
		}
	}
	return truncateText(string(trimmed), 300)
}

// authTransportError classifies a failure that happened before an answer
// arrived.
func authTransportError(op string, parent context.Context, err error) *Error {
	if parentErr := parent.Err(); parentErr != nil {
		if errors.Is(parentErr, context.Canceled) {
			return &Error{Op: op, Kind: KindCanceled, Message: "the request was canceled", Err: parentErr}
		}
		return &Error{Op: op, Kind: KindTimeout, Message: "the request deadline passed", Err: parentErr}
	}
	if errors.Is(err, context.Canceled) {
		return &Error{Op: op, Kind: KindCanceled, Message: "the request was canceled", Err: err}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &Error{Op: op, Kind: KindTimeout, Message: "the request ran out of time", Err: err}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &Error{Op: op, Kind: KindTimeout, Message: "the request ran out of time", Err: err}
	}
	return &Error{Op: op, Kind: KindUnreachable, Message: truncateText(err.Error(), 200), Err: err}
}
