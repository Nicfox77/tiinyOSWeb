package device

import (
	"bytes"
	"encoding/json"
)

// The payload shapes below were read off the reference Python client in
// ../ainode-pocket (pocket/device.py, pocket/apps.py) and the shapes it
// exercises in pocket/fake.py. The reference is Apache-2.0 licensed; the types
// here are an independent Go statement of the same wire facts, and no code was
// copied from it.
//
// Two rules hold for every struct in this file:
//
//   - Unknown fields are ignored. The device is firmware, and a newer firmware
//     may add fields to any of these objects. Decoding a payload with extra
//     keys must not fail, because a dashboard that breaks when the box is
//     updated is worse than one that shows the fields it knows about.
//   - A field whose *type* changed is a different matter. json.Unmarshal then
//     fails and the call reports KindDecode rather than inventing a value, so
//     a wrong number can never be shown as a right one.

// DeviceInfo is the answer of GET /api/v1/sys/device_info.
//
// Served by the management plane on port 80 with no virtual host header.
//
// The serial is the "sn" field here, while /device.json calls the same value
// "serial_number". Both names are recorded because the device uses both and
// neither is a typo.
type DeviceInfo struct {
	DeviceName         string `json:"device_name"`
	DeviceModelName    string `json:"device_model_name"`
	DeviceModelVersion string `json:"device_model_version"`
	TiinyOS            string `json:"tiiny_os"`
	Version            string `json:"version"`
	SerialNumber       string `json:"sn"`
	CPU                string `json:"cpu"`
	GPU                string `json:"gpu"`
	PeakInt8           string `json:"peak_int8"`
	RAM                string `json:"ram"`
	Storage            string `json:"storage"`
	Network            string `json:"network"`
}

// SystemStatus is the answer of GET /api/v1/sys/status.
//
// Served by the management plane on port 80 with no virtual host header.
//
// The device also sends a "gpu" block, and the reference client deliberately
// does not read it: on the firmware it was recorded against, that block is a
// placeholder. It is kept here as an opaque pair of strings so a caller can
// show it without this client taking a position on what it means.
//
// The "npus" array is the per-NPU memory and utilisation list. The reference
// reads the same array from /api/v1/npu/status instead, which carries more
// per device, so the two can disagree; neither is documented as a subset of
// the other.
type SystemStatus struct {
	CPU    CPUStatus    `json:"cpu"`
	Memory MemoryStatus `json:"memory"`
	Disk   DiskStatus   `json:"disk"`
	GPU    GPUStatus    `json:"gpu"`
	NPUs   []NPUUsage   `json:"npus"`
}

// CPUStatus is the processor part of a SystemStatus.
type CPUStatus struct {
	// TotalPercent is the whole-processor load.
	TotalPercent float64 `json:"total_percent"`
	// PerCorePercent has one entry per core.
	PerCorePercent []float64 `json:"per_core_percent"`
}

// MemoryStatus is the memory part of a SystemStatus.
type MemoryStatus struct {
	// UsagePercent is how full the memory is.
	UsagePercent float64 `json:"usage_percent"`
	// UsedBytes is the used memory. It has been reported as absent on some
	// firmware, in which case it is zero.
	UsedBytes int64 `json:"used_bytes"`
	// TotalBytes is the installed memory.
	TotalBytes int64 `json:"total_bytes"`
}

// DiskStatus is the storage part of a SystemStatus.
type DiskStatus struct {
	// UsedBytes is the used storage. This is the number the overview's
	// "storage used" summary wants.
	UsedBytes int64 `json:"used_bytes"`
	// TotalBytes is the total storage.
	TotalBytes int64 `json:"total_bytes"`
}

// GPUStatus is the graphics block of a SystemStatus.
//
// The reference client treats this block as a placeholder, so nothing here is
// interpreted beyond the two fields the device sends.
type GPUStatus struct {
	Name          string `json:"name"`
	MemoryTotalMB int64  `json:"memory_total_mb"`
}

// NPUUsage is one entry of the "npus" array of a SystemStatus.
type NPUUsage struct {
	// UtilizationPercent is how busy the NPU is.
	UtilizationPercent float64 `json:"utilization_percent"`
	// MemoryUsedMB is the memory the NPU has taken.
	MemoryUsedMB int64 `json:"mem_used_mb"`
	// MemoryTotalMB is the memory the NPU has.
	MemoryTotalMB int64 `json:"memory_total_mb"`
	// Name is the NPU's product name.
	Name string `json:"name"`
}

