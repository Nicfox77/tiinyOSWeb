package devicectl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// AccountInfo reads the device's account state.
//
// The device's answer to the account route carries its authentication key and
// token. The profile type in this package has no field for either of them, so
// they are dropped while the answer is decoded and never reach the caller.
//
// This is a read: it changes nothing.
func (c *Client) AccountInfo(ctx context.Context) (*AccountInfo, error) {
	profile, err := c.accountProfile(ctx)
	if err != nil {
		return nil, err
	}
	info := profile.info()
	return &info, nil
}

// accountProfile reads the device's own account profile.
//
// The answer carries the device's account tokens, and this type has no field
// for them.
func (c *Client) accountProfile(ctx context.Context) (*accountProfile, error) {
	const op = "AccountProfile"
	raw, err := c.do(ctx, request{
		op:     op,
		method: http.MethodPost,
		path:   pathAccountConnect,
		host:   AccountVirtualHost,
		body:   map[string]any{},
		// The account route reports the account's state with codes of its
		// own, so a code on it is information rather than a refusal.
		policy: envelopeAccount,
	})
	if err != nil {
		return nil, err
	}
	out := &accountProfile{}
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

// SetDisplayName changes the display name of the device's local account.
//
// The device's account profile carries an avatar and a region, and the
// device's account route refuses a profile update that leaves the avatar out.
// Both are read from the device and sent back unchanged, so that changing the
// name does not clear them.
//
// The caller has to confirm the change: see ConfirmDisplayName.
func (c *Client) SetDisplayName(ctx context.Context, name string, confirm Confirmation) (*AccountResult, error) {
	const op = "SetDisplayName"

	if err := checkConfirmation(op, actionDisplayName, "", confirm); err != nil {
		return nil, err
	}

	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len([]rune(trimmed)) > 64 {
		return nil, invalidError(op, "enter a display name of 1 to 64 characters")
	}

	profile, err := c.accountProfile(ctx)
	if err != nil {
		return nil, err
	}
	if profile.UserInfo.AvatarID == nil {
		return nil, &Error{
			Op:      op,
			Kind:    KindAPI,
			Message: "the current account profile is unavailable",
		}
	}

	body := map[string]any{
		"user_name": trimmed,
		"region":    profile.UserInfo.Region,
		"avatar_id": *profile.UserInfo.AvatarID,
	}
	if _, err := c.do(ctx, request{
		op:       op,
		method:   http.MethodPost,
		path:     pathAccountInfo,
		host:     AccountVirtualHost,
		body:     body,
		budget:   c.mutationTimeout,
		mutating: true,
	}); err != nil {
		return nil, err
	}

	return &AccountResult{
		Username: trimmed,
		Message:  "The display name was saved.",
	}, nil
}

// ChangePassword changes the device's password.
//
// The device checks the current password first and hands out a one-time token
// when it accepts it. The token is used once and never leaves this package:
// it is registered as a secret before it is sent back, so it cannot appear in
// an error message.
//
// The caller has to confirm the change: see ConfirmPasswordChange. The
// owner is told to store the new password before it is changed, because the
// device asks for it the next time it is unlocked.
func (c *Client) ChangePassword(ctx context.Context, currentPassword, newPassword string, confirm Confirmation) (*AccountResult, error) {
	const op = "ChangePassword"

	if err := checkConfirmation(op, actionPasswordChange, "", confirm); err != nil {
		return nil, err
	}
	if currentPassword == "" {
		return nil, invalidError(op, "enter the current device password")
	}
	if err := validateNewPassword(newPassword); err != nil {
		return nil, invalidError(op, err.Error())
	}

	// Both passwords are registered before anything is sent, so that a
	// device error that quotes the request has them taken out of it.
	c.rememberSecret(currentPassword)
	c.rememberSecret(newPassword)

	raw, err := c.do(ctx, request{
		op:     op,
		method: http.MethodPost,
		path:   pathAccountCheck,
		host:   AccountVirtualHost,
		body:   map[string]any{"password": currentPassword},
		budget: c.mutationTimeout,
		// The check carries a password, so it goes to one address only.
		mutating: true,
	})
	if err != nil {
		return nil, err
	}

	var checked struct {
		AuthToken string `json:"auth_token"`
	}
	if err := json.Unmarshal(raw, &checked); err != nil {
		return nil, &Error{
			Op:      op,
			Kind:    KindDecode,
			Message: c.redact(truncateText(string(bytes.TrimSpace(raw)), 160)),
			Err:     err,
		}
	}
	if checked.AuthToken == "" {
		return nil, &Error{
			Op:      op,
			Kind:    KindAPI,
			Message: "the device did not verify the current password",
		}
	}
	c.rememberSecret(checked.AuthToken)

	if _, err := c.do(ctx, request{
		op:       op,
		method:   http.MethodPost,
		path:     pathAccountChange,
		host:     AccountVirtualHost,
		body:     map[string]any{"auth_token": checked.AuthToken, "password": newPassword},
		budget:   c.mutationTimeout,
		mutating: true,
	}); err != nil {
		return nil, err
	}

	return &AccountResult{
		PasswordChanged: true,
		Message: "The device password was changed. Update the entry in your password " +
			"manager, and unlock the device with the new password if it asks for one.",
	}, nil
}

// validateNewPassword checks a new device password against the device's own
// rule.
//
// The rule is the one the reference client holds the device to: eight to
// twenty characters, with at least one letter and at least one number. The
// letters and the numbers have to be ASCII, because the device's own account
// service counts them that way.
func validateNewPassword(password string) error {
	const rule = "the new password must have 8 to 20 characters, including letters and numbers"
	if len([]rune(password)) < 8 || len([]rune(password)) > 20 {
		return errors.New(rule)
	}
	var hasLetter, hasDigit bool
	for _, r := range password {
		if r > 127 {
			continue
		}
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			hasLetter = true
		case r >= '0' && r <= '9':
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return errors.New(rule)
	}
	return nil
}
