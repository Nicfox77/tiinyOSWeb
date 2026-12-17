package webui

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"pocket-console/internal/device"
)

// DeviceReader is deliberately read-only. It never reads the NPU endpoint
// which advances pending model loads on some firmware.
type DeviceReader interface {
	DeviceInfo(context.Context) (*device.DeviceInfo, error)
	SystemStatus(context.Context) (*device.SystemStatus, error)
	Models(context.Context) (*device.ModelList, error)
	RunningModels(context.Context) (*device.RunningModels, error)
	Apps(context.Context) ([]device.AppService, error)
	AppResourceUsage(context.Context) ([]device.AppResourceUsage, error)
}

type LiveProvider struct {
	client  DeviceReader
	address string
}

func NewLiveProvider(client DeviceReader, address string) *LiveProvider {
	return &LiveProvider{client: client, address: address}
}
func (*LiveProvider) Describe() string { return "Live device · read-only metrics" }

// Snapshot requires every core surface to answer. An unavailable API never
// becomes a synthetic online device or an empty, apparently healthy app list.
func (p *LiveProvider) Snapshot(ctx context.Context) (Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var info *device.DeviceInfo
	var status *device.SystemStatus
	var models *device.ModelList
	var running *device.RunningModels
	var apps []device.AppService
	var usage []device.AppResourceUsage
	var identity *device.DeviceIdentity
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	calls := []func() error{
		func() (e error) { info, e = p.client.DeviceInfo(ctx); return },
		func() (e error) { status, e = p.client.SystemStatus(ctx); return },
		func() (e error) { models, e = p.client.Models(ctx); return },
		func() (e error) { running, e = p.client.RunningModels(ctx); return },
		func() (e error) { apps, e = p.client.Apps(ctx); return },
		func() (e error) { usage, e = p.client.AppResourceUsage(ctx); return },
	}
	if reader, ok := p.client.(interface {
		DeviceJSON(context.Context) (*device.DeviceIdentity, error)
	}); ok {
		wg.Go(func() { identity, _ = reader.DeviceJSON(ctx) })
	}
	for _, call := range calls {
		wg.Go(func() {
			if e := call(); e != nil {
				errs <- e
			}
		})
	}
	wg.Wait()
	close(errs)
	if len(errs) > 0 {
		return Snapshot{}, errors.New("live device APIs unavailable; no sample fallback")
	}
	if info == nil || status == nil || models == nil || running == nil || info.DeviceName == "" || models.Object != "list" || running.Running == nil || apps == nil || status.Memory.TotalBytes <= 0 || status.Disk.TotalBytes <= 0 || status.Disk.UsedBytes < 0 || status.Disk.UsedBytes > status.Disk.TotalBytes {
		return Snapshot{}, errors.New("live device response incomplete; no sample fallback")
	}
	now := time.Now().UTC()
	s := Snapshot{Source: "live", CapturedAt: now, Device: DeviceInfo{
		Name: info.DeviceName, Product: info.DeviceModelName, Status: "online", IPAddress: p.address,
		OS: info.TiinyOS, Firmware: info.Version, Serial: info.SerialNumber, CPU: info.CPU,
		MemoryTotal: byteSize(status.Memory.TotalBytes), MemoryUsed: byteSize(status.Memory.UsedBytes),
		StorageTotal: byteSize(status.Disk.TotalBytes), StorageUsed: byteSize(status.Disk.UsedBytes),
		Uptime: "Not reported", Architecture: "Not reported", Temperature: "Not reported", Hostname: "Not reported", LastSeen: now.Format(time.RFC3339),
	}, Gateway: "Not reported"}
	if status.Memory.UsedBytes == 0 && status.Memory.UsagePercent > 0 {
		s.Device.MemoryUsed = byteSize(int64(float64(status.Memory.TotalBytes) * status.Memory.UsagePercent / 100))
	}
	loaded := map[string]bool{}
	for _, id := range running.Running {
		loaded[id] = true
	}
	states := map[string]string{}
	for _, instance := range running.Instances.Running {
		if instance.Status != "" && instance.Status != "running" {
			states[instance.ModelID] = instance.Status
		}
	}
	for _, m := range models.Data {
		id := m.ID
		if id == "" {
			id = m.ModelID
		}
		if id == "" {
			id = m.Fullname
		}
		name := m.DisplayName
		if name == "" {
			name = m.Name
		}
		if name == "" {
			name = id
		}
		state := m.Status
		if state == "" {
			state = "unknown"
		}
		if loaded[id] {
			state = "loaded"
		}
		if reported, ok := states[id]; ok {
			state = reported
		}
		size := m.TotalSize
		if size == 0 {
			size = m.Size
		}
		s.Models = append(s.Models, ModelInfo{Name: name, Size: byteSize(size), Format: m.Type, Status: state, Quant: "Not reported", Modified: "Not reported", Runtime: "Not measured"})
	}
	byID := map[string]device.AppResourceUsage{}
	for _, u := range usage {
		byID[u.ServiceID] = u
	}
	for _, a := range apps {
		state := a.Status
		if state == "" {
			state = "unknown"
		}
		name := a.Name
		if name == "" {
			name = a.ID
		}
		row := AppInfo{ID: a.ID, Name: name, Status: state, Image: "Not reported", Version: "Not reported", Ports: "Not reported", CPU: "Not reported", Memory: "Not reported", Installed: "Not reported"}
		u, hasUsage := byID[a.ID]
		if hasUsage {
			row.CPU = fmt.Sprintf("%.2f %%", u.TotalCPUPercent)
			row.Memory = byteSize(u.TotalMemoryUsageBytes)
			if u.Status != "" {
				row.Status = u.Status
			}
		}
		if reader, ok := p.client.(interface {
			AppRuntime(context.Context, string) (string, error)
		}); ok && (state == "error" || state == "starting" || state == "unknown" || (state == "running" && !hasUsage) || (hasUsage && u.Status != "" && u.Status != state)) {
			current, runtimeErr := reader.AppRuntime(ctx, a.ID)
			if runtimeErr != nil || current == "" {
				row.Status = "unknown"
				row.StatusNote = "Current runtime status unavailable."
			} else {
				row.Status = current
				if state != current {
					row.StatusNote = "Runtime verified; service record reports " + state + "."
				}
			}
		}
		s.Apps = append(s.Apps, row)
	}
	if identity != nil {
		if identity.Hostname != "" {
			s.Device.Hostname = identity.Hostname
		}
		if identity.SerialNumber != "" {
			s.Device.Serial = identity.SerialNumber
		}
		if ip := net.ParseIP(p.address); ip != nil && ip.IsLoopback() && identity.USB.Active == 1 && net.ParseIP(identity.USB.DeviceIP) != nil {
			s.Device.IPAddress = identity.USB.DeviceIP
		}
		for _, plane := range identity.IPv4Addresses {
			if net.ParseIP(plane.Address) == nil {
				continue
			}
			kind := "Network interface"
			switch plane.Interface {
			case "usb0":
				kind = "USB network (RNDIS/ECM gadget)"
			case "wlan0":
				kind = "Wi-Fi"
			case "lo":
				kind = "Loopback"
			}
			s.Links = append(s.Links, LinkInfo{Name: kind, Address: plane.Address, Summary: "Device-reported address. Interface link state and subnet are not reported."})
			s.Interfaces = append(s.Interfaces, InterfaceInfo{Name: plane.Interface, Address: plane.Address, Kind: kind, State: "Address reported", MTU: "Not reported"})
		}
	}
	if s.Device.IPv6Address == "" {
		s.Device.IPv6Address = "Not reported"
	}
	if s.Device.Serial == "" {
		s.Device.Serial = "Not reported"
	}
	// Discovery reports addresses but not netmasks, routes, DNS or interface
	// state. Never substitute the preview host's network or invent an up state.
	return s, nil
}
func byteSize(n int64) string {
	if n < 0 {
		return "Not reported"
	}
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	const unit = 1024
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 5; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
