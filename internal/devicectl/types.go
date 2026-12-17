package devicectl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// The payload shapes below were read off the reference Python client in
// ../ainode-pocket (pocket/settings.py, pocket/firmware.py) and off the
// reference settings interface, which is where the field names the device
// actually sends come from. The reference is Apache-2.0 licensed; the types
// here are an independent Go statement of the same wire facts, and no code was
// copied from it.
//
// Two rules hold for every struct in this file:
//
//   - Unknown fields are ignored. The device is firmware, and a newer firmware
//     may add fields to any of these objects. Decoding a payload with extra
//     keys must not fail, because a console that breaks when the box is
//     updated is worse than one that shows the fields it knows about.
//   - A field whose *type* changed is a different matter. json.Unmarshal then
//     fails and the call reports KindDecode rather than inventing a value, so
//     a wrong number can never be shown as a right one.

// DeviceInfo is the answer of GET /api/v1/sys/device_info.
//
// Served by the management plane on port 80 with no virtual host header.
//
// The read-only dashboard client in internal/device reads the same route. This
// package keeps its own typed copy because a firmware update has to confirm
// the installed version against the device itself, and a firmware update must
// not depend on the dashboard's client to do that.
type DeviceInfo struct {
	// DeviceName is the name the owner gave the device.
	DeviceName string `json:"device_name"`
	// DeviceModelName is the model's name.
	DeviceModelName string `json:"device_model_name"`
	// DeviceModelVersion is the model's hardware version.
	DeviceModelVersion string `json:"device_model_version"`
	// TiinyOS is the version of the operating system the device runs.
	//
	// This is the field a firmware update is confirmed against. The device's
	// own updater names a target version in its state machine before the
	// system has actually changed, so this field is the only trustworthy
	// answer to "is the new version installed".
	TiinyOS string `json:"tiiny_os"`
	// Version is the version of the device software.
	Version string `json:"version"`
	// SerialNumber is the device's serial.
	SerialNumber string `json:"sn"`
	// CPU describes the processor.
	CPU string `json:"cpu"`
	// GPU describes the graphics part.
	GPU string `json:"gpu"`
	// PeakInt8 is the advertised peak performance.
	PeakInt8 string `json:"peak_int8"`
	// RAM is the memory the device has.
	RAM string `json:"ram"`
	// Storage is the storage the device has.
	Storage string `json:"storage"`
	// Network is how the device is connected, for example "wifi".
	Network string `json:"network"`

	// raw is the whole answer, kept for fields this client does not model.
	raw json.RawMessage
}

// UnmarshalJSON records the whole answer alongside the modelled fields.
func (d *DeviceInfo) UnmarshalJSON(data []byte) error {
	type plain DeviceInfo
	var out plain
	if err := json.Unmarshal(data, &out); err != nil {
		return err
	}
	*d = DeviceInfo(out)
	d.raw = append(json.RawMessage(nil), data...)
	return nil
}

// Raw returns the whole answer the device sent.
func (d DeviceInfo) Raw() json.RawMessage {
	return d.raw
}

// WiFiStatus is the answer of GET /api/v1/sys/wifi/connection_status.
//
// Served behind the virtual host wifi.api.tiiny.
//
// The field names are the ones the reference settings interface reads.
type WiFiStatus struct {
	// Enabled says whether the Wi-Fi radio is on.
	Enabled bool `json:"enabled"`
	// IsConnected says whether the device is on a network right now.
	IsConnected bool `json:"is_connected"`
	// ConnectedWiFiName is the network the device is on.
	ConnectedWiFiName string `json:"connected_wifi_name"`
	// IPv4Address is the address the device has on its network.
	IPv4Address string `json:"ipv4_address"`
	// IPAddress is the device's address under the other name the firmware
	// uses for it.
	IPAddress string `json:"ip_address"`

	// raw is the whole answer, kept for fields this client does not model.
	raw json.RawMessage
}

