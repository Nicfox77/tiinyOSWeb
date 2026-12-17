package device

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// loadFixture reads a fixture and decodes it into out.
func loadFixture(t *testing.T, name string, out any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("reading the %s fixture: %v", name, err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("decoding the %s fixture: %v", name, err)
	}
}

func TestDeviceInfoFixtureDecodes(t *testing.T) {
	var info DeviceInfo
	loadFixture(t, "device_info.json", &info)

	if got, want := info.DeviceName, "example-pocket"; got != want {
		t.Errorf("device name = %q, want %q", got, want)
	}
	if got, want := info.SerialNumber, "EXAMPLE0000000001"; got != want {
		t.Errorf("serial = %q, want %q", got, want)
	}
	if got, want := info.TiinyOS, "0.1.33"; got != want {
		t.Errorf("tiiny os = %q, want %q", got, want)
	}
	if got, want := info.CPU, "12-core ARMv9.2"; got != want {
		t.Errorf("cpu = %q, want %q", got, want)
	}
}

func TestSystemStatusFixtureDecodes(t *testing.T) {
	var status SystemStatus
	loadFixture(t, "system_status.json", &status)

	if got, want := status.CPU.TotalPercent, 7.5; got != want {
		t.Errorf("cpu total = %v, want %v", got, want)
	}
	if got, want := len(status.CPU.PerCorePercent), 12; got != want {
		t.Errorf("per core count = %d, want %d", got, want)
	}
	if got, want := status.Memory.UsagePercent, 22.0; got != want {
		t.Errorf("memory usage = %v, want %v", got, want)
	}
	if got, want := status.Disk.UsedBytes, int64(160000000000); got != want {
		t.Errorf("disk used = %d, want %d", got, want)
	}
	if got, want := status.Disk.TotalBytes, int64(934000000000); got != want {
		t.Errorf("disk total = %d, want %d", got, want)
	}
	if got, want := len(status.NPUs), 1; got != want {
		t.Fatalf("npu count = %d, want %d", got, want)
	}
	if got, want := status.NPUs[0].MemoryTotalMB, int64(49024); got != want {
		t.Errorf("npu memory = %d, want %d", got, want)
	}
}

func TestModelsFixtureDecodes(t *testing.T) {
	var models ModelList
	loadFixture(t, "models.json", &models)

	if got, want := models.Object, "list"; got != want {
		t.Errorf("object = %q, want %q", got, want)
	}
	if got, want := len(models.Data), 2; got != want {
		t.Fatalf("model count = %d, want %d", got, want)
	}

	chat := models.Data[0]
	if got, want := chat.ModelID, "example-org/Example-Chat-8B"; got != want {
		t.Errorf("model id = %q, want %q", got, want)
	}
	if got, want := chat.Fullname, "example-org/Example-Chat-8B"; got != want {
		t.Errorf("fullname = %q, want %q", got, want)
	}
	if got, want := chat.DisplayName, "Example-Chat-8B"; got != want {
		t.Errorf("display name = %q, want %q", got, want)
	}
	if got, want := chat.Params, "8B"; got != want {
		t.Errorf("params = %q, want %q", got, want)
	}
	if got, want := chat.Size, int64(16000000000); got != want {
		t.Errorf("size = %d, want %d", got, want)
	}
	if got, want := chat.NPUUsage, int64(20); got != want {
		t.Errorf("npu usage = %d, want %d", got, want)
	}
	if got, want := len(chat.Capabilities), 1; got != want {
		t.Fatalf("capability count = %d, want %d", got, want)
	}
	if got, want := chat.Capabilities[0], "main"; got != want {
		t.Errorf("capability = %q, want %q", got, want)
	}
	if got, want := chat.Status, "downloaded"; got != want {
		t.Errorf("status = %q, want %q", got, want)
	}

	embedding := models.Data[1]
	if got, want := embedding.Capabilities[0], "embedding"; got != want {
		t.Errorf("capability = %q, want %q", got, want)
	}
}

func TestRunningModelsFixtureDecodes(t *testing.T) {
	var running RunningModels
	loadFixture(t, "running_models.json", &running)

	if got, want := len(running.Running), 1; got != want {
		t.Fatalf("running count = %d, want %d", got, want)
	}
	if got, want := running.Running[0], "example-org/Example-Chat-8B"; got != want {
		t.Errorf("running id = %q, want %q", got, want)
	}
	if got, want := len(running.Instances.Running), 1; got != want {
		t.Fatalf("instance count = %d, want %d", got, want)
	}
	instance := running.Instances.Running[0]
	if got, want := instance.Status, "running"; got != want {
		t.Errorf("status = %q, want %q", got, want)
	}
	if got, want := instance.InstanceID, "example-instance-0001"; got != want {
		t.Errorf("instance id = %q, want %q", got, want)
	}
	if got, want := instance.Port, 9098; got != want {
		t.Errorf("port = %d, want %d", got, want)
	}
	if got, want := instance.NPUUsage, int64(20); got != want {
		t.Errorf("npu usage = %d, want %d", got, want)
	}
}

