package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"pocket-console/internal/adminauth"
	"pocket-console/internal/devicectl"
	"pocket-console/internal/webui"
	"slices"
	"strings"
	"time"
)

type firmwareIntent struct {
	Action, Version string
	JobID           string
	Started         time.Time
}

func (m *consoleSettings) Firmware(ctx context.Context) webui.FirmwareView {
	m.firmwareMu.Lock()
	defer m.firmwareMu.Unlock()
	out := m.firmwareView(ctx)
	for _, field := range []*string{&out.Installed, &out.Available, &out.Prepared, &out.State, &out.Step, &out.Notes, &out.Message} {
		for _, secret := range m.secrets {
			if secret != "" {
				*field = strings.ReplaceAll(*field, secret, "[redacted]")
			}
		}
	}
	return out
}
func (m *consoleSettings) firmwareView(ctx context.Context) webui.FirmwareView {
	out := webui.FirmwareView{}
	var intent firmwareIntent
	if m.firmwareJournal != "" {
		_, e := os.Lstat(m.firmwareJournal)
		out.Pending = !os.IsNotExist(e)
		if out.Pending {
			raw, e := adminauth.ReadPrivate(m.firmwareJournal)
			if e != nil || json.Unmarshal(raw, &intent) != nil || (intent.Action != "prepare" && intent.Action != "install" && intent.Action != "prepared") || devicectl.ValidateVersion(intent.Version) != nil {
				out.Message = "Saved update intent needs recovery; no commands will be repeated."
				return out
			}
		}
	}
	var status *devicectl.FirmwareStatus
	var err error
	if intent.JobID != "" {
		status, err = m.api.FirmwareStatusForJob(ctx, intent.JobID)
	} else {
		status, err = m.api.FirmwareStatus(ctx)
	}
	if err != nil || status == nil || !status.Reachable {
		out.Message = firmwareReadError(err)
		return out
	}
	out.Reachable = true
	out.Available = status.AvailableVersion
	out.Eligible = status.EligibleVersions
	out.Prepared = status.PreparedVersion
	out.State = status.State
	out.Progress = status.Progress
	out.Step = status.Step
	out.Notes = status.ReleaseNotes
	out.Active = status.Active()
	out.UpdateAvailable = status.UpdateAvailable
	if info, e := m.api.DeviceInfo(ctx); e == nil && info != nil {
		out.Installed = info.TiinyOS
		if out.Installed == "" && status.V2 {
			out.Installed = status.VerifiedInstalled
		}
	}
	out.Message = status.Error
	if out.Message == "" {
		out.Message = status.Message
	}
	if m.firmwareJournal != "" {
		if _, e := os.Lstat(m.firmwareJournal); !os.IsNotExist(e) {
			// A v2 download receipt remains durable after preparation so that
			// installation can verify this exact job again after a restart.
			if status.V2 && intent.JobID != "" && (intent.Action == "prepare" || intent.Action == "prepared") && status.State == devicectl.FirmwareStatePrepared && status.PreparedVersion == intent.Version {
				if intent.Action != "prepared" {
					intent.Action = "prepared"
					if m.replaceFirmwareIntent(intent) != nil {
						out.Message = "Could not save the verified download receipt; update controls remain blocked."
						return out
					}
				}
				out.Pending = false
				out.PreparedJobID = intent.JobID
			} else {
				verifiedFailure := status.State == devicectl.FirmwareStateFailed && (!status.V2 || intent.JobID != "" && status.TargetVersion == intent.Version)
				complete := verifiedFailure || (!status.V2 && intent.Action == "prepare" && status.State == devicectl.FirmwareStatePaused && status.TargetVersion == intent.Version) || (!status.V2 && intent.Action == "prepare" && status.State == devicectl.FirmwareStatePrepared && status.PreparedVersion == intent.Version) || (intent.Action == "install" && out.Installed == intent.Version && !out.Active && (!status.V2 || (intent.JobID != "" && status.JobID == intent.JobID && status.JobType == "install" && status.State == devicectl.FirmwareStateSuccess && status.TargetVersion == intent.Version && status.VerifiedInstalled == intent.Version)))
				if complete {
					out.Pending = os.Remove(m.firmwareJournal) != nil || syncDirectory(filepath.Dir(m.firmwareJournal)) != nil
				} else {
					out.Pending = true
					out.Message = "Following the device's update. No command will be sent again automatically."
				}
			}
		}
	}
	out.CanPrepare = out.Installed != "" && out.Installed != out.Available && m.firmwareJournal != "" && out.UpdateAvailable && !out.Active && !out.Pending && out.Available != "" && status.State != devicectl.FirmwareStatePrepared
	out.CanInstall = out.Installed != "" && out.Installed != out.Available && m.firmwareJournal != "" && out.UpdateAvailable && !out.Active && !out.Pending && status.State == devicectl.FirmwareStatePrepared && (out.Prepared == out.Available || slices.Contains(out.Eligible, out.Prepared)) && out.Prepared != ""
	if status.V2 {
		out.CanPrepare = out.CanPrepare && status.CanDownload && out.Installed == status.CurrentVersion
		out.CanInstall = out.CanInstall && status.CanInstall && out.Installed == status.CurrentVersion && out.Prepared != out.Installed && out.PreparedJobID != ""
	}
	return out
}
func (m *consoleSettings) FirmwareAction(ctx context.Context, version, action string) error {
	if !m.firmwareMu.TryLock() {
		return errors.New("an update operation is already being handled")
	}
	defer m.firmwareMu.Unlock()
	if err := devicectl.ValidateVersion(version); err != nil {
		return errors.New("invalid firmware version")
	}
	if action != "prepare" && action != "install" {
		return errors.New("unknown firmware operation")
	}
	current := m.firmwareView(ctx)
	if !current.Reachable || !current.Allows(action, version) {
		return errors.New("the available/prepared update changed; review its current status")
	}
	if err := os.MkdirAll(filepath.Dir(m.firmwareJournal), 0700); err != nil {
		return err
	}
	intent := firmwareIntent{Action: action, Version: version, Started: time.Now().UTC()}
	blob, _ := json.Marshal(intent)
	if current.PreparedJobID != "" {
		// Replace only the receipt we just reverified, with the new install
		// intent, before sending anything. Unknown intents never reach here.
		if err := m.replaceFirmwareIntent(intent); err != nil {
			return err
		}
	} else {
		f, err := os.OpenFile(m.firmwareJournal, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(blob)
		if err == nil {
			err = f.Sync()
		}
		ce := f.Close()
		if err != nil {
			return err
		}
		if ce != nil {
			return ce
		}
		if err = syncDirectory(filepath.Dir(m.firmwareJournal)); err != nil {
			return err
		}
	}
	request := devicectl.FirmwareRequest{TargetVersion: version, PreparedJobID: current.PreparedJobID, Confirm: devicectl.ConfirmFirmwareUpdate(version)}
	var result *devicectl.FirmwareStatus
	var err error
	if action == "prepare" {
		result, err = m.api.PrepareFirmware(ctx, request)
	} else {
		result, err = m.api.InstallPreparedFirmware(ctx, request)
	}
	if err == nil && result != nil && result.V2 && result.JobID != "" {
		intent.JobID = result.JobID
		if e := m.replaceFirmwareIntent(intent); e != nil {
			return errors.New("the updater accepted the job but its receipt could not be saved; inspect status before another operation")
		}
	}
	// Keep durable intent even on a lost reply. Only later observed status clears it.
	return err
}

func (m *consoleSettings) replaceFirmwareIntent(intent firmwareIntent) error {
	blob, err := json.Marshal(intent)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(m.firmwareJournal), ".firmware-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(blob)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), m.firmwareJournal); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(m.firmwareJournal))
}

func firmwareReadError(err error) string {
	var de *devicectl.Error
	if errors.As(err, &de) {
		if de.Status == 401 || de.Status == 403 || de.Code == 210401 {
			return "The updater rejected the saved device credential. Verify device access in Settings; connecting USB will not repair authentication."
		}
		if de.Kind == devicectl.KindDecode || de.Kind == devicectl.KindNotFound {
			return "The updater returned an unsupported response. Saved operations remain guarded; no command was repeated."
		}
	}
	return "The updater status could not be verified. If an update was started, let it finish; do not resend it."
}
