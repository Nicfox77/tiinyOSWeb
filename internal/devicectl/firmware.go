package devicectl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
)

// deviceUnknownError is the device's own text for a failure it cannot
// explain.
//
// The device sends this Chinese string when its updater fails without a
// reason. It is translated here, because a console that shows it untranslated
// tells the owner nothing.
const deviceUnknownError = "未知错误"

// accountProbeTimeout bounds the account read that tells a locked device from
// an offline one.
//
// The read is only made when the update service did not answer, and it is
// given a short budget of its own: the question it answers is worth a moment,
// not a minute.
const accountProbeTimeout = 5 * time.Second

// firmwarePayload is the device's answer about its firmware.
type firmwarePayload struct {
	// Data is the payload proper. The device wraps it, and so does the
	// check route.
	Data firmwareData `json:"data"`
}

// firmwareData is the part of the answer that describes the firmware.
type firmwareData struct {
	// CurrentVersion is the version the updater says is installed.
	CurrentVersion string `json:"current_version"`
	// AvailableVersion is the version the updater offers.
	AvailableVersion string `json:"available_version"`
	// UpdateAvailable says whether the offered version differs.
	UpdateAvailable flexBool `json:"update_available"`
	// Description is the release notes.
	Description string `json:"description"`
	// Size is the size of the update in bytes.
	Size flexInt `json:"size"`
	// StateMachine is the updater's own state.
	StateMachine firmwareState `json:"state_machine"`
}

// firmwareState is the updater's state machine.
type firmwareState struct {
	// GlobalStatus is the updater's own summary of the update.
	GlobalStatus struct {
		// CurrentStatus is the state the updater is in.
		CurrentStatus string `json:"current_status"`
		// TargetVersion is the version the updater is working towards.
		TargetVersion string `json:"target_version"`
		// UpgradePath is the chain of versions the updater will go through.
		UpgradePath []string `json:"upgrade_path"`
	} `json:"global_status"`
	// Versions is what has been downloaded, one entry per version.
	Versions map[string]firmwareVersion `json:"versions"`
	// PrepareVersion is the version that has been prepared and is ready to
	// install.
	PrepareVersion string `json:"prepare_version"`
	// OverallProgress is the progress of the whole update in percent.
	OverallProgress flexFloat `json:"overall_progress"`
	// CurrentStep is the updater's own description of its step.
	CurrentStep string `json:"current_step"`
	// ErrorMessage is the updater's explanation of a failure.
	ErrorMessage string `json:"error_message"`
}

// firmwareVersion is what has been downloaded for one version.
type firmwareVersion struct {
	// OSDownloadBytes is how many bytes have been fetched.
	OSDownloadBytes flexInt `json:"os_download_bytes"`
	// OSTotalBytes is how many bytes the version is.
	OSTotalBytes flexInt `json:"os_total_bytes"`
	// OSInstallProgress is the installation progress in percent.
	OSInstallProgress flexFloat `json:"os_install_progress"`
}

// FirmwareStatus reads the device's firmware update status.
//
// The returned status is never nil. When the update service cannot be reached,
// the status says so, carries the explanation and may say that the device's
// storage is locked, and the error is returned as well so that the caller can
// log the cause.
//
// This is a read: it changes nothing.
func (c *Client) FirmwareStatus(ctx context.Context) (*FirmwareStatus, error) {
	status, err := c.firmwareStatus(ctx)
	// History is advisory only. Never use it to create receipts or admit a job.
	if err == nil && status.V2 && status.State == FirmwareStateIdle && status.JobID == "" && status.UpdateAvailable {
		if raw, e := c.firmwareV2Request(ctx, http.MethodGet, pathV2Jobs, nil); e == nil {
			status.Message = lastInstallFailure(raw, status.CurrentVersion, status.EligibleVersions...)
		}
	}
	return status, err
}