// ModelList is the answer of GET /api/v1/models/.
//
// The trailing slash on that path is not a typo and is not interchangeable
// with the bare path: the reference client and the reference device both use
// the trailing slash, and a path without it is a different request.
//
// This is an OpenAI-style list object, so the rows live under "data". The
// reference client also accepts a bare JSON array for the same path, which is
// what ModelList.UnmarshalJSON does.
type ModelList struct {
	// Object is the list marker, "list" on the recorded firmware.
	Object string `json:"object"`
	// Data holds the installed models.
	Data []Model `json:"data"`
}

// UnmarshalJSON accepts both shapes the reference recorded for this path: the
// OpenAI-style object with a "data" array, and a bare array of models.
func (l *ModelList) UnmarshalJSON(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		*l = ModelList{}
		return nil
	}
	if trimmed[0] == '[' {
		var rows []Model
		if err := json.Unmarshal(trimmed, &rows); err != nil {
			return err
		}
		*l = ModelList{Object: "list", Data: rows}
		return nil
	}
	type plain ModelList
	var out plain
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return err
	}
	*l = ModelList(out)
	return nil
}

// Model is one installed model.
//
// The device sends a lot of aliases for the same thing: "id", "model_id",
// "fullname" and "hf_repo_id" all carried the same value on the recorded
// firmware, and "name" and "display_name" both carried the short name. They
// are kept apart here rather than collapsed, because the device is free to
// make them differ and a caller may want to show exactly what it was given.
//
// The "size", "total_size" and "toolkit_size" fields are bytes.
//
// "params" is a label, not a number: it read "35B" and "35B-A3B" on the
// recorded firmware.
//
// "npu_usage" is in NPU units, and the device's NPU budget is a fixed 100
// units rather than a byte count.
type Model struct {
	Name         string   `json:"name"`
	Fullname     string   `json:"fullname"`
	ID           string   `json:"id"`
	ModelID      string   `json:"model_id"`
	DisplayName  string   `json:"display_name"`
	HFRepoID     string   `json:"hf_repo_id"`
	Type         string   `json:"type"`
	Capabilities []string `json:"capabilities"`
	Size         int64    `json:"size"`
	ToolkitSize  int64    `json:"toolkit_size"`
	RuntimeSize  int64    `json:"runtime_size"`
	TotalSize    int64    `json:"total_size"`
	Params       string   `json:"params"`
	Status       string   `json:"status"`
	// DownloadStatus repeats the download state, "downloaded" on the
	// recorded firmware.
	DownloadStatus string `json:"download_status"`
	// Progress is a percentage, 0 to 100.
	Progress float64 `json:"progress"`
	// NPUUsage is how many of the device's 100 NPU units the model costs.
	NPUUsage int64 `json:"npu_usage"`
	// Description is the model's own card text, which is long markdown on
	// real firmware. It is kept, but a caller that shows it should expect
	// more than a sentence.
	Description string `json:"desc"`
	// Input and Output are the device's two scalar words for what a model
	// consumes and produces, for example "Text" and "Image".
	Input  string `json:"input"`
	Output string `json:"output"`
}

// RunningModels is the answer of GET /api/v1/models/running.
//
// It has two halves: "running" is a flat list of model ids, and "instances"
// carries the per-model detail. The reference reads both, and they are kept
// apart here for the same reason.
//
// The detail half is nested one level deeper than the id half ("instances" ->
// "running" -> rows), which is the shape the device sends.
type RunningModels struct {
	// Running lists the ids of the models the NPU currently holds.
	Running []string `json:"running"`
	// Instances carries the per-model detail.
	Instances RunningInstances `json:"instances"`
}

// RunningInstances is the "instances" object of a RunningModels.
type RunningInstances struct {
	// Running holds one row per model the NPU currently holds.
	Running []RunningInstance `json:"running"`
}

// RunningInstance is one loaded model.
//
// "status" is what tells a model that is still coming up from one that will
// answer: the device reports "loading" while a model is starting and
// "running" once it is up.
//
// "port" is the loopback port the model is served on, and "instance_id"
// identifies the running instance, which is not the same string as the model
// id.
type RunningInstance struct {
	ModelID      string   `json:"model_id"`
	InstanceID   string   `json:"instance_id"`
	DisplayName  string   `json:"display_name"`
	Type         string   `json:"type"`
	Capabilities []string `json:"capabilities"`
	Status       string   `json:"status"`
	Port         int      `json:"port"`
	NPUUsage     int64    `json:"npu_usage"`
	Input        string   `json:"input"`
	Output       string   `json:"output"`
	// Progress is a percentage, 0 to 100.
	Progress float64 `json:"progress"`
}