// UnmarshalJSON records the whole answer alongside the modelled fields.
func (w *WiFiStatus) UnmarshalJSON(data []byte) error {
	type plain WiFiStatus
	var out plain
	if err := json.Unmarshal(data, &out); err != nil {
		return err
	}
	*w = WiFiStatus(out)
	w.raw = append(json.RawMessage(nil), data...)
	return nil
}

// Raw returns the whole answer the device sent.
func (w WiFiStatus) Raw() json.RawMessage {
	return w.raw
}

// Address returns the address the device has on its network.
//
// The firmware uses two names for it, so the first one that carries a value
// wins.
func (w WiFiStatus) Address() string {
	if w.IPv4Address != "" {
		return w.IPv4Address
	}
	return w.IPAddress
}

// WiFiNetwork is one entry of GET /api/v1/sys/wifi/wifi_list.
//
// The field names are the ones the reference settings interface reads.
type WiFiNetwork struct {
	// WiFiName is the network's name, which is its SSID.
	WiFiName string `json:"wifi_name"`
	// SignalStrength is the signal in percent.
	SignalStrength flexInt `json:"signal_strength"`
	// IsConnected says whether the device is on this network.
	IsConnected bool `json:"is_connected"`
}

// Name returns the network's name.
func (n WiFiNetwork) Name() string {
	return n.WiFiName
}

// Signal returns the signal strength in percent.
func (n WiFiNetwork) Signal() int {
	return n.SignalStrength.Int()
}

// WiFiNetworks is the answer of GET /api/v1/sys/wifi/wifi_list.
//
// The device answers with the networks under "wifis", which is what the
// reference settings interface reads. A bare array is accepted as well: the
// two shapes are both in the wild for this device, and reading the wrong one
// as an empty list would be a quiet lie.
type WiFiNetworks []WiFiNetwork

// UnmarshalJSON accepts the "wifis" wrapper shape and the bare array shape.
func (l *WiFiNetworks) UnmarshalJSON(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		*l = nil
		return nil
	}
	if trimmed[0] == '[' {
		var rows []WiFiNetwork
		if err := json.Unmarshal(trimmed, &rows); err != nil {
			return err
		}
		*l = rows
		return nil
	}
	var wrapper struct {
		WiFiNetworks []WiFiNetwork `json:"wifis"`
	}
	if err := json.Unmarshal(trimmed, &wrapper); err != nil {
		return err
	}
	*l = wrapper.WiFiNetworks
	return nil
}

// AccountInfo is the part of the account route's answer that may be shown.
//
// The device's answer to POST /api/v1/connect carries its authentication key
// and token. This type has no field for either of them, so they cannot reach
// the caller, an error message or a log line.
type AccountInfo struct {
	Email string `json:"email"`
	// DataState is the state of the device's storage, for example "unlocked"
	// or "locked".
	DataState string `json:"data_state"`
	// Username is the display name of the local account.
	Username string `json:"username"`
	// DeviceName is the name the device carries in its account.
	DeviceName string `json:"device_name"`
}

// accountProfile is the device's own answer to POST /api/v1/connect.
//
// The answer carries the device's account tokens. The struct has no field for
// them, so they are dropped while the answer is decoded and never reach the
// caller.
type accountProfile struct {
	// DataState is the state of the device's storage.
	DataState string `json:"data_state"`
	// UserInfo is the account's own profile.
	UserInfo struct {
		Mail  string `json:"mail"`
		Email string `json:"email"`
		// UserName is the display name of the local account.
		UserName string `json:"user_name"`
		// DeviceName is the name the device carries in its account.
		DeviceName string `json:"device_name"`
		// AvatarID is the account's avatar.
		//
		// It is a pointer because "absent" and "zero" are different answers,
		// and the device's account route refuses a profile update that leaves
		// the avatar out.
		AvatarID *int `json:"avatar_id"`
		// Region is the account's region.
		Region string `json:"region"`
	} `json:"user_info"`
}

