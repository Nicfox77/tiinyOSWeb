package main

import (
	"pocket-console/internal/devicectl"
	"testing"
)

func TestPreviewGuard(t *testing.T) {
	info := &devicectl.DeviceInfo{DeviceModelName: "Tiiny Pocket"}
	state := devicectl.FirmwareStatus{V2: true, Reachable: true, State: devicectl.FirmwareStateIdle, CurrentVersion: "0.1.62", VerifiedInstalled: "0.1.62"}
	if !supportedPreview(info, &state) {
		t.Fatal("expected idle supported device")
	}
	for _, change := range []func(*devicectl.FirmwareStatus){
		func(s *devicectl.FirmwareStatus) { s.JobID = "active" },
		func(s *devicectl.FirmwareStatus) { s.VerifiedInstalled = "" },
		func(s *devicectl.FirmwareStatus) { s.State = devicectl.FirmwareStatePreparing },
		func(s *devicectl.FirmwareStatus) { s.CurrentVersion = "0.1.63" },
		func(s *devicectl.FirmwareStatus) { s.Reachable = false },
	} {
		bad := state
		change(&bad)
		if supportedPreview(info, &bad) {
			t.Fatal(bad)
		}
	}
}