// NPUUnits is the answer of GET /api/v1/models/npu/status.
//
// The budget is 100 units on the recorded firmware, and it is a memory
// residency figure, not bytes and not a compute reservation.
//
// One behaviour worth knowing: reading this endpoint is what advances a load
// that the device has accepted but is still starting. The device reports a
// model that was going to be rolled back only here.
type NPUUnits struct {
	// Total is the whole budget, 100 on the recorded firmware.
	Total int64 `json:"npu_total"`
	// Used is the part of the budget that loaded models take.
	Used int64 `json:"npu_used"`
	// Available is what is left.
	Available int64 `json:"npu_available"`
	// Models lists the models currently charged against the budget.
	Models []NPUUnitModel `json:"models"`
}

// NPUUnitModel is one model charged against the NPU budget.
type NPUUnitModel struct {
	ModelID    string `json:"model_id"`
	InstanceID string `json:"instance_id"`
	Status     string `json:"status"`
	// NPUUsage is how many units this model takes.
	NPUUsage int64 `json:"npu_usage"`
}

// NPUStatusResponse is the answer of GET /api/v1/npu/status.
//
// "temp_c" and "power_w" are declared by the device's own documentation and
// have never been seen with a value: on the recorded firmware they were
// present and null. They are pointers here so that "not reported" stays
// distinguishable from "zero degrees", which is the difference between an
// honest card and a lie.
//
// The "occupants" array names what is using the NPU.
type NPUStatusResponse struct {
	// HMSMIAvailable reports whether the vendor's own NPU management
	// interface is present.
	HMSMIAvailable bool `json:"hm_smi_available"`
	// Devices lists the NPU devices themselves.
	Devices []NPUDevice `json:"devices"`
	// CPU is the processor load the device reports on this surface.
	CPU NPUCPU `json:"cpu"`
	// Memory is the memory load the device reports on this surface.
	Memory NPUMemory `json:"memory"`
	// Occupants names what is holding the NPU.
	Occupants []NPUOccupant `json:"occupants"`
	// NPU is the NPU's own state.
	NPU NPUSummary `json:"npu"`
}

// NPUDevice is one NPU device.
type NPUDevice struct {
	DeviceID int `json:"device_id"`
	// UtilPercent is how busy the device is.
	UtilPercent float64 `json:"util_percent"`
	// MemUsedMB and MemTotalMB are megabytes.
	MemUsedMB  float64 `json:"mem_used_mb"`
	MemTotalMB float64 `json:"mem_total_mb"`
	// TempC is nil when the firmware does not report a temperature.
	TempC *float64 `json:"temp_c"`
	// PowerW is nil when the firmware does not report a power draw.
	PowerW *float64 `json:"power_w"`
	// Model is the NPU's product name.
	Model string `json:"model"`
	// SN is the device serial.
	SN string `json:"sn"`
	// BDF is the PCI address, nil when the NPU is not on a PCI bus.
	BDF *string `json:"bdf"`
}

// NPUCPU is the processor load on the NPU surface.
type NPUCPU struct {
	TotalPercent float64 `json:"total_percent"`
}

// NPUMemory is the memory load on the NPU surface.
type NPUMemory struct {
	UsagePercent float64 `json:"usage_percent"`
}

// NPUOccupant is something holding the NPU.
type NPUOccupant struct {
	AppID string `json:"app_id"`
	// ActivateModel lists the models this occupant has loaded.
	ActivateModel []string `json:"activate_model"`
}

// NPUSummary is the NPU's own state.
type NPUSummary struct {
	Status        string `json:"status"`
	StatusMessage string `json:"status_message"`
}

// AppService is one entry of GET /api/services.
//
// This is the device's own Docker service registry, reached on the management
// port behind the app-manager virtual host.
//
// The device sends more per service than this, including the compose file the
// service was created from. That is deliberately not decoded here: a compose
// file is large, it is not what a read-only console shows, and reading it
// would put deployment data into a page that has no business showing it.
type AppService struct {
	// ID is the service's identifier, lower case letters, digits, underscore
	// and dash.
	ID string `json:"id"`
	// Name is the service's display name.
	Name string `json:"name"`
	// Status is the runtime state, for example "running" or "stopped".
	Status string `json:"status"`
	// Description is the service's description.
	Description string `json:"description"`
}

// AppResourceUsage is one row of GET /api/services/resource-usage.
//
// The snapshot is allowed to be incomplete. A service that is not running has
// no row, so a missing row means "no numbers for this service", never "no
// such service".
type AppResourceUsage struct {
	// ServiceID names the service this row belongs to.
	ServiceID string `json:"service_id"`
	// Status is the runtime state, when the snapshot carries one.
	Status string `json:"status"`
	// TotalMemoryUsageBytes is the container's memory use.
	TotalMemoryUsageBytes int64 `json:"total_memory_usage_bytes"`
	// TotalCPUPercent is the container's CPU use. The device reports Docker
	// CPU percentages as they are, so 0.02 means 0.02 percent and is not
	// scaled here.
	TotalCPUPercent float64 `json:"total_cpu_percent"`
}