// info returns the shareable part of the profile.
func (p accountProfile) info() AccountInfo {
	return AccountInfo{
		DataState:  p.DataState,
		Email:      firstNonempty(p.UserInfo.Mail, p.UserInfo.Email),
		Username:   p.UserInfo.UserName,
		DeviceName: p.UserInfo.DeviceName,
	}
}

// FirmwareState names a state of the device's firmware updater.
//
// The states are the ones the reference client checks for. Anything else the
// device reports is passed through as it was, lower cased.
const (
	// FirmwareStateIdle means no update is running.
	FirmwareStateIdle = "idle"
	// FirmwareStatePreparing means the device is preparing an update.
	FirmwareStatePreparing = "preparing"
	// FirmwareStateDownloading means the device is downloading an update.
	FirmwareStateDownloading = "downloading"
	// FirmwareStateUpgrading means the device is upgrading.
	FirmwareStateUpgrading = "upgrading"
	// FirmwareStateInstalling means the device is installing an update.
	FirmwareStateInstalling = "installing"
	// FirmwareStateRebooting means the device is restarting.
	FirmwareStateRebooting = "rebooting"
	// FirmwareStatePrepared means an update has been downloaded and is ready
	// to install.
	FirmwareStatePrepared = "prepared"
	// FirmwareStatePaused means the preparation is paused.
	FirmwareStatePaused = "paused"
	// FirmwareStateFailed means the update failed.
	FirmwareStateFailed = "failed"
	// FirmwareStateSuccess means the update finished.
	FirmwareStateSuccess = "success"
	// FirmwareStateCompleted means the update finished.
	FirmwareStateCompleted = "completed"
)

// firmwareActiveStates are the states in which an update is under way.
//
// A device in one of these states is already busy, and no update command may
// be sent to it.
var firmwareActiveStates = map[string]bool{
	FirmwareStatePreparing:   true,
	FirmwareStateDownloading: true,
	FirmwareStateUpgrading:   true,
	FirmwareStateInstalling:  true,
	FirmwareStateRebooting:   true,
}

// FirmwareStatus is the answer of GET /api/upgrade/status/v2.
//
// Served behind the virtual host hardware-upgrade.api.tiiny on port 80.
type FirmwareStatus struct {
	EligibleVersions []string
	// V2 identifies the job-based updater. Admission is checked independently
	// of progress: a terminal job does not imply that new work is allowed.
	V2                      bool
	CanDownload, CanInstall bool
	VerifiedInstalled       string
	JobType                 string
	JobID                   string
	// Reachable says whether the update service answered.
	Reachable bool
	// CurrentVersion is the version the device reports as installed.
	//
	// This is the updater's own answer, which can name a target version
	// before the system has actually changed. The installed version is
	// confirmed against DeviceInfo instead.
	CurrentVersion string
	// AvailableVersion is the version the device offers.
	AvailableVersion string
	// UpdateAvailable says whether the offered version differs from the
	// installed one.
	UpdateAvailable bool
	// ReleaseNotes is the description the device sends with the update.
	ReleaseNotes string
	// DownloadSize is the size of the update in bytes.
	DownloadSize int64
	// State is the updater's state, lower cased.
	State string
	// TargetVersion is the version the updater is working towards.
	TargetVersion string
	// UpgradePath is the chain of versions the updater will go through.
	UpgradePath []string
	// PreparedVersion is the version the device has downloaded and is ready
	// to install.
	//
	// This is the field the install command is checked against.
	PreparedVersion string
	// Progress is the overall progress in percent, between 0 and 100.
	Progress float64
	// Step is the updater's own description of what it is doing.
	Step string
	// Error is the updater's explanation of a failure.
	Error string
	// Downloads is what has been downloaded so far, one row per version.
	Downloads []FirmwareDownload
	// Locked says whether the device's storage is locked.
	Locked bool
	// Message explains a status in which the update service did not answer.
	Message string
}

// Active reports whether an update is under way on the device.
func (s FirmwareStatus) Active() bool {
	return firmwareActiveStates[s.State]
}

