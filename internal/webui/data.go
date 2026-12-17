// Package webui implements the Pocket Console browser prototype.
//
// The package renders server-side HTML with net/http and html/templates and
// serves a small set of embedded static assets. It never talks to a physical
// Tiiny Pocket: every value rendered by this package comes from a Provider.
//
// Two providers exist today:
//
//   - SampleProvider returns a fixed, clearly labelled sample snapshot. It is
//     the only provider wired into the prototype binary, and the UI marks every
//     value it renders as sample data.
//   - The read-only device adapter (internal/device, a separate worker lane)
//     is expected to satisfy the same Provider interface later. Nothing in
//     this package needs to change when it lands: the adapter only has to
//     return a Snapshot.
//
// No Provider in this package performs state-changing device operations, and
// the HTTP surface exposes no administrative actions.
package webui

import (
	"context"
	"time"
)

// DeviceInfo is the read-only identity and health of a single device.
type DeviceInfo struct {
	Name         string
	Product      string
	Status       string
	IPAddress    string
	IPv6Address  string
	Hostname     string
	Uptime       string
	UptimeSince  string
	OS           string
	Architecture string
	Firmware     string
	Serial       string
	CPU          string
	MemoryTotal  string
	MemoryUsed   string
	StorageTotal string
	StorageUsed  string
	Temperature  string
	LastSeen     string
	Location     string
}

// ModelInfo describes one locally available model file.
type ModelInfo struct {
	Name     string
	Size     string
	Format   string
	Quant    string
	Status   string
	Modified string
	Runtime  string
}

// AppInfo describes one installed application (container service).
type AppInfo struct {
	StatusNote string
	ID         string
	Name       string
	Image      string
	Version    string
	Status     string
	Ports      string
	CPU        string
	Memory     string
	Installed  string
}

// InterfaceInfo describes one network interface.
//
// The Kind names what the interface is, not what it looks like. The Tiiny
// Pocket has no Ethernet port, so there is no "Ethernet" kind: the wired
// looking interface on the device is a virtual USB network gadget.
type InterfaceInfo struct {
	Name    string
	Address string
	Kind    string
	State   string
	MTU     string
}

// LinkInfo describes one way of reaching the device over the network.
//
// The Tiiny Pocket has no Ethernet port. It is reached either over the USB
// network gadget, which is a direct link between the computer and the device,
// or over Wi-Fi, which works from any browser on the same network once the
// console is installed on the Pocket.
type LinkInfo struct {
	// Name is the short label for the link, for example "USB network".
	Name string
	// Address is the address the device answers on for this link.
	Address string
	// Summary explains the link in one or two plain sentences.
	Summary string
}

// Snapshot is the complete read-only picture of one device at one point in
// time. The web layer renders it; it never mutates it.
type Snapshot struct {
	Device     DeviceInfo
	Models     []ModelInfo
	Apps       []AppInfo
	Interfaces []InterfaceInfo
	// Links describes how the device can be reached. The list carries the
	// explanation of every link, so the interface table stays a plain
	// read-only list of addresses.
	Links   []LinkInfo
	DNS     []string
	Gateway string
	// Source records where the snapshot came from. The UI renders a visible
	// "sample" marker for anything that is not a live device read.
	Source string
	// CapturedAt is the time the provider produced the snapshot.
	CapturedAt time.Time
}

// Provider supplies read-only device state to the web layer.
type Provider interface {
	// Snapshot returns the current read-only state of the device.
	Snapshot(ctx context.Context) (Snapshot, error)
	// Describe returns a short human readable name for the data source, used
	// in the UI to state plainly where the numbers come from.
	Describe() string
}

// SourceSample is the Source value used by SampleProvider.
const SourceSample = "sample"

// SampleProvider returns a fixed sample snapshot.
//
// The values are deliberately plausible but they are still labelled as
// samples: the addresses sit in RFC 1918 space and mirror the reference
// setup, the serial is prefixed SAMPLE-, and the source is reported as
// SourceSample so the interface can label it.
type SampleProvider struct{}

// NewSampleProvider returns a Provider that serves labelled sample data.
func NewSampleProvider() *SampleProvider { return &SampleProvider{} }

// Describe implements Provider.
func (SampleProvider) Describe() string {
	return "Sample data (no device connected)"
}

// Snapshot implements Provider.
func (SampleProvider) Snapshot(context.Context) (Snapshot, error) {
	return SampleSnapshot(), nil
}

