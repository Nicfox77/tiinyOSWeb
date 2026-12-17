package webui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"pocket-console/internal/device"
)

type liveFake struct {
	fail       string
	incomplete bool
}

func (f liveFake) err(op string) error {
	if f.fail == op {
		return errors.New("API unavailable")
	}
	return nil
}
func (f liveFake) DeviceInfo(context.Context) (*device.DeviceInfo, error) {
	name := "Real device"
	if f.incomplete {
		name = ""
	}
	return &device.DeviceInfo{DeviceName: name}, f.err("identity")
}
func (f liveFake) SystemStatus(context.Context) (*device.SystemStatus, error) {
	return &device.SystemStatus{Memory: device.MemoryStatus{TotalBytes: 32 << 30, UsagePercent: 50}, Disk: device.DiskStatus{TotalBytes: 1 << 40, UsedBytes: 8 << 30}}, f.err("status")
}
func (f liveFake) Models(context.Context) (*device.ModelList, error) {
	return &device.ModelList{Object: "list", Data: []device.Model{{ID: "real/model", Name: "Real model", Size: 2 << 30}}}, f.err("models")
}
func (f liveFake) RunningModels(context.Context) (*device.RunningModels, error) {
	return &device.RunningModels{Running: []string{"real/model"}}, f.err("running")
}
func (f liveFake) Apps(context.Context) ([]device.AppService, error) {
	return []device.AppService{{ID: "real-app", Name: "Real app", Status: "unknown"}, {ID: "stopped", Status: "stopped"}}, f.err("apps")
}
func (f liveFake) AppResourceUsage(context.Context) ([]device.AppResourceUsage, error) {
	return []device.AppResourceUsage{{ServiceID: "real-app", Status: "running", TotalCPUPercent: 0.02, TotalMemoryUsageBytes: 64 << 20}}, f.err("usage")
}
func TestLiveSnapshot(t *testing.T) {
	s, e := NewLiveProvider(liveFake{}, "127.0.0.1").Snapshot(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	if s.Source != "live" || s.Device.Name != "Real device" || s.Models[0].Status != "loaded" || s.Apps[0].CPU != "0.02 %" || s.Apps[1].Memory != "Not reported" || s.Device.MemoryUsed != "16.0 GiB" {
		t.Fatalf("incorrect live snapshot: %+v", s)
	}
	if len(s.Interfaces) != 0 || len(s.DNS) != 0 || s.Device.Uptime != "Not reported" {
		t.Fatal("invented unavailable metrics")
	}
	if strings.Contains(s.Device.Serial, "SAMPLE") {
		t.Fatal("sample identity leaked")
	}
}
func TestLiveFailsClosedForEverySurface(t *testing.T) {
	for _, surface := range []string{"identity", "status", "models", "running", "apps", "usage"} {
		t.Run(surface, func(t *testing.T) {
			s, e := NewLiveProvider(liveFake{fail: surface}, "127.0.0.1").Snapshot(context.Background())
			if e == nil || s.Device.Status == "online" || s.Source == SourceSample {
				t.Fatalf("unavailable API got healthy snapshot: %+v %v", s, e)
			}
		})
	}
	if _, e := NewLiveProvider(liveFake{incomplete: true}, "127.0.0.1").Snapshot(context.Background()); e == nil {
		t.Fatal("empty identity became online")
	}
}

type identifiedFake struct{ liveFake }

func (identifiedFake) DeviceJSON(context.Context) (*device.DeviceIdentity, error) {
	return &device.DeviceIdentity{Hostname: "device-host", SerialNumber: "real-serial", USB: device.DeviceUSBInfo{Active: 1, DeviceIP: "192.0.2.1"}, IPv4Addresses: []device.IPv4Address{{Interface: "usb0", Address: "192.0.2.1"}, {Interface: "wlan0", Address: "198.51.100.7"}}}, nil
}
func TestLiveNetworkUsesDeviceIdentityOnly(t *testing.T) {
	s, e := NewLiveProvider(identifiedFake{}, "127.0.0.1").Snapshot(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	if s.Device.IPAddress != "192.0.2.1" || s.Device.Hostname != "device-host" || s.Device.Serial != "real-serial" || len(s.Interfaces) != 2 {
		t.Fatalf("identity missing: %+v", s)
	}
	for _, i := range s.Interfaces {
		if i.State != "Address reported" || i.MTU != "Not reported" || strings.Contains(i.Address, "/24") {
			t.Fatal("invented network measurements", i)
		}
	}
}

type runtimeFake struct {
	liveFake
	unavailable bool
}

func (f runtimeFake) Apps(context.Context) ([]device.AppService, error) {
	return []device.AppService{{ID: "real-app", Name: "Real app", Status: "error"}}, nil
}
func (f runtimeFake) AppRuntime(context.Context, string) (string, error) {
	if f.unavailable {
		return "", errors.New("runtime API unavailable")
	}
	return "running", nil
}
func TestLiveUsesRuntimeEvidenceForStaleServiceRecordAndFailsClosed(t *testing.T) {
	for _, unavailable := range []bool{false, true} {
		s, e := NewLiveProvider(runtimeFake{unavailable: unavailable}, "127.0.0.1").Snapshot(context.Background())
		if e != nil {
			t.Fatal(e)
		}
		want := "running"
		if unavailable {
			want = "unknown"
		}
		if s.Apps[0].Status != want || s.Apps[0].StatusNote == "" {
			t.Fatalf("runtime state fabricated or mismatch hidden: %+v", s.Apps[0])
		}
	}
}