func TestNPUUnitsFixtureDecodes(t *testing.T) {
	var units NPUUnits
	loadFixture(t, "npu_units.json", &units)

	if got, want := units.Total, int64(100); got != want {
		t.Errorf("total = %d, want %d", got, want)
	}
	if got, want := units.Used, int64(20); got != want {
		t.Errorf("used = %d, want %d", got, want)
	}
	if got, want := units.Available, int64(80); got != want {
		t.Errorf("available = %d, want %d", got, want)
	}
	if got, want := len(units.Models), 1; got != want {
		t.Fatalf("model count = %d, want %d", got, want)
	}
	if got, want := units.Models[0].ModelID, "example-org/Example-Chat-8B"; got != want {
		t.Errorf("model id = %q, want %q", got, want)
	}
}

func TestNPUStatusFixtureDecodes(t *testing.T) {
	var status NPUStatusResponse
	loadFixture(t, "npu_status.json", &status)

	if !status.HMSMIAvailable {
		t.Error("hm smi available must be true")
	}
	if got, want := len(status.Devices), 1; got != want {
		t.Fatalf("device count = %d, want %d", got, want)
	}
	device := status.Devices[0]
	if got, want := device.MemTotalMB, float64(49024); got != want {
		t.Errorf("memory total = %g, want %g", got, want)
	}
	// The firmware declares a temperature and a power draw and sends them
	// null, so a nil pointer is the honest reading.
	if device.TempC != nil {
		t.Errorf("temperature = %v, want nil", *device.TempC)
	}
	if device.PowerW != nil {
		t.Errorf("power = %v, want nil", *device.PowerW)
	}
	if device.BDF != nil {
		t.Errorf("bdf = %v, want nil", *device.BDF)
	}
	if got, want := len(status.Occupants), 1; got != want {
		t.Fatalf("occupant count = %d, want %d", got, want)
	}
	if got, want := status.Occupants[0].AppID, "example-console"; got != want {
		t.Errorf("app id = %q, want %q", got, want)
	}
	if got, want := status.NPU.Status, "ready"; got != want {
		t.Errorf("npu status = %q, want %q", got, want)
	}
}

func TestAppsFixtureDecodes(t *testing.T) {
	var apps []AppService
	loadFixture(t, "apps.json", &apps)

	if got, want := len(apps), 2; got != want {
		t.Fatalf("app count = %d, want %d", got, want)
	}
	if got, want := apps[0].ID, "example-chat"; got != want {
		t.Errorf("id = %q, want %q", got, want)
	}
	if got, want := apps[0].Name, "Example Chat"; got != want {
		t.Errorf("name = %q, want %q", got, want)
	}
	if got, want := apps[0].Status, "running"; got != want {
		t.Errorf("status = %q, want %q", got, want)
	}
	if got, want := apps[1].Status, "stopped"; got != want {
		t.Errorf("status = %q, want %q", got, want)
	}
}

func TestAppResourceUsageFixtureDecodes(t *testing.T) {
	var usage AppUsageList
	loadFixture(t, "app_resource_usage.json", &usage)

	if got, want := len(usage), 1; got != want {
		t.Fatalf("row count = %d, want %d", got, want)
	}
	if got, want := usage[0].ServiceID, "example-chat"; got != want {
		t.Errorf("service id = %q, want %q", got, want)
	}
	if got, want := usage[0].TotalMemoryUsageBytes, int64(104857600); got != want {
		t.Errorf("memory = %d, want %d", got, want)
	}
	if got, want := usage[0].TotalCPUPercent, 1.5; got != want {
		t.Errorf("cpu = %v, want %v", got, want)
	}
}

func TestDeviceJSONFixtureDecodes(t *testing.T) {
	var identity DeviceIdentity
	loadFixture(t, "device.json", &identity)

	if got, want := identity.SerialNumber, "EXAMPLE0000000001"; got != want {
		t.Errorf("serial = %q, want %q", got, want)
	}
	if got, want := identity.DeviceName, "example-pocket"; got != want {
		t.Errorf("device name = %q, want %q", got, want)
	}
	if got, want := len(identity.Transport), 2; got != want {
		t.Errorf("transport count = %d, want %d", got, want)
	}
	if got, want := len(identity.IPv4Addresses), 2; got != want {
		t.Fatalf("address count = %d, want %d", got, want)
	}
	if got, want := identity.IPv4Addresses[0].Interface, "usb0"; got != want {
		t.Errorf("interface = %q, want %q", got, want)
	}
	if got, want := identity.USB.Network, "192.0.2.0/30"; got != want {
		t.Errorf("usb network = %q, want %q", got, want)
	}
	if got, want := identity.Service.HTTPPort, 39218; got != want {
		t.Errorf("http port = %d, want %d", got, want)
	}
}

func TestNPUFractionalMemory(t *testing.T) {
	var status NPUStatusResponse
	if err := json.Unmarshal([]byte(`{"devices":[{"mem_used_mb":100.5,"mem_total_mb":49024.0,"util_percent":7.5}]}`), &status); err != nil || len(status.Devices) != 1 || status.Devices[0].MemUsedMB != 100.5 {
		t.Fatalf("fractional memory: %v", err)
	}
}