// FirmwareDownload is what has been downloaded for one version.
type FirmwareDownload struct {
	// Version is the version the row is about.
	Version string
	// Downloaded is how many bytes have been fetched.
	Downloaded int64
	// Total is how many bytes the version is.
	Total int64
	// InstallProgress is the installation progress in percent.
	InstallProgress float64
}

// FirmwareCheck is the answer of POST /api/upgrade/check.
//
// The route is a POST because that is how the device serves it, and it never
// downloads or installs anything: it only asks what the device offers.
//
// The raw answer is kept, so that a caller can read a field this client does
// not model yet without waiting for a firmware change.
type FirmwareCheck struct {
	// Available says whether the update service answered at all.
	//
	// It is false when the service could not be reached, which is not the
	// same as "there is no update": the device information still shows the
	// installed version.
	Available bool
	// Message explains why the service did not answer.
	Message string
	// CurrentVersion is the version the device reports as installed.
	CurrentVersion string
	// AvailableVersion is the version the device offers.
	AvailableVersion string
	// UpdateAvailable says whether the offered version differs from the
	// installed one.
	UpdateAvailable bool
	// ReleaseNotes is the description the device sends with the update.
	ReleaseNotes string
	// DownloadSize is the size of the update in bytes.
	DownloadSize int64

	// raw is the whole answer, kept for fields this client does not model.
	raw json.RawMessage
}

// Raw returns the whole answer the device sent.
func (c FirmwareCheck) Raw() json.RawMessage {
	return c.raw
}

// WiFiRequest asks the device to change its Wi-Fi configuration.
//
// Exactly one action is set, and the fields that belong to the other actions
// are ignored. A request that names no action is refused before anything is
// sent.
type WiFiRequest struct {
	// Action is the change to make.
	Action WiFiAction
	// Enabled is the new state of the radio for WiFiActionSwitch.
	//
	// It is a pointer because "switch the radio off" and "nobody said which
	// way" are different requests, and a caller that forgot to set it must
	// not switch a working radio off by accident.
	Enabled *bool
	// SSID names the network for WiFiActionConnect and WiFiActionDisconnect.
	SSID string
	// Password is the network's password for WiFiActionConnect.
	//
	// It is a secret: it is never logged, never put into an error message,
	// and never returned.
	Password string
	// Confirm must be ConfirmWiFiChange(Action).
	Confirm Confirmation
}

// WiFiResult is what a Wi-Fi change reports.
type WiFiResult struct {
	// Action is the change that was asked for.
	Action WiFiAction
	// SSID is the network the change was about.
	SSID string
	// Enabled is the new state of the radio, for a switch.
	Enabled *bool
	// Outcome says whether the device confirmed the change.
	Outcome Outcome
	// Message explains the outcome.
	Message string
}

// Confirmed reports whether the device confirmed the change.
func (r WiFiResult) Confirmed() bool {
	return r.Outcome == OutcomeConfirmed
}

// Ambiguous reports whether the outcome is unknown and has to be re-checked.
func (r WiFiResult) Ambiguous() bool {
	return r.Outcome == OutcomeAmbiguous
}

// AccountResult is what an account change reports.
type AccountResult struct {
	// Username is the display name that was saved.
	Username string
	// PasswordChanged says that the device's password was changed.
	PasswordChanged bool
	// Message explains the outcome.
	Message string
}

// FirmwareRequest asks for one step of a firmware update.
type FirmwareRequest struct {
	// PreparedJobID is the verified v2 download job; installation never infers
	// preparation from an unrelated job or an installed-version label.
	PreparedJobID string
	// TargetVersion is the version to update to, for example "0.1.35".
	TargetVersion string
	// Fresh asks for the cached update files to be removed before the version
	// is downloaded again.
	//
	// It is only allowed when no update is running.
	Fresh bool
	// Confirm must be ConfirmFirmwareUpdate(TargetVersion).
	Confirm Confirmation
}

// MonitorPhase says what a firmware monitor is waiting for.
type MonitorPhase int

