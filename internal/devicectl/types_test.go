package devicectl

import (
	"encoding/json"
	"testing"
)

func TestValidateVersionHoldsTheVersionToTheDevicesShape(t *testing.T) {
	good := []string{"0.1.35", "1.0", "10.20.30.40", "0.1"}
	for _, version := range good {
		if err := ValidateVersion(version); err != nil {
			t.Fatalf("the version %q was refused: %v", version, err)
		}
	}
	bad := []string{
		"",
		"latest",
		"../reset",
		"0.1.35?bad=1",
		"0.1.35.40.50",
		"0.1.",
		".1.35",
		"v0.1.35",
		"0.1.35 ",
	}
	for _, version := range bad {
		if err := ValidateVersion(version); err == nil {
			t.Fatalf("the version %q was accepted", version)
		}
	}
}

func TestTheConfirmationsAreNotInterchangeable(t *testing.T) {
	wifi := ConfirmWiFiChange(WiFiActionSwitch)
	if !wifi.confirms(actionWiFiChange, WiFiActionSwitch.String()) {
		t.Fatal("the Wi-Fi confirmation does not confirm a Wi-Fi switch")
	}
	if wifi.confirms(actionWiFiChange, WiFiActionConnect.String()) {
		t.Fatal("the Wi-Fi confirmation confirms a Wi-Fi connect")
	}
	if wifi.confirms(actionDisplayName, "") {
		t.Fatal("the Wi-Fi confirmation confirms a display name")
	}
	if wifi.confirms(actionFirmwareUpdate, "0.1.35") {
		t.Fatal("the Wi-Fi confirmation confirms a firmware update")
	}

	firmware := ConfirmFirmwareUpdate("0.1.35")
	if !firmware.confirms(actionFirmwareUpdate, "0.1.35") {
		t.Fatal("the firmware confirmation does not confirm its own version")
	}
	if firmware.confirms(actionFirmwareUpdate, "0.1.36") {
		t.Fatal("the firmware confirmation confirms another version")
	}

	// The zero value confirms nothing.
	var empty Confirmation
	if empty.confirms(actionWiFiChange, "") {
		t.Fatal("the zero confirmation confirms something")
	}
}

func TestTheFlexibleNumbersReadBothShapes(t *testing.T) {
	var number flexInt
	if err := json.Unmarshal([]byte(`12`), &number); err != nil {
		t.Fatalf("the number was refused: %v", err)
	}
	if number.Int() != 12 {
		t.Fatalf("the number is %d", number.Int())
	}
	if err := json.Unmarshal([]byte(`"34"`), &number); err != nil {
		t.Fatalf("the string was refused: %v", err)
	}
	if number.Int() != 34 {
		t.Fatalf("the number is %d", number.Int())
	}
	if err := json.Unmarshal([]byte(`null`), &number); err != nil {
		t.Fatalf("the null was refused: %v", err)
	}
	if number.Int() != 0 {
		t.Fatalf("the number is %d", number.Int())
	}
	if err := json.Unmarshal([]byte(`"not a number"`), &number); err == nil {
		t.Fatal("a text that is not a number was accepted")
	}
}

func TestTheFlexibleBooleanReadsBothShapes(t *testing.T) {
	var flag flexBool
	for raw, want := range map[string]bool{
		`true`:    true,
		`false`:   false,
		`"true"`:  true,
		`"false"`: false,
		`1`:       true,
		`0`:       false,
		`null`:    false,
	} {
		if err := json.Unmarshal([]byte(raw), &flag); err != nil {
			t.Fatalf("the value %s was refused: %v", raw, err)
		}
		if flag.Bool() != want {
			t.Fatalf("the value %s is %v", raw, flag.Bool())
		}
	}
	if err := json.Unmarshal([]byte(`"maybe"`), &flag); err == nil {
		t.Fatal("a word that is not a boolean was accepted")
	}
}

func TestTheFirmwareStatesAreTheOnesTheDeviceReports(t *testing.T) {
	active := []string{
		FirmwareStatePreparing,
		FirmwareStateDownloading,
		FirmwareStateUpgrading,
		FirmwareStateInstalling,
		FirmwareStateRebooting,
	}
	for _, state := range active {
		if !firmwareActiveStates[state] {
			t.Fatalf("the state %q is not one that counts as running", state)
		}
	}
	for _, state := range []string{FirmwareStateIdle, FirmwareStatePrepared, FirmwareStateFailed, FirmwareStatePaused} {
		if firmwareActiveStates[state] {
			t.Fatalf("the state %q counts as running", state)
		}
	}
}