// firmwareStatus reads the update status and looks for a locked device when
// the service does not answer.
func (c *Client) firmwareStatus(ctx context.Context) (*FirmwareStatus, error) {
	const op = "FirmwareStatus"
	raw, err := c.do(ctx, request{
		op:     op,
		method: http.MethodGet,
		path:   pathUpgradeStatus,
		host:   FirmwareVirtualHost,
		port:   c.firmwarePort,
	})
	if err != nil {
		// Only a definitive missing route selects the newer protocol. A lost
		// response or authentication failure must never cause a second command.
		if errors.Is(err, ErrNotFound) {
			modern, modernErr := c.firmwareV2Status(ctx)
			if !errors.Is(modernErr, ErrNotFound) {
				return modern, modernErr
			}
		}
		status := &FirmwareStatus{
			Reachable: false,
			Message:   "Waiting for the device update service to reconnect.",
		}
		// A Tiiny that restarted into a locked state answers the account
		// route but not the update route.
		if _, ok := c.deviceLocked(ctx); ok {
			status.Locked = true
			status.Message = "Tiiny restarted and locked its storage. Unlock it to continue checking the update."
		}
		return status, err
	}

	status, err := summarizeFirmware(raw)
	if err != nil {
		return nil, &Error{
			Op:      op,
			Kind:    KindDecode,
			Message: c.redact(truncateText(string(bytes.TrimSpace(raw)), 160)),
			Err:     err,
		}
	}
	return status, nil
}

// deviceLocked reports whether the device's storage is locked.
//
// The second answer says whether the question could be answered at all: a
// device that cannot be reached is not the same as a device that is locked.
func (c *Client) deviceLocked(ctx context.Context) (bool, bool) {
	raw, err := c.do(ctx, request{
		op:     "AccountProbe",
		method: http.MethodPost,
		path:   pathAccountConnect,
		host:   AccountVirtualHost,
		body:   map[string]any{},
		budget: accountProbeTimeout,
		policy: envelopeAccount,
	})
	if err != nil {
		return false, false
	}
	var profile accountProfile
	if err := json.Unmarshal(raw, &profile); err != nil {
		return false, false
	}
	return profile.DataState == "locked", true
}

// summarizeFirmware turns the device's answer into a typed reading.
func summarizeFirmware(raw []byte) (*FirmwareStatus, error) {
	var payload firmwarePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}

	data := payload.Data
	machine := data.StateMachine

	status := &FirmwareStatus{
		Reachable:        true,
		CurrentVersion:   data.CurrentVersion,
		AvailableVersion: data.AvailableVersion,
		UpdateAvailable:  data.UpdateAvailable.Bool(),
		ReleaseNotes:     data.Description,
		DownloadSize:     data.Size.Int64(),
		State:            strings.ToLower(firstNonEmpty(machine.GlobalStatus.CurrentStatus, FirmwareStateIdle)),
		TargetVersion:    machine.GlobalStatus.TargetVersion,
		UpgradePath:      machine.GlobalStatus.UpgradePath,
		PreparedVersion:  machine.PrepareVersion,
		Progress:         clampProgress(machine.OverallProgress.Float()),
		Step:             machine.CurrentStep,
		Error:            firmwareErrorText(machine.ErrorMessage),
	}

	versions := make([]string, 0, len(machine.Versions))
	for version := range machine.Versions {
		versions = append(versions, version)
	}
	sort.Strings(versions)
	for _, version := range versions {
		info := machine.Versions[version]
		status.Downloads = append(status.Downloads, FirmwareDownload{
			Version:         version,
			Downloaded:      info.OSDownloadBytes.Int64(),
			Total:           info.OSTotalBytes.Int64(),
			InstallProgress: info.OSInstallProgress.Float(),
		})
	}

	return status, nil
}

// firmwareErrorText translates the device's own text for an unexplained
// failure.
func firmwareErrorText(message string) string {
	if message == deviceUnknownError {
		return "The device reported an unknown error."
	}
	return message
}

// clampProgress keeps the progress inside the range a percentage can take.
func clampProgress(progress float64) float64 {
	if progress < 0 {
		return 0
	}
	if progress > 100 {
		return 100
	}
	return progress
}

// FirmwareCheck asks the device whether an update is available.
//
// The route is a POST because that is how the device serves it, and it never
// downloads or installs anything: it only asks what the device offers.
//
// The returned check is never nil. When the update service cannot be reached,
// the check says so and the error is returned as well. A service that is down
// is not the same as a device that has no update.
func (c *Client) FirmwareCheck(ctx context.Context) (*FirmwareCheck, error) {
	const op = "FirmwareCheck"
	raw, err := c.do(ctx, request{
		op:       op,
		method:   http.MethodPost,
		path:     pathUpgradeCheck,
		host:     FirmwareVirtualHost,
		port:     c.firmwarePort,
		mutating: true,
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return c.firmwareV2Check(ctx)
		}
		return &FirmwareCheck{
			Available: false,
			Message: "The firmware update service is unavailable on this device. " +
				"The device information still shows the installed version.",
		}, err
	}

	var payload firmwarePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, &Error{
			Op:      op,
			Kind:    KindDecode,
			Message: c.redact(truncateText(string(bytes.TrimSpace(raw)), 160)),
			Err:     err,
		}
	}

	data := payload.Data
	check := &FirmwareCheck{
		Available:        true,
		CurrentVersion:   data.CurrentVersion,
		AvailableVersion: data.AvailableVersion,
		UpdateAvailable:  data.UpdateAvailable.Bool(),
		ReleaseNotes:     data.Description,
		DownloadSize:     data.Size.Int64(),
		raw:              append(json.RawMessage(nil), raw...),
	}
	return check, nil
}