const (
	// PhasePrepared waits until the device reports the requested version as
	// prepared and ready to install.
	PhasePrepared MonitorPhase = iota
	// PhaseInstalled waits until the device reports the requested version as
	// installed, confirmed against the device's own information.
	PhaseInstalled
)

// String returns a short, stable name for the phase.
func (p MonitorPhase) String() string {
	switch p {
	case PhasePrepared:
		return "prepared"
	case PhaseInstalled:
		return "installed"
	default:
		return "unknown"
	}
}

// Snapshot is the aggregate reading of a device's settings.
//
// A section that could not be read is left out and its reason is recorded in
// Errors. One service that is down never hides the others.
type Snapshot struct {
	// Device is the identifier of the device the snapshot belongs to.
	Device string
	// Info is the device's own information.
	Info *DeviceInfo
	// Resources is the raw answer of GET /api/v1/sys/status.
	//
	// It is kept raw on purpose: the typed reading of this route lives in
	// internal/device, and this package only needs to pass it on.
	Resources json.RawMessage
	// WiFi is the device's Wi-Fi status.
	WiFi *WiFiStatus
	// Account is the account's state, without the account's tokens.
	Account *AccountInfo
	// Errors holds the reason each unreadable section failed, keyed by the
	// section's name.
	Errors map[string]string
}

// flexInt is an integer the device may send as a number or as a string.
//
// The firmware is not consistent about this: some counters are numbers and
// some of the version fields are strings. Reading both keeps a quirk from
// turning a whole status read into a decode error.
type flexInt int64

// UnmarshalJSON reads a number or a numeric string.
func (f *flexInt) UnmarshalJSON(data []byte) error {
	text, _, err := numberText(data)
	if err != nil {
		return err
	}
	if text == "" {
		*f = 0
		return nil
	}
	// The device sends some of these counters as whole numbers and some as
	// numbers with a fraction, so the value is read as a number and then
	// rounded down.
	number, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return fmt.Errorf("devicectl: %q is not a number", text)
	}
	*f = flexInt(number)
	return nil
}

// Int returns the value as an int.
func (f flexInt) Int() int {
	return int(f)
}

// Int64 returns the value as an int64.
func (f flexInt) Int64() int64 {
	return int64(f)
}

// flexFloat is a number the device may send as a number or as a string.
type flexFloat float64

// UnmarshalJSON reads a number or a numeric string.
func (f *flexFloat) UnmarshalJSON(data []byte) error {
	text, _, err := numberText(data)
	if err != nil {
		return err
	}
	if text == "" {
		*f = 0
		return nil
	}
	number, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return fmt.Errorf("devicectl: %q is not a number", text)
	}
	*f = flexFloat(number)
	return nil
}

// Float returns the value as a float64.
func (f flexFloat) Float() float64 {
	return float64(f)
}

// flexBool is a boolean the device may send as a boolean, as a number or as
// a word.
type flexBool bool

// UnmarshalJSON reads a boolean, a number or a word.
func (f *flexBool) UnmarshalJSON(data []byte) error {
	text, _, err := numberText(data)
	if err != nil {
		return err
	}
	switch strings.ToLower(text) {
	case "":
		*f = false
		return nil
	case "1", "true", "yes":
		*f = true
		return nil
	case "0", "false", "no":
		*f = false
		return nil
	}
	return fmt.Errorf("devicectl: %q is not a boolean", text)
}

// Bool returns the value as a bool.
func (f flexBool) Bool() bool {
	return bool(f)
}

// numberText reads the text of a JSON number or string.
//
// The second answer says whether the value was quoted, so that a caller can
// tell a numeric string from a number.
func numberText(data []byte) (string, bool, error) {
	text := strings.TrimSpace(string(data))
	if text == "" || text == "null" {
		return "", false, nil
	}
	if strings.HasPrefix(text, `"`) {
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return "", true, err
		}
		return strings.TrimSpace(value), true, nil
	}
	return text, false, nil
}

func firstNonempty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
