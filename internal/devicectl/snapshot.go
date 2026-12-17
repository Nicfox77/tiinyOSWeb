package devicectl

import (
	"context"
	"sync"
)

// The sections of a snapshot.
//
// The names are the ones the reference uses, so that a caller can tell which
// service is missing.
const (
	// SectionInfo is the device's own information.
	SectionInfo = "info"
	// SectionResources is the device's resource usage.
	SectionResources = "resources"
	// SectionWiFi is the device's Wi-Fi status.
	SectionWiFi = "wifi"
	// SectionAccount is the device's account state.
	SectionAccount = "account"
)

// Snapshot reads the device's settings in one go.
//
// The four sections are read at the same time, and a section that could not
// be read is left out with its reason in Errors. One service that is down
// never hides the others: a device whose update service is unreachable still
// reports its Wi-Fi and its account.
//
// The snapshot is a read. It changes nothing.
//
// The device identifier is carried through so that a caller can tell which
// device a snapshot belongs to. It is not used to reach the device: the client
// already knows which device it speaks for.
func (c *Client) Snapshot(ctx context.Context, device string) *Snapshot {
	if ctx == nil {
		ctx = context.Background()
	}

	snapshot := &Snapshot{
		Device: device,
		Errors: map[string]string{},
	}

	var mu sync.Mutex
	var wg sync.WaitGroup

	record := func(section string, err error) {
		if err == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		snapshot.Errors[section] = c.redact(err.Error())
	}

	wg.Add(4)

	go func() {
		defer wg.Done()
		info, err := c.DeviceInfo(ctx)
		if err != nil {
			record(SectionInfo, err)
			return
		}
		snapshot.Info = info
	}()

	go func() {
		defer wg.Done()
		resources, err := c.SystemStatus(ctx)
		if err != nil {
			record(SectionResources, err)
			return
		}
		snapshot.Resources = resources
	}()

	go func() {
		defer wg.Done()
		wifi, err := c.WiFiStatus(ctx)
		if err != nil {
			record(SectionWiFi, err)
			return
		}
		snapshot.WiFi = wifi
	}()

	go func() {
		defer wg.Done()
		account, err := c.AccountInfo(ctx)
		if err != nil {
			record(SectionAccount, err)
			return
		}
		snapshot.Account = account
	}()

	wg.Wait()
	return snapshot
}