// PrepareFirmware asks the device to download a firmware version and get it
// ready to install.
//
// Preparing is not installing. This call never replaces the running system:
// it leaves the version on the device, and InstallPreparedFirmware is the call
// that puts it in place.
//
// The caller has to confirm the update: see ConfirmFirmwareUpdate.
//
// The version is checked against the device's own offer first. An update is
// never prepared for a version the device does not offer, because the offer
// can change between the check and the command.
func (c *Client) PrepareFirmware(ctx context.Context, req FirmwareRequest) (*FirmwareStatus, error) {
	const op = "PrepareFirmware"

	if err := ValidateVersion(req.TargetVersion); err != nil {
		return nil, invalidError(op, "the firmware version is not one the device accepts")
	}
	if err := checkConfirmation(op, actionFirmwareUpdate, req.TargetVersion, req.Confirm); err != nil {
		return nil, err
	}

	status, err := c.firmwareStatus(ctx)
	if err != nil {
		return status, err
	}
	if status.V2 {
		if req.Fresh {
			return status, invalidError(op, "clearing the v2 updater cache is not part of a download request")
		}
		if !status.CanDownload || !status.UpdateAvailable || !slices.Contains(status.EligibleVersions, req.TargetVersion) || status.Active() {
			return status, invalidError(op, "the device is not ready to download this update; review its current status")
		}
		return c.startFirmwareV2Job(ctx, "download", req.TargetVersion)
	}

	// The offer is checked before anything else. The version the device
	// offers can have changed since the owner was shown it.
	if !status.UpdateAvailable || status.AvailableVersion != req.TargetVersion {
		return status, invalidError(op, "the available version changed. Check for updates again.")
	}
	if status.Active() {
		return status, invalidError(op, "the device already has an update running. Follow its progress instead.")
	}

	if req.Fresh {
		// Removing the cached files is only allowed when nothing is running.
		switch status.State {
		case FirmwareStateFailed, FirmwareStatePaused, FirmwareStateIdle:
		default:
			return status, invalidError(op, "a fresh download is only allowed when no update is running.")
		}
		if _, err := c.do(ctx, request{
			op:       op,
			method:   http.MethodPost,
			path:     pathUpgradeClear,
			host:     FirmwareVirtualHost,
			port:     c.firmwarePort,
			budget:   c.mutationTimeout,
			mutating: true,
		}); err != nil {
			return status, err
		}
	}

	// A version that is already prepared and still the one that was asked
	// for needs no second download.
	prepared := status.State == FirmwareStatePrepared && !req.Fresh
	if prepared && status.PreparedVersion != req.TargetVersion {
		return status, invalidError(op, "the prepared version does not match the selected update.")
	}

	if !prepared {
		path := pathUpgradePrepare
		query := url.Values{}
		query.Set("target_version", req.TargetVersion)
		// A preparation that was paused for this version is resumed rather
		// than started again.
		if !req.Fresh && status.State == FirmwareStatePaused && status.TargetVersion == req.TargetVersion {
			path = pathUpgradeResume
		} else {
			path = pathUpgradePrepare + "?" + query.Encode()
		}
		if _, err := c.do(ctx, request{
			op:       op,
			method:   http.MethodPost,
			path:     path,
			host:     FirmwareVirtualHost,
			port:     c.firmwarePort,
			budget:   c.mutationTimeout,
			mutating: true,
		}); err != nil {
			return status, err
		}
	}

	return c.freshFirmwareStatus(ctx, status)
}

