package devicectl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// These routes and fields come from the installed Rust updater's /openapi.json
// and its own web client. Version refresh is metadata only; jobs are separate.
const (
	pathV2Device   = "/api/v2/device"
	pathV2Versions = "/api/v2/versions"
	pathV2Refresh  = "/api/v2/versions/refresh"
	pathV2Jobs     = "/api/v2/jobs"
)

type firmwareV2Device struct {
	Admission struct {
		Status string `json:"status"`
	} `json:"admission"`
	Gate struct {
		Status string `json:"status"`
	} `json:"execution_gate"`
	Versions struct {
		Current string `json:"current"`
	} `json:"versions"`
	Activity struct {
		Status string `json:"status"`
	} `json:"activity"`
	Allowed       []string `json:"allowed_actions"`
	RebootPending bool     `json:"reboot_pending"`
}

type firmwareV2Versions struct {
	Current   string `json:"current_version"`
	Latest    string `json:"latest"`
	Selection *struct {
		Rollback []string `json:"rollback_versions"`
		Targets  []string `json:"target_versions"`
	} `json:"version_selection"`
	Versions []struct {
		Info struct{ Version, Description string } `json:"info"`
	} `json:"versions"`
}

type firmwareV2Job struct {
	ID, Type, State, Target string
	Kind                    struct {
		Type, Target  string
		TargetVersion string `json:"target_version"`
	} `json:"kind"`
	TargetVersion string `json:"target_version"`
	Execution     struct {
		Phase string `json:"phase"`
	} `json:"execution"`
	Progress struct {
		Percent float64 `json:"percent"`
		Stage   string  `json:"stage"`
	} `json:"progress"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (c *Client) firmwareV2Request(ctx context.Context, method, path string, body any) ([]byte, error) {
	budget := c.timeout
	if method != http.MethodGet {
		budget = c.mutationTimeout
	}
	return c.do(ctx, request{op: "FirmwareV2", method: method, path: path,
		host: FirmwareVirtualHost, port: c.firmwarePort, body: body,
		budget: budget, mutating: method != http.MethodGet})
}

func firmwareV2Data(raw []byte, out any) error {
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return err
	}
	if len(envelope.Data) == 0 || bytes.Equal(bytes.TrimSpace(envelope.Data), []byte("null")) {
		return fmt.Errorf("missing updater data")
	}
	return json.Unmarshal(envelope.Data, out)
}

func firmwareV2DecodeError() error {
	return &Error{Op: "FirmwareV2", Kind: KindDecode, Message: "the updater returned an incomplete or unsupported response"}
}

func (c *Client) firmwareV2Status(ctx context.Context) (*FirmwareStatus, error) {
	out := &FirmwareStatus{V2: true, Message: "The updater status could not be verified. No update command was sent."}
	raw, err := c.firmwareV2Request(ctx, http.MethodGet, pathV2Device, nil)
	if err != nil {
		return out, err
	}
	var device firmwareV2Device
	if firmwareV2Data(raw, &device) != nil || device.Versions.Current == "" ||
		device.Admission.Status == "" || device.Activity.Status == "" || device.Gate.Status == "" {
		return out, firmwareV2DecodeError()
	}
	raw, err = c.firmwareV2Request(ctx, http.MethodGet, pathV2Versions, nil)
	if err != nil {
		return out, err
	}
	if err = summarizeFirmwareV2Versions(raw, out); err != nil {
		return out, err
	}
	versionsAgree := out.CurrentVersion == device.Versions.Current
	out.CurrentVersion = device.Versions.Current
	out.Reachable, out.Message = true, ""
	out.State = FirmwareStateIdle
	ready := versionsAgree && device.Admission.Status == "ready" && device.Gate.Status == "open" &&
		device.Activity.Status == "idle" && !device.RebootPending
	for _, action := range device.Allowed {
		if ready && action == "download" {
			out.CanDownload = true
		}
		if ready && action == "install" {
			out.CanInstall = true
		}
	}
	if !ready {
		// Even an unrecognized native state keeps ordinary mutations blocked.
		out.State = FirmwareStatePreparing
		out.Message = "The device is busy or needs attention before another update can start."
		if device.RebootPending {
			out.Message = "The updater reports a pending restart. Review the device before starting another update."
		}
	}
	raw, err = c.firmwareV2Request(ctx, http.MethodGet, pathV2Jobs+"/current", nil)
	if err != nil {
		out.Reachable = false
		return out, err
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil || len(envelope.Data) == 0 {
		return out, firmwareV2DecodeError()
	}
	if !bytes.Equal(bytes.TrimSpace(envelope.Data), []byte("null")) {
		if err = c.summarizeFirmwareV2Job(raw, out, ""); err != nil {
			return out, err
		}
	} else if ready {
		out.VerifiedInstalled = out.CurrentVersion
	}
	return out, nil
}

func summarizeFirmwareV2Versions(raw []byte, out *FirmwareStatus) error {
	var versions firmwareV2Versions
	if firmwareV2Data(raw, &versions) != nil || ValidateVersion(versions.Current) != nil || versions.Selection == nil {
		return firmwareV2DecodeError()
	}
	out.CurrentVersion, out.AvailableVersion = versions.Current, versions.Current
	// The vendor's target list excludes rollback versions and versions above
	// the published ceiling. Do not infer eligibility from catalog membership.
	for _, target := range versions.Selection.Targets {
		if ValidateVersion(target) != nil || target == versions.Current || slices.Contains(versions.Selection.Rollback, target) || slices.Contains(out.EligibleVersions, target) {
			continue
		}
		out.EligibleVersions = append(out.EligibleVersions, target)
		if !out.UpdateAvailable || target == versions.Latest {
			out.AvailableVersion, out.UpdateAvailable = target, true
		}
	}
	slices.Reverse(out.EligibleVersions)
	for _, version := range versions.Versions {
		if version.Info.Version == out.AvailableVersion {
			out.ReleaseNotes = version.Info.Description
			break
		}
	}
	return nil
}

func (c *Client) firmwareV2Check(ctx context.Context) (*FirmwareCheck, error) {
	out := &FirmwareCheck{Message: "The update check could not be verified. No automatic retry was made."}
	// Probe the protocol with a read before sending the new metadata POST.
	raw, err := c.firmwareV2Request(ctx, http.MethodGet, pathV2Device, nil)
	if err != nil {
		return out, err
	}
	var device firmwareV2Device
	if firmwareV2Data(raw, &device) != nil || ValidateVersion(device.Versions.Current) != nil {
		return out, firmwareV2DecodeError()
	}
	raw, err = c.firmwareV2Request(ctx, http.MethodPost, pathV2Refresh, nil)
	if err != nil {
		return out, err
	}
	status := &FirmwareStatus{}
	if err = summarizeFirmwareV2Versions(raw, status); err != nil {
		return out, err
	}
	out.Available, out.Message = true, ""
	out.CurrentVersion, out.AvailableVersion, out.UpdateAvailable = device.Versions.Current, status.AvailableVersion, status.UpdateAvailable
	out.ReleaseNotes, out.raw = c.redact(status.ReleaseNotes), append(json.RawMessage(nil), raw...)
	return out, nil
}

var firmwareJobID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// FirmwareStatusForJob observes the exact durable job accepted for this console.
// Losing an acceptance response never authorizes starting another job.
func (c *Client) FirmwareStatusForJob(ctx context.Context, id string) (*FirmwareStatus, error) {
	status, err := c.firmwareStatus(ctx)
	if err != nil || !status.V2 {
		return status, err
	}
	err = c.observeFirmwareV2Job(ctx, status, id)
	return status, err
}

func (c *Client) observeFirmwareV2Job(ctx context.Context, status *FirmwareStatus, id string) error {
	if !firmwareJobID.MatchString(id) {
		return invalidError("FirmwareV2", "the saved updater job identifier is invalid")
	}
	raw, err := c.firmwareV2Request(ctx, http.MethodGet, pathV2Jobs+"/"+id, nil)
	if err != nil {
		return err
	}
	return c.summarizeFirmwareV2Job(raw, status, id)
}

func (c *Client) summarizeFirmwareV2Job(raw []byte, out *FirmwareStatus, expectedID string) error {
	var job firmwareV2Job
	if firmwareV2Data(raw, &job) != nil {
		return firmwareV2DecodeError()
	}
	job.Type = firstNonEmpty(job.Type, job.Kind.Type)
	job.Target = firstNonEmpty(job.Target, job.TargetVersion, job.Kind.Target, job.Kind.TargetVersion)
	if !firmwareJobID.MatchString(job.ID) ||
		(expectedID != "" && job.ID != expectedID) || job.Type == "" || job.State == "" {
		return firmwareV2DecodeError()
	}
	// Observing a previous job must not hide another active native operation.
	if expectedID != "" && out.JobID != "" && out.JobID != expectedID && out.Active() {
		return invalidError("FirmwareV2", "another updater job is active; the saved operation remains guarded")
	}
	out.JobType = job.Type
	out.JobID, out.TargetVersion = job.ID, firstNonEmpty(job.Target, job.TargetVersion)
	out.Progress = clampProgress(job.Progress.Percent)
	out.Step = firstNonEmpty(job.Execution.Phase, job.Progress.Stage)
	out.Error = c.redact(truncateText(job.Error.Message, 400))
	switch strings.ToUpper(job.State) {
	case "SUCCEEDED":
		if job.Execution.Phase == "settling" {
			out.State = FirmwareStatePreparing
			break
		}
		out.State = FirmwareStateSuccess
		if job.Type == "download" && ValidateVersion(out.TargetVersion) == nil {
			out.State, out.PreparedVersion = FirmwareStatePrepared, out.TargetVersion
		}
	case "FAILED", "CANCELED":
		out.State = FirmwareStateFailed
	case "PAUSED":
		out.State = FirmwareStatePaused
	case "AWAITING_REBOOT":
		out.State = FirmwareStateRebooting
	case "PENDING", "RUNNING", "PAUSING", "RESUMING", "CANCELING", "ABORTING":
		out.State = FirmwareStatePreparing
		if job.Type == "install" {
			out.State = FirmwareStateInstalling
		}
	default:
		return firmwareV2DecodeError()
	}
	return nil
}

func (c *Client) startFirmwareV2Job(ctx context.Context, kind, version string) (*FirmwareStatus, error) {
	raw, err := c.firmwareV2Request(ctx, http.MethodPost, pathV2Jobs,
		map[string]string{"type": kind, "target_version": version})
	if err != nil {
		return nil, err
	}
	var accepted struct {
		ID    string `json:"job_id"`
		State string `json:"state"`
	}
	if firmwareV2Data(raw, &accepted) != nil || !firmwareJobID.MatchString(accepted.ID) || accepted.State == "" {
		return nil, firmwareV2DecodeError()
	}
	state := FirmwareStatePreparing
	if kind == "install" {
		state = FirmwareStateInstalling
	}
	return &FirmwareStatus{V2: true, Reachable: true, JobID: accepted.ID, TargetVersion: version, State: state}, nil
}

// The native inventory is newest first. Ignore unrelated attempts and avoid
// forwarding arbitrary updater error text into the browser.
func lastInstallFailure(raw []byte, current string, targets ...string) string {
	var history struct {
		Items []struct {
			Type, State string
			From        string `json:"from_version"`
			Target      string `json:"target_version"`
			Error       struct{ Code, Message string }
		}
	}
	if firmwareV2Data(raw, &history) != nil {
		return ""
	}
	for _, j := range history.Items {
		if j.Type != "install" || j.From != current || !slices.Contains(targets, j.Target) {
			continue
		}
		target := j.Target
		if j.State != "FAILED" {
			return ""
		}
		if j.Error.Code == "219999" && strings.Contains(j.Error.Message, "read existing EFI variable: No such file or directory") {
			return "Last install of " + target + " failed (219999). The native updater could not find a required EFI variable. Contact Tiiny support before retrying. Downloading again will not restore the variable."
		}
		return "The last installation of " + target + " failed. Review the device updater diagnostics before retrying."
	}
	return ""
}
