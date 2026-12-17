package devicectl

import (
	"context"
	"encoding/json"
	"net/http"
	"net/mail"
	"strings"
)

// EmailAction follows the published account HTTP workflow. No code, password,
// authentication token or raw account response is returned to the caller.
func (c *Client) EmailAction(ctx context.Context, action, address, code, password string, confirm Confirmation) error {
	const op = "EmailAction"
	if err := checkConfirmation(op, actionEmail, action, confirm); err != nil {
		return err
	}
	parsed, e := mail.ParseAddress(address)
	if e != nil || parsed.Address != address || len(address) > 254 {
		return invalidError(op, "Enter an email address without a display name.")
	}
	update := strings.HasPrefix(action, "update-")
	method := "bind_email"
	if update {
		method = "change_mail"
	}
	c.rememberSecret(code)
	c.rememberSecret(password)
	call := func(path string, body any) error {
		_, err := c.do(ctx, request{op: op, method: http.MethodPost, path: "/api/v1/account/" + path, host: AccountVirtualHost, body: body, budget: c.mutationTimeout, mutating: true})
		return err
	}
	if update {
		if password == "" {
			return invalidError(op, "Enter the current device password.")
		}
		if err := call("auth", map[string]string{"password": password}); err != nil {
			return err
		}
	}
	if action == "send" || action == "update-send" {
		if !update {
			if err := call("check_mail_sign_up_status", map[string]string{"mail": address}); err != nil {
				return err
			}
		}
		return call("send_mail_code", map[string]string{"mail": address, "method": method})
	}
	if action != "bind" && action != "update-bind" {
		return invalidError(op, "Unknown email action.")
	}
	if len(code) < 4 || len(code) > 16 {
		return invalidError(op, "Enter the received verification code.")
	}
	if err := call("check_mail_code", map[string]string{"mail": address, "method": method, "code": code}); err != nil {
		return err
	}
	path := "bind_email"
	if update {
		path = "change_mail"
	}
	return call(path, map[string]string{"mail": address, "code": code})
}

const actionEmail = "email"

func ConfirmEmail(action string) Confirmation {
	return Confirmation{action: actionEmail, detail: action}
}

// CheckPassword verifies a working storage password without changing it.
func (c *Client) CheckPassword(ctx context.Context, password string) error {
	if password == "" {
		return invalidError("CheckPassword", "Enter the current device password.")
	}
	c.rememberSecret(password)
	raw, e := c.do(ctx, request{op: "CheckPassword", method: http.MethodPost, path: pathAccountCheck, host: AccountVirtualHost, body: map[string]string{"password": password}, budget: c.mutationTimeout, mutating: true})
	if e != nil {
		return e
	}
	var reply struct {
		Token string `json:"auth_token"`
	}
	if json.Unmarshal(raw, &reply) != nil || reply.Token == "" {
		return invalidError("CheckPassword", "The device did not verify the password.")
	}
	c.rememberSecret(reply.Token)
	return nil
}

// Authenticate returns a newly authenticated device key only to the private
// controller. It must be persisted privately, never included in a browser view.
func (c *Client) Authenticate(ctx context.Context, password string) (string, error) {
	if password == "" {
		return "", invalidError("Authenticate", "Enter the device password.")
	}
	c.rememberSecret(password)
	raw, e := c.do(ctx, request{op: "Authenticate", method: http.MethodPost, path: "/api/v1/account/auth", host: AccountVirtualHost, body: map[string]string{"password": password}, budget: c.mutationTimeout, mutating: true, skipAuth: true})
	if e != nil {
		return "", e
	}
	var reply struct {
		Key string `json:"auth_key"`
	}
	if json.Unmarshal(raw, &reply) != nil || len(reply.Key) < 16 || len(reply.Key) > 4096 || strings.ContainsAny(reply.Key, "\r\n") {
		return "", invalidError("Authenticate", "The device did not return a usable credential.")
	}
	c.rememberSecret(reply.Key)
	return reply.Key, nil
}