// InstallPreparedFirmware asks the device to install the firmware it has
// prepared.
//
// The device's status is read again here, immediately before the install
// command, and the install is only sent when the version the device has
// prepared is exactly the version that was asked for. A device that prepared
// something else is left alone.
//
// The install command is sent once, to one address. It is never repeated: a
// device that reboots mid-install drops the reply, and a second install on
// top of the first is not a retry, it is a second update. A request that ran
// out of time therefore comes back with an error that says the command was
// sent, and the caller watches the device with MonitorFirmware instead of
// sending it again.
//
// The caller has to confirm the update: see ConfirmFirmwareUpdate.
func (c *Client) InstallPreparedFirmware(ctx context.Context, req FirmwareRequest) (*FirmwareStatus, error) {
	const op = "InstallPreparedFirmware"

	if err := ValidateVersion(req.TargetVersion); err != nil {
		return nil, invalidError(op, "the firmware version is not one the device accepts")
	}
	if err := checkConfirmation(op, actionFirmwareUpdate, req.TargetVersion, req.Confirm); err != nil {
		return nil, err
	}

	// The status is read again here rather than taken from a reading the
	// caller already has, so that the version that is installed is the one
	// the device reports at the moment of the command.
	status, err := c.firmwareStatus(ctx)
	if err != nil {
		return status, err
	}
	if status.V2 {
		if !status.CanInstall || status.Active() || !status.UpdateAvailable || !slices.Contains(status.EligibleVersions, req.TargetVersion) {
			return status, invalidError(op, "the device is not ready to install this update; review its current status")
		}
		if err := c.observeFirmwareV2Job(ctx, status, req.PreparedJobID); err != nil {
			return status, err
		}
		if status.State != FirmwareStatePrepared || status.PreparedVersion != req.TargetVersion {
			return status, invalidError(op, "a successful download of this exact version must be verified before installation")
		}
		return c.startFirmwareV2Job(ctx, "install", req.TargetVersion)
	}
	if status.State != FirmwareStatePrepared {
		return status, invalidError(op, "the device has no prepared update to install")
	}
	if status.PreparedVersion != req.TargetVersion {
		return status, invalidError(op, "the device prepared a different version; the installation was not started")
	}

	if _, err := c.do(ctx, request{
		op:       op,
		method:   http.MethodPost,
		path:     pathUpgradeTo + "?target_version=prepared",
		host:     FirmwareVirtualHost,
		port:     c.firmwarePort,
		budget:   c.mutationTimeout,
		mutating: true,
	}); err != nil {
		var de *Error
		if errors.As(err, &de) && de.Ambiguous() {
			return status, &Error{
				Op:     op,
				Kind:   de.Kind,
				Status: de.Status,
				Message: "the installation request was sent but the device did not answer. " +
					"It may be rebooting; watch the update instead of sending the command again.",
				Err: de.Err,
			}
		}
		return status, err
	}

	return c.freshFirmwareStatus(ctx, status)
}

// freshFirmwareStatus reads the status again after a command.
//
// The command was accepted, so a failure to read the status afterwards is
// about the reading and not about the command. The reading from before the
// command is returned in that case.
func (c *Client) freshFirmwareStatus(ctx context.Context, fallback *FirmwareStatus) (*FirmwareStatus, error) {
	status, err := c.firmwareStatus(ctx)
	if err != nil || status == nil {
		return fallback, nil
	}
	return status, nil
}

