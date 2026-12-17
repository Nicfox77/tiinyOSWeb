package devicectl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"unicode/utf8"
)

// The limits the device's Wi-Fi service holds its input to.
//
// The reference client checks the same two values before it sends anything, so
// that a bad network name or a bad password is refused here rather than
// arriving at the device as an opaque refusal.
const (
	// maxSSIDBytes is the longest network name the device accepts, counted
	// the way the reference counts it: in the bytes of its UTF-8 encoding.
	maxSSIDBytes = 32
	// maxPasswordRunes is the longest password the device accepts, counted
	// in characters.
	maxPasswordRunes = 128
)

// WiFiStatus reads the device's Wi-Fi status.
//
// This is a read: it changes nothing.
func (c *Client) WiFiStatus(ctx context.Context) (*WiFiStatus, error) {
	const op = "WiFiStatus"
	raw, err := c.do(ctx, request{
		op:     op,
		method: http.MethodGet,
		path:   pathWiFiStatus,
		host:   WiFiVirtualHost,
	})
	if err != nil {
		return nil, err
	}
	out := &WiFiStatus{}
	if err := json.Unmarshal(raw, out); err != nil {
		return nil, &Error{
			Op:      op,
			Kind:    KindDecode,
			Message: c.redact(truncateText(string(bytes.TrimSpace(raw)), 160)),
			Err:     err,
		}
	}
	return out, nil
}

// WiFiNetworks reads the networks the device can see.
//
// This is a read: it changes nothing.
func (c *Client) WiFiNetworks(ctx context.Context) ([]WiFiNetwork, error) {
	const op = "WiFiNetworks"
	raw, err := c.do(ctx, request{
		op:     op,
		method: http.MethodGet,
		path:   pathWiFiList,
		host:   WiFiVirtualHost,
		// A scan takes the device a while, so this read gets a budget of
		// its own rather than the short one a status read needs.
		budget: c.timeout,
	})
	if err != nil {
		return nil, err
	}
	var networks WiFiNetworks
	if err := json.Unmarshal(raw, &networks); err != nil {
		return nil, &Error{
			Op:      op,
			Kind:    KindDecode,
			Message: c.redact(truncateText(string(bytes.TrimSpace(raw)), 160)),
			Err:     err,
		}
	}
	return networks, nil
}

// ApplyWiFi changes the device's Wi-Fi configuration.
//
// The change is one of three: switching the radio on or off, joining a
// network, and leaving the network it is on.
//
// The caller has to confirm the change: see ConfirmWiFiChange. A confirmation
// for one action cannot be spent on another.
//
// The command is sent once, to one address, and is never repeated. A request
// that ran out of time comes back with OutcomeAmbiguous, because the device
// may still be switching; the caller settles the question by reading the
// Wi-Fi status again rather than by sending the command a second time.
func (c *Client) ApplyWiFi(ctx context.Context, req WiFiRequest) (*WiFiResult, error) {
	const op = "ApplyWiFi"

	if err := checkConfirmation(op, actionWiFiChange, req.Action.String(), req.Confirm); err != nil {
		return nil, err
	}

	endpoint := req.Action.endpoint()
	if endpoint == "" {
		return nil, invalidError(op, "the Wi-Fi action is not one the device serves")
	}

	body := map[string]any{}
	switch req.Action {
	case WiFiActionSwitch:
		if req.Enabled == nil {
			return nil, invalidError(op, "the new state of the radio was not given; enabled must be true or false")
		}
		body["enabled"] = *req.Enabled
	case WiFiActionConnect:
		if err := validateSSID(req.SSID); err != nil {
			return nil, invalidError(op, err.Error())
		}
		if err := validatePassword(req.Password); err != nil {
			return nil, invalidError(op, err.Error())
		}
		// The password is registered before it is sent, so that a device
		// error that quotes the request has it taken out of the message.
		c.rememberSecret(req.Password)
		body["wifi_name"] = req.SSID
		body["password"] = req.Password
	case WiFiActionDisconnect:
		if err := validateSSID(req.SSID); err != nil {
			return nil, invalidError(op, err.Error())
		}
		body["wifi_name"] = req.SSID
	}

	raw, err := c.do(ctx, request{
		op:       op,
		method:   http.MethodPost,
		path:     endpoint,
		host:     WiFiVirtualHost,
		body:     body,
		budget:   c.mutationTimeout,
		mutating: true,
	})
	if err != nil {
		var de *Error
		if errors.As(err, &de) && de.Ambiguous() {
			return &WiFiResult{
				Action:  req.Action,
				SSID:    req.SSID,
				Enabled: req.Enabled,
				Outcome: OutcomeAmbiguous,
				Message: "The request was sent but the device did not answer. It may " +
					"still be making the change; read the Wi-Fi status before trying again. " +
					"The command is not repeated.",
			}, err
		}
		return nil, err
	}

	result := &WiFiResult{
		Action:  req.Action,
		SSID:    req.SSID,
		Enabled: req.Enabled,
		Outcome: OutcomeConfirmed,
	}
	if message := c.deviceMessage(raw); message != "" {
		result.Message = message
	}
	return result, nil
}

// validateSSID checks a network name against the device's own rule.
//
// The name has to carry something, and it has to fit in the 32 bytes the
// device allows for it.
func validateSSID(ssid string) error {
	trimmed := trimmedSSID(ssid)
	if trimmed == "" {
		return errors.New("choose a valid Wi-Fi network")
	}
	if len([]byte(trimmed)) > maxSSIDBytes {
		return errors.New("choose a valid Wi-Fi network")
	}
	return nil
}

// validatePassword checks a Wi-Fi password against the device's own rule.
func validatePassword(password string) error {
	if utf8.RuneCountInString(password) > maxPasswordRunes {
		return errors.New("invalid Wi-Fi password")
	}
	return nil
}
