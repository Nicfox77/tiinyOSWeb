package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"pocket-console/internal/adminauth"
	"pocket-console/internal/devicectl"
	"pocket-console/internal/modellane"
)

func keyProvider(path string) func() (string, error) {
	return func() (string, error) {
		raw, e := adminauth.ReadPrivate(path)
		if e != nil {
			return "", e
		}
		key := strings.TrimSpace(string(raw))
		if key == "" || len(key) > 4096 || strings.ContainsAny(key, "\r\n") {
			return "", errors.New("Invalid private device credential")
		}
		return key, nil
	}
}
func (m *consoleAdministration) persistDeviceKey(key string) error {
	if m.lane == nil {
		return errors.New("Verified shared credential handover is not configured")
	}
	if e := adminauth.ReplacePrivate(filepath.Join(m.private, "device-key"), []byte(key+"\n")); e != nil {
		return e
	}
	return modellane.Save(filepath.Join(m.lane.Dir, "device-credential.json"), map[string]string{"key": key})
}
func (m *consoleAdministration) changeDevicePassword(ctx context.Context, job administrationJob, rCurrent, rPassword string) error {
	if m.lane == nil {
		return errors.New("Verified credential handover is required before changing device passwords")
	}
	if m.apps != nil {
		if !m.apps.mu.TryLock() {
			return &devicectl.Error{Kind: devicectl.KindInvalid, Message: "An app operation is running"}
		}
		defer m.apps.mu.Unlock()
	}
	release, e := m.lane.Acquire(ctx, job.ID)
	if e != nil {
		return errors.New("Device control is busy or unresolved")
	}
	defer release()
	if e = m.lane.Save(modellane.Record{ID: job.ID, Action: "device-password", Model: "account"}); e != nil {
		return e
	}
	_, e = m.api.ChangePassword(ctx, rCurrent, rPassword, devicectl.ConfirmPasswordChange())
	if e != nil {
		var de *devicectl.Error
		if errors.As(e, &de) && (de.Kind == devicectl.KindInvalid || de.Kind == devicectl.KindAPI || (de.Status >= 400 && de.Status < 500)) {
			_ = m.lane.Clear(job.ID)
		}
		return e
	}
	key, e := m.api.Authenticate(ctx, rPassword)
	if e != nil {
		return errors.New("The password change was accepted, but re-pairing is not verified. Use Verify a working password; no password change will be repeated")
	}
	if e = m.persistDeviceKey(key); e != nil {
		return errors.New("The new device credential could not be handed to every controller. Use Verify a working password to finish re-pairing")
	}
	return m.lane.Clear(job.ID)
}
func (m *consoleAdministration) verifyAndRepairPassword(ctx context.Context, password string) error {
	m.mu.Lock()
	owner := ""
	for _, j := range m.jobs {
		if (j.Action == "device-password" || j.Action == "device-repair") && j.State == "working" {
			m.mu.Unlock()
			return errors.New("A password operation is still running")
		}
		if (j.Action == "device-password" || j.Action == "device-repair") && j.State == "unknown" {
			owner = j.ID
			break
		}
	}
	m.mu.Unlock()
	if owner == "" {
		return m.api.CheckPassword(ctx, password)
	}
	if m.lane == nil {
		return errors.New("Shared credential handover is unavailable")
	}
	if m.apps != nil {
		if !m.apps.mu.TryLock() {
			return errors.New("An app operation is running")
		}
		defer m.apps.mu.Unlock()
	}
	// Never clear a model operation's guard while repairing account credentials.
	if raw, e := os.ReadFile(filepath.Join(m.lane.Dir, "control.json")); e == nil {
		var record modellane.Record
		if json.Unmarshal(raw, &record) != nil || record.ID != owner || (record.Action != "device-password" && record.Action != "device-repair") {
			return errors.New("A different operation owns the shared lane")
		}
	}
	release, e := m.lane.Acquire(ctx, owner)
	if e != nil {
		return e
	}
	defer release()
	if e = m.lane.Save(modellane.Record{ID: owner, Action: "device-password", Model: "account"}); e != nil {
		return e
	}
	key, e := m.api.Authenticate(ctx, password)
	if e != nil {
		return errors.New("The device did not verify this password")
	}
	if e = m.persistDeviceKey(key); e != nil {
		return errors.New("The device credential handover is incomplete")
	}
	return m.lane.Clear(owner)
}

func (m *consoleAdministration) repairDeviceAccess(ctx context.Context, job administrationJob, password string) error {
	if m.lane == nil {
		return errors.New("Verified shared credential handover is unavailable")
	}
	if m.apps != nil {
		if !m.apps.mu.TryLock() {
			return &devicectl.Error{Kind: devicectl.KindInvalid, Message: "An app operation is running"}
		}
		defer m.apps.mu.Unlock()
	}
	release, e := m.lane.Acquire(ctx, job.ID)
	if e != nil {
		return e
	}
	defer release()
	if e = m.lane.Save(modellane.Record{ID: job.ID, Action: "device-repair", Model: "account"}); e != nil {
		return e
	}
	key, e := m.api.Authenticate(ctx, password)
	if e != nil {
		var de *devicectl.Error
		if errors.As(e, &de) && (de.Kind == devicectl.KindInvalid || de.Kind == devicectl.KindAPI || (de.Status >= 400 && de.Status < 500)) {
			_ = m.lane.Clear(job.ID)
			return &devicectl.Error{Kind: devicectl.KindAPI, Message: "Device authentication was refused"}
		}
		return errors.New("Device authentication was not confirmed. No password change was requested; verify a working password before another request")
	}
	if e = m.persistDeviceKey(key); e != nil {
		return errors.New("Device credential handover is incomplete. Use Verify a working password")
	}
	return m.lane.Clear(job.ID)
}
