package devicectl

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
)

// DeviceInfo reads the device's own information.
//
// This is a read: it changes nothing.
func (c *Client) DeviceInfo(ctx context.Context) (*DeviceInfo, error) {
	const op = "DeviceInfo"
	raw, err := c.do(ctx, request{
		op:     op,
		method: http.MethodGet,
		path:   pathDeviceInfo,
	})
	if err != nil {
		return nil, err
	}
	out := &DeviceInfo{}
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

// SystemStatus reads the device's resource usage.
//
// The answer is kept raw on purpose: the typed reading of this route lives in
// internal/device, which is the package the dashboard uses. This package only
// needs to pass the answer on, and it must not hold a second copy of a type
// that another lane owns.
//
// This is a read: it changes nothing.
func (c *Client) SystemStatus(ctx context.Context) (json.RawMessage, error) {
	const op = "SystemStatus"
	raw, err := c.do(ctx, request{
		op:     op,
		method: http.MethodGet,
		path:   pathSystemStatus,
	})
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}
