package devicectl

import "strings"

// The commands a confirmation can be for.
//
// Each one is a separate value on purpose: a confirmation for one command
// must not unlock another.
const (
	actionWiFiChange     = "wifi-change"
	actionDisplayName    = "display-name"
	actionPasswordChange = "password-change"
	actionFirmwareUpdate = "firmware-update"
)

// Confirmation is an explicit acknowledgement that the caller has read what a
// command will do to the device.
//
// The zero value confirms nothing, and the fields are unexported, so the only
// way to have one is to name the change out loud through one of the
// constructors below. A confirmation is tied to one command and, where the
// command names a subject, to that subject too: the confirmation for a Wi-Fi
// change names the action, and the confirmation for a firmware update names
// the version.
//
// This is the package's answer to a question the reference interface asks the
// owner with a dialog before it switches the radio off, changes the device
// password or installs an update. The caller has to say that it means it.
type Confirmation struct {
	// action names the command this confirmation is for.
	action string
	// detail names the subject of the command, when it has one.
	detail string
}

// ConfirmWiFiChange acknowledges a change to the device's Wi-Fi settings.
//
// The action has to be named, so that a confirmation for switching the radio
// off cannot be spent on joining a network.
func ConfirmWiFiChange(action WiFiAction) Confirmation {
	return Confirmation{action: actionWiFiChange, detail: action.String()}
}

// ConfirmDisplayName acknowledges a change to the device's display name.
func ConfirmDisplayName() Confirmation {
	return Confirmation{action: actionDisplayName}
}

// ConfirmPasswordChange acknowledges a change to the device's password.
//
// The owner is told to store the new password before it is changed, because
// the device will ask for it the next time it is unlocked.
func ConfirmPasswordChange() Confirmation {
	return Confirmation{action: actionPasswordChange}
}

// ConfirmFirmwareUpdate acknowledges an update of the device's firmware to
// the named version.
//
// The version has to be named, so that the confirmation cannot be spent on a
// different version than the one that is installed.
func ConfirmFirmwareUpdate(version string) Confirmation {
	return Confirmation{action: actionFirmwareUpdate, detail: version}
}

// confirms reports whether this confirmation is the one a command needs.
func (c Confirmation) confirms(action, detail string) bool {
	if c.action != action {
		return false
	}
	if detail == "" {
		return true
	}
	return c.detail == detail
}

// checkConfirmation refuses a command whose confirmation does not match.
//
// The refusal happens here, before anything is sent, so a caller that forgot
// to confirm does not change the device.
func checkConfirmation(op, action, detail string, confirm Confirmation) error {
	if confirm.confirms(action, detail) {
		return nil
	}
	return unconfirmedError(op, "the caller did not confirm this command, so nothing was sent to the device")
}

// WiFiAction names one of the changes the device's Wi-Fi service serves.
type WiFiAction int

const (
	// WiFiActionNone is the zero value: no action was named. A request that
	// carries it is refused.
	WiFiActionNone WiFiAction = iota
	// WiFiActionSwitch turns the Wi-Fi radio on or off.
	WiFiActionSwitch
	// WiFiActionConnect joins a network.
	WiFiActionConnect
	// WiFiActionDisconnect leaves the network it is on.
	WiFiActionDisconnect
)

// String returns a short, stable name for the action.
func (a WiFiAction) String() string {
	switch a {
	case WiFiActionSwitch:
		return "switch"
	case WiFiActionConnect:
		return "connect"
	case WiFiActionDisconnect:
		return "disconnect"
	default:
		return "none"
	}
}

// endpoint returns the route the device serves the action on.
//
// The routes are the ones the reference client calls. Nothing here is
// invented: an action the reference does not serve has no route.
func (a WiFiAction) endpoint() string {
	switch a {
	case WiFiActionSwitch:
		return pathWiFiSwitch
	case WiFiActionConnect:
		return pathWiFiConnect
	case WiFiActionDisconnect:
		return pathWiFiDisconnect
	default:
		return ""
	}
}

// trimmedSSID returns the network name without surrounding space.
func trimmedSSID(ssid string) string {
	return strings.TrimSpace(ssid)
}