// SampleSnapshot returns the canonical sample snapshot used by the prototype.
//
// It is a function rather than a package variable so callers cannot mutate
// shared state, and so every call returns an independent copy.
//
// The values are deliberately plausible but they are still sample values: the
// serial is prefixed SAMPLE-, the source is reported as SourceSample so the
// interface can label it, and the addresses mirror the addresses of the
// reference setup so the console shows the shape of a real device. The USB
// link and the Wi-Fi link use the addresses from that reference, as
// illustrations only, and they are labelled as samples everywhere they are
// rendered.
func SampleSnapshot() Snapshot {
	return Snapshot{
		Source:     SourceSample,
		CapturedAt: time.Date(2026, time.October, 19, 9, 30, 0, 0, time.UTC),
		Device: DeviceInfo{
			Name:         "Tiiny Pocket",
			Product:      "Pocket Labs — Tiiny Pocket (sample target)",
			Status:       "online",
			IPAddress:    "198.51.100.7",
			IPv6Address:  "fd00:tiiny-pocket::1",
			Hostname:     "tiiny-pocket",
			Uptime:       "6 days, 4 h 12 min",
			UptimeSince:  "2026-10-13 05:18 UTC",
			OS:           "TiinyOS 2.4.1 (sample)",
			Architecture: "aarch64 (ARM64)",
			Firmware:     "v2.4.1-sample",
			Serial:       "SAMPLE-0001",
			CPU:          "Quad-core ARM Cortex-A72 @ 1.5 GHz",
			MemoryTotal:  "2.0 GiB",
			MemoryUsed:   "0.8 GiB",
			StorageTotal: "12.0 GiB",
			StorageUsed:  "3.4 GiB",
			Temperature:  "41 °C",
			LastSeen:     "sample snapshot",
			Location:     "Sample device",
		},
		Models: []ModelInfo{
			{
				Name:     "qwen2.5-1.5b-instruct",
				Size:     "1.1 GiB",
				Format:   "GGUF",
				Quant:    "Q4_K_M",
				Status:   "loaded",
				Modified: "2026-10-18 21:04 UTC",
				Runtime:  "22 tok/s (sample)",
			},
			{
				Name:     "llama3.2-3b-instruct",
				Size:     "2.0 GiB",
				Format:   "GGUF",
				Quant:    "Q4_K_M",
				Status:   "available",
				Modified: "2026-10-17 12:41 UTC",
				Runtime:  "not loaded",
			},
			{
				Name:     "gemma-2-2b-it",
				Size:     "1.6 GiB",
				Format:   "GGUF",
				Quant:    "Q4_K_M",
				Status:   "available",
				Modified: "2026-10-16 08:22 UTC",
				Runtime:  "not loaded",
			},
			{
				Name:     "whisper-base",
				Size:     "148 MiB",
				Format:   "GGUF",
				Quant:    "Q5_1",
				Status:   "available",
				Modified: "2026-10-11 17:55 UTC",
				Runtime:  "transcription",
			},
			{
				Name:     "nomic-embed-text-v1.5",
				Size:     "274 MiB",
				Format:   "GGUF",
				Quant:    "F16",
				Status:   "available",
				Modified: "2026-10-09 10:13 UTC",
				Runtime:  "embeddings",
			},
		},
		Apps: []AppInfo{
			{
				Name:      "Open WebUI",
				Image:     "ghcr.io/open-webui/open-webui:main",
				Version:   "main (sample tag)",
				Status:    "running",
				Ports:     "3000",
				CPU:       "12 %",
				Memory:    "210 MiB",
				Installed: "2026-10-10 09:31 UTC",
			},
			{
				Name:      "Caddy",
				Image:     "caddy:2-alpine",
				Version:   "2-alpine (sample tag)",
				Status:    "running",
				Ports:     "80, 443",
				CPU:       "1 %",
				Memory:    "38 MiB",
				Installed: "2026-10-10 09:30 UTC",
			},
			{
				Name:      "ComfyUI",
				Image:     "comfyui:latest",
				Version:   "latest (sample tag)",
				Status:    "stopped",
				Ports:     "8188",
				CPU:       "—",
				Memory:    "—",
				Installed: "2026-10-12 14:07 UTC",
			},
			{
				Name:      "ntfy",
				Image:     "binwiederhier/ntfy:v2",
				Version:   "v2 (sample tag)",
				Status:    "running",
				Ports:     "2586",
				CPU:       "0 %",
				Memory:    "12 MiB",
				Installed: "2026-10-08 18:22 UTC",
			},
		},
		Interfaces: []InterfaceInfo{
			{
				// The USB network gadget. It looks like a wired interface to
				// the operating system, but there is no Ethernet port on the
				// device: this is a virtual network connection over the USB
				// cable, with its own point-to-point /30 address.
				Name:    "usb0",
				Address: "192.0.2.1/30",
				Kind:    "USB network (RNDIS/ECM gadget)",
				State:   "up",
				MTU:     "1500",
			},
			{
				Name:    "wlan0",
				Address: "198.51.100.7/24",
				Kind:    "Wi-Fi",
				State:   "up",
				MTU:     "1500",
			},
			{
				Name:    "lo",
				Address: "127.0.0.1/8",
				Kind:    "Loopback",
				State:   "up",
				MTU:     "65536",
			},
		},
		Links: []LinkInfo{
			{
				Name:    "USB network",
				Address: "192.0.2.1",
				Summary: "A direct link between this computer and the Pocket over the USB cable. The Pocket has no Ethernet port: this address belongs to a virtual USB network gadget (RNDIS/ECM) with its own point-to-point /30 address, so it works only while the cable is connected.",
			},
			{
				Name:    "Wi-Fi",
				Address: "198.51.100.7",
				Summary: "The Pocket's address on your own network. With the console installed on the Pocket you can administer it from any browser on the same network. Your router assigns this address, so it can change.",
			},
		},
		DNS:     []string{"192.168.1.1 (sample router)", "9.9.9.9 (sample resolver)"},
		Gateway: "192.168.1.1",
	}
}