// MonitorFirmware watches the device until the update settles.
//
// The phase says what the caller is waiting for. PhasePrepared waits for the
// version to be downloaded and ready to install. PhaseInstalled waits for the
// version to be running, which is confirmed against the device's own
// information rather than against the updater's word for it: the updater
// names a target version in its state machine before the system has actually
// changed.
//
// Nothing is sent while the monitor watches. The device may be rebooting, and
// the update service may be away for a while; the monitor waits for it to
// come back.
//
// The monitor ends when the update settles, when the caller's context ends, or
// when the monitor's own budget runs out. A monitor that runs out of time
// says so, because the update may still be going on.
func (c *Client) MonitorFirmware(ctx context.Context, target string, phase MonitorPhase) (*FirmwareStatus, error) {
	const op = "MonitorFirmware"

	if err := ValidateVersion(target); err != nil {
		return nil, invalidError(op, "the firmware version is not one the device accepts")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	actx := ctx
	cancel := func() {}
	if c.monitorTimeout > 0 {
		actx, cancel = context.WithTimeout(ctx, c.monitorTimeout)
	}
	defer cancel()

	started := time.Now()
	var last *FirmwareStatus

	for {
		status, err := c.firmwareStatus(actx)
		if err != nil {
			// The update service is away. The device may be rebooting, and
			// no update command may be sent while it is gone.
			last = status
			if status != nil && status.Locked {
				return status, &Error{Op: op, Kind: KindAPI, Message: status.Message}
			}
			if waitErr := c.wait(actx); waitErr != nil {
				return last, c.monitorEnded(op, last, waitErr)
			}
			continue
		}
		last = status

		switch phase {
		case PhasePrepared:
			if status.State == FirmwareStatePrepared {
				if status.PreparedVersion != target {
					return status, invalidError(op, "the device prepared a different version; the installation was not started")
				}
				return status, nil
			}
			if status.State == FirmwareStateFailed {
				// A preparation that has just started can briefly report
				// the previous failure before its worker resets the state.
				if time.Since(started) < c.prepareGrace {
					if waitErr := c.wait(actx); waitErr != nil {
						return last, c.monitorEnded(op, last, waitErr)
					}
					continue
				}
				return status, c.firmwareFailure(ctx, op, status)
			}
			if status.State == FirmwareStatePaused {
				return status, &Error{Op: op, Kind: KindAPI, Message: "the device paused the preparation. Retry to resume it."}
			}
		case PhaseInstalled:
			if status.State == FirmwareStateSuccess ||
				status.State == FirmwareStateCompleted ||
				status.State == FirmwareStateIdle {
				// The updater's own state machine can name the target
				// version before the system has actually changed, so the
				// installed version is read from the device itself.
				info, err := c.DeviceInfo(actx)
				if err == nil && info.TiinyOS == target {
					return status, nil
				}
			}
			if status.State == FirmwareStateFailed {
				return status, c.firmwareFailure(ctx, op, status)
			}
			if status.State == FirmwareStatePaused {
				return status, &Error{Op: op, Kind: KindAPI, Message: "the device paused the preparation. Retry to resume it."}
			}
		default:
			return status, invalidError(op, "the monitor phase is not one this client knows")
		}

		if waitErr := c.wait(actx); waitErr != nil {
			return last, c.monitorEnded(op, last, waitErr)
		}
	}
}

// monitorEnded builds the error for a monitor that ran out of time.
func (c *Client) monitorEnded(op string, last *FirmwareStatus, err error) *Error {
	message := "Monitoring timed out. Check the device status before attempting another update."
	kind := KindTimeout
	if errors.Is(err, context.Canceled) {
		kind = KindCanceled
		message = "Monitoring was canceled. Check the device status before attempting another update."
	}
	e := &Error{Op: op, Kind: kind, Message: message, Err: err}
	if last != nil {
		e.Message += " The device last reported the state " + last.State + "."
	}
	return e
}

// firmwareFailure builds the error for an update the device reported as
// failed.
//
// The device sometimes fails without saying why. When it says nothing useful,
// the device's own log is read, because the log names the reason.
func (c *Client) firmwareFailure(ctx context.Context, op string, status *FirmwareStatus) *Error {
	message := status.Error
	if message == "" {
		message = status.Step
	}
	if message == "" {
		message = "The firmware update failed."
	}
	if strings.Contains(strings.ToLower(message), "unknown error") {
		if hint := c.firmwareFailureHint(ctx); hint != "" {
			message = hint
		}
	}
	return &Error{Op: op, Kind: KindAPI, Message: c.redact(message)}
}

// firmwareFailureHint looks at the device's own log for the reason an update
// failed.
//
// The device reports a failure it cannot explain, and the log names the
// cause: the device could not reach its firmware image server because its
// local resolver refused the connection. The log is read only when the
// failure says nothing, and it is a read.
func (c *Client) firmwareFailureHint(ctx context.Context) string {
	raw, err := c.do(ctx, request{
		op:     "FirmwareLogs",
		method: http.MethodGet,
		path:   pathUpgradeLogs + "?limit=1",
		host:   FirmwareVirtualHost,
		port:   c.firmwarePort,
	})
	if err != nil {
		return ""
	}

	var head struct {
		Data struct {
			TotalLines flexInt `json:"total_lines"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return ""
	}

	start := head.Data.TotalLines.Int() - 400
	if start < 0 {
		start = 0
	}
	raw, err = c.do(ctx, request{
		op:     "FirmwareLogs",
		method: http.MethodGet,
		path:   fmt.Sprintf("%s?start_line=%d&limit=400", pathUpgradeLogs, start),
		host:   FirmwareVirtualHost,
		port:   c.firmwarePort,
	})
	if err != nil {
		return ""
	}

	var body struct {
		Data struct {
			Lines []string `json:"lines"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return ""
	}

	for _, line := range body.Data.Lines {
		if strings.Contains(line, "lookup images.tiinycdn.com") &&
			strings.Contains(line, "connection refused") {
			return "Tiiny could not resolve its firmware image server because its local DNS " +
				"resolver refused the connection. Reconnect Tiiny to Wi-Fi before retrying."
		}
	}
	return ""
}
