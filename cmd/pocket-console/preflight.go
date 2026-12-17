package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"pocket-console/internal/devicectl"
	"pocket-console/internal/modelctl"
)

func supportedPreview(info *devicectl.DeviceInfo, state *devicectl.FirmwareStatus) bool {
	const reviewed = "0.1.62"
	return info != nil && strings.HasPrefix(info.DeviceModelName, "Tiiny ") && (info.TiinyOS == "" || info.TiinyOS == reviewed) &&
		state != nil && state.Reachable && state.V2 && state.State == devicectl.FirmwareStateIdle && state.JobID == "" &&
		state.CurrentVersion == reviewed && state.VerifiedInstalled == reviewed
}

// No pairing, refresh, model action or other mutation during eligibility checks.
func previewCheck(input io.Reader) error {
	raw, err := io.ReadAll(io.LimitReader(input, 4097))
	key := strings.TrimSpace(string(raw))
	if err != nil || len(raw) > 4096 || key == "" || strings.ContainsAny(key, "\r\n") {
		return errors.New("invalid key input")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if _, err := localManagement.resolve(ctx); err != nil || !localManagement.modern {
		return errors.New("modern Pocket management unavailable")
	}
	const base = "http://127.0.0.1:80"
	ctl, err := devicectl.New(devicectl.Config{BaseURL: base, Key: key, HTTPClient: managementHTTP(), Timeout: 4 * time.Second})
	if err != nil {
		return errors.New("invalid management configuration")
	}
	info, err := ctl.DeviceInfo(ctx)
	if err != nil {
		return errors.New("device identity unavailable")
	}
	fw, err := ctl.FirmwareStatus(ctx)
	if err != nil || !supportedPreview(info, fw) {
		return errors.New("requires verified idle firmware 0.1.62 and no current updater job")
	}
	api, err := modelctl.New(modelctl.Config{BaseURL: base, Key: key, HTTPClient: managementHTTP(), RequestTimeout: 5 * time.Second})
	if err != nil {
		return errors.New("model API unavailable")
	}
	if _, err = api.Installed(ctx); err != nil {
		return errors.New("cannot verify model access")
	}
	if _, err = api.Running(ctx); err != nil {
		return errors.New("cannot verify running state")
	}
	live, err := liveProvider("127.0.0.1", key, nil)
	if err != nil {
		return errors.New("dashboard configuration unavailable")
	}
	if _, err = live.Snapshot(ctx); err != nil {
		return errors.New("dashboard readings incomplete. Check device, storage and app services")
	}
	return nil
}