// AppUsageList accepts both shapes recorded for GET /api/services/resource-usage.
//
// The reference app client reads a bare JSON array. The reference deployment
// script reads the same path as either an array or an object with the rows
// under "data", which is the shape other device endpoints use. Both are
// accepted here, because the two references disagree and neither is known to
// be the whole truth.
type AppUsageList []AppResourceUsage

// UnmarshalJSON accepts the array shape and the "data" wrapper shape.
func (l *AppUsageList) UnmarshalJSON(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		*l = nil
		return nil
	}
	if trimmed[0] == '[' {
		var rows []AppResourceUsage
		if err := json.Unmarshal(trimmed, &rows); err != nil {
			return err
		}
		*l = rows
		return nil
	}
	var wrapper struct {
		Data []AppResourceUsage `json:"data"`
	}
	if err := json.Unmarshal(trimmed, &wrapper); err != nil {
		return err
	}
	*l = wrapper.Data
	return nil
}

// DeviceIdentity is the answer of GET /device.json.
//
// Served by the discovery service on its own port, unauthenticated. It is the
// only surface that can be read before a bearer key is known.
//
// The discovery token the device also advertises is deliberately not decoded
// here. This client never uses the UDP discovery path, and there is no reason
// to hold a token that starts a discovery handshake.
//
// The "ipv4_addresses" list is how one device is known to be reachable on more
// than one network at once: a fixed USB link and a DHCP LAN address.
type DeviceIdentity struct {
	SchemaVersion string `json:"schema_version"`
	DeviceName    string `json:"device_name"`
	DeviceID      string `json:"device_id"`
	// SerialNumber is the stable identifier of the device.
	SerialNumber string `json:"serial_number"`
	Hostname     string `json:"hostname"`
	// Transport names the network planes the device is on, "lan" and "usb".
	Transport []string `json:"transport"`
	// Service describes the discovery service itself.
	Service DeviceServiceInfo `json:"service"`
	// Backend describes where the device's own web interface lives.
	Backend DeviceBackendInfo `json:"backend"`
	// USB describes the USB gadget link.
	USB DeviceUSBInfo `json:"usb"`
	// IPv4Addresses lists one entry per reachable IPv4 plane.
	IPv4Addresses []IPv4Address `json:"ipv4_addresses"`
	// IPv6Addresses lists one entry per reachable IPv6 plane.
	IPv6Addresses []IPv6Address `json:"ipv6_addresses"`
}

// DeviceServiceInfo describes the discovery service.
type DeviceServiceInfo struct {
	InstanceName string `json:"instance_name"`
	DNSSD        string `json:"dns_sd"`
	HTTPPort     int    `json:"http_port"`
	HTTPPath     string `json:"http_path"`
	// UDPPort is the discovery port. This client does not use UDP
	// discovery, so nothing here reads it.
	UDPPort int `json:"udp_discovery_port"`
}

// DeviceBackendInfo describes where the device's own web interface lives.
type DeviceBackendInfo struct {
	Scheme string `json:"scheme"`
	Port   int    `json:"port"`
	Path   string `json:"path"`
}

// DeviceUSBInfo describes the USB gadget link.
//
// The network field carries a prefix length, for example "192.0.2.0/30".
type DeviceUSBInfo struct {
	Interface string `json:"interface"`
	Active    int    `json:"active"`
	Network   string `json:"network"`
	DeviceIP  string `json:"device_ip"`
	HostIP    string `json:"host_ip"`
	// LinkLocalIPv6 is the device's link local address.
	LinkLocalIPv6 string `json:"link_local_ipv6"`
	// IPv6Addresses lists the device's IPv6 addresses on this link.
	IPv6Addresses []string `json:"ipv6_addresses"`
	// DeviceMAC and HostMAC are the link's hardware addresses.
	DeviceMAC string `json:"device_mac"`
	HostMAC   string `json:"host_mac"`
}

// IPv4Address is one IPv4 plane.
type IPv4Address struct {
	Interface string `json:"interface"`
	Address   string `json:"address"`
}

// IPv6Address is one IPv6 plane.
type IPv6Address struct {
	Interface string `json:"interface"`
	Address   string `json:"address"`
	// Scope is "link" or "global".
	Scope string `json:"scope"`
}
