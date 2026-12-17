package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"

	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"pocket-console/internal/adminauth"
	"pocket-console/internal/devicectl"
	"pocket-console/internal/modelctl"
	"pocket-console/internal/modellane"
	"pocket-console/internal/webui"
)

const modelCoordinationBlocked = "Model changes require a verified shared model coordinator. You can still review installed models and residency."

type modelPermissionKey struct{}
type modelPermission struct {
	ID     string
	Action modelctl.Action
}

// A coordinator must establish exclusion with every device controller and hold
// it through verification. No production implementation is configured while
// Python's lock namespace/mount and pending work remain unverified.
type modelCoordinator func(context.Context) (func(), error)
type consoleModels struct {
	managed    *managedModels
	api        *modelctl.Client
	journal    string
	mu         sync.Mutex
	pending    *modelctl.Result
	blocked    string
	coordinate modelCoordinator
}

func newControls(host, keyFile, private, controlDir string, standalone *modellane.Lane) (*consoleModels, *consoleSettings, error) {
	raw, err := adminauth.ReadPrivate(keyFile)
	if err != nil {
		return nil, nil, err
	}
	key := strings.TrimSpace(string(raw))
	base := "http://" + net.JoinHostPort(host, "80")
	hc := managementHTTP()
	api, err := modelctl.New(modelctl.Config{BaseURL: base, Key: key, KeyProvider: keyProvider(keyFile), HTTPClient: hc, Features: modelctl.Features{OnlineCatalog: true}, RequestTimeout: 5 * time.Second, MutationTimeout: 12 * time.Second, OperationTimeout: 20 * time.Second,
		Authorize: func(ctx context.Context, action modelctl.Action, id string) error {
			p, ok := ctx.Value(modelPermissionKey{}).(modelPermission)
			if !ok || p.ID != id || p.Action != action || ctx.Err() != nil {
				return errors.New("authorization absent")
			}
			return nil
		}})
	if err != nil {
		return nil, nil, err
	}
	m, err := restoreModels(api, filepath.Join(private, "operations", "model.json"))
	if err != nil {
		return nil, nil, err
	}
	ctl, err := devicectl.New(devicectl.Config{BaseURL: base, Key: key, KeyProvider: keyProvider(keyFile), HTTPClient: hc, Timeout: 4 * time.Second, MutationTimeout: 10 * time.Second})
	if err != nil {
		return nil, nil, err
	}
	if controlDir != "" {
		if m.pending != nil {
			return nil, nil, errors.New("an earlier model intent must be reconciled before migration")
		}
		lane := standalone
		var e error
		if lane == nil {
			lane, e = modellane.New(controlDir)
		}
		if e != nil {
			return nil, nil, e
		}
		config := modelctl.Config{BaseURL: base, Key: key, KeyProvider: keyProvider(keyFile), HTTPClient: hc, Features: modelctl.Features{OnlineCatalog: true, Download: true, Delete: true, Progress: true, IncludeDownloading: true, AdvanceConfirmedLoad: true}, RequestTimeout: 8 * time.Second, MutationTimeout: 20 * time.Second, OperationTimeout: 5 * time.Minute, Authorize: func(ctx context.Context, action modelctl.Action, id string) error {
			p, ok := ctx.Value(modelPermissionKey{}).(modelPermission)
			if !ok || p.ID != id || p.Action != action || ctx.Err() != nil {
				return errors.New("authorization absent")
			}
			return nil
		}}
		free := func(ctx context.Context) (int64, error) {
			raw, e := ctl.SystemStatus(ctx)
			if e != nil {
				return 0, e
			}
			var status struct {
				Disk struct {
					Total int64 `json:"total_bytes"`
					Used  int64 `json:"used_bytes"`
				} `json:"disk"`
			}
			if json.Unmarshal(raw, &status) != nil || status.Disk.Total <= 0 || status.Disk.Used < 0 || status.Disk.Used > status.Disk.Total {
				return 0, errors.New("storage unavailable")
			}
			return status.Disk.Total - status.Disk.Used, nil
		}
		m.managed, e = newManagedModels(config, lane, filepath.Join(private, "model-jobs"), free)
		if e != nil {
			return nil, nil, e
		}
	}
	return m, &consoleSettings{api: ctl, secrets: []string{key}, firmwareJournal: filepath.Join(private, "operations", "firmware.json")}, nil
}
func restoreModels(api *modelctl.Client, journal string) (*consoleModels, error) {
	m := &consoleModels{api: api, journal: journal, blocked: modelCoordinationBlocked}
	if _, err := os.Lstat(journal); os.IsNotExist(err) {
		return m, nil
	}
	raw, err := adminauth.ReadPrivate(journal)
	if err != nil {
		return nil, errors.New("model intent unavailable; private recovery required")
	}
	var result modelctl.Result
	if json.Unmarshal(raw, &result) != nil {
		return nil, errors.New("invalid model intent; private recovery required")
	}
	if err = api.RestorePending(context.Background(), result); err != nil {
		return nil, errors.New("invalid model intent; private recovery required")
	}
	m.pending = &result
	return m, nil
}
func modelRows(models []modelctl.Model, running *modelctl.Running) []webui.ControlModel {
	rows := make([]webui.ControlModel, 0, len(models))
	for _, m := range models {
		cost := "Unknown"
		if m.NPUUsage != nil && *m.NPUUsage >= 0 && *m.NPUUsage <= 100 {
			cost = fmt.Sprintf("%g", *m.NPUUsage)
		}
		row := webui.ControlModel{ID: m.ID, Name: m.Name, Kind: m.Type, Capabilities: strings.Join(m.Capabilities, ", "), Cost: cost, Status: "Online"}
		if row.Capabilities == "" {
			if m.CanChat() {
				row.Capabilities = "Chat (legacy model type)"
			} else {
				row.Capabilities = "Capabilities not reported"
			}
		}
		if running != nil {
			row.Status = string(running.StateFor(m.ID))
			row.Resident = running.StateFor(m.ID) != modelctl.StateAbsent
			if !m.InstalledComplete() {
				row.Status = "Incomplete download"
			} else {
				switch running.StateFor(m.ID) {
				case modelctl.StateAbsent:
					row.Action = "load"
				case modelctl.StateReady:
					row.Action = "unload"
				}
			}
		}
		rows = append(rows, row)
	}
	return rows
}
func (m *consoleModels) Models(ctx context.Context) webui.ModelCatalog {
	if m.managed != nil {
		return m.managed.Models(ctx)
	}
	c := webui.ModelCatalog{Budget: "Unknown", Blocked: m.blocked}
	if !m.mu.TryLock() {
		c.Pending = true
		c.Message = "A model operation is in progress. Observing status never repeats it."
		return c
	}
	defer m.mu.Unlock()
	if m.pending != nil {
		result, err := m.api.Reconcile(ctx)
		c.Message = fmt.Sprintf("%s %s: %s. No request was replayed.", m.pending.Action, m.pending.ModelID, result.State)
		if terminalModel(result) {
			if m.clearIntent() != nil {
				c.Message = "Terminal state observed, but saved intent could not be cleared. Recovery required."
			}
		} else if err != nil {
			c.Message = "Previous model operation remains pending / unknown. Only status reads are being made; no automatic retry."
		}
		c.Pending = m.pending != nil
	}
	var online []modelctl.Model
	var onlineErr error
	var catalogRead sync.WaitGroup
	catalogRead.Go(func() { online, onlineErr = m.api.OnlineCatalog(ctx) })
	installed, err := m.api.Installed(ctx)
	if err != nil {
		c.Blocked = "Installed catalog unavailable; all model actions blocked."
	} else {
		running, re := m.api.Running(ctx)
		if re != nil {
			c.Blocked = "Running-instance status unavailable; all model actions blocked."
			c.Installed = modelRows(installed, nil)
			for i := range c.Installed {
				c.Installed[i].Status = "Unknown"
			}
		} else {
			c.Installed = modelRows(installed, &running)
			used, be := modelctl.ResidencyBudget(installed, running)
			if be == nil {
				c.Budget = fmt.Sprintf("%g / 100 used · %g units free", used, 100-used)
				c.BudgetUsed = &used
				for i, model := range installed {
					if c.Installed[i].Action == "load" && (model.NPUUsage == nil || *model.NPUUsage < 0 || *model.NPUUsage > 100-used) {
						c.Installed[i].Action = ""
						c.Installed[i].Status = "Load blocked by residency budget"
					}
				}
			} else {
				c.Blocked = "NPU residency budget unknown; all model actions blocked."
			}
		}
	}
	catalogRead.Wait()
	if onlineErr != nil {
		c.OnlineError = "Online catalog unavailable on this firmware. Installed records remain separate."
	} else {
		c.Online = modelRows(online, nil)
	}
	return c
}
func terminalModel(r modelctl.Result) bool {
	switch r.Action {
	case modelctl.ActionLoad:
		return r.State == modelctl.StateReady || r.State == modelctl.StateFailed
	case modelctl.ActionUnload, modelctl.ActionDelete:
		return r.State == modelctl.StateAbsent
	case modelctl.ActionDownload:
		return r.State == modelctl.StateInstalled
	}
	return false
}
func (m *consoleModels) clearIntent() error {
	if err := os.Remove(m.journal); err != nil {
		return err
	}
	if err := syncDirectory(filepath.Dir(m.journal)); err != nil {
		return err
	}
	m.pending = nil
	return nil
}
func syncDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func (m *consoleModels) persistIntent(r modelctl.Result) error {
	dir := filepath.Dir(m.journal)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(m.journal, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	// Keep any partial intent on failure so a damaged journal cannot permit replay.
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err != nil {
		return err
	}
	if ce != nil {
		return ce
	}
	return syncDirectory(dir)
}
func (m *consoleModels) ModelAction(ctx context.Context, id, action string) error {
	if m.managed != nil {
		return m.managed.ModelAction(ctx, id, action)
	}
	if action != "load" && action != "unload" {
		return errors.New("operation disabled")
	}
	if !m.mu.TryLock() {
		return errors.New("model lane busy")
	}
	defer m.mu.Unlock()
	if m.blocked != "" || m.coordinate == nil {
		return errors.New("external coordination unverified")
	}
	if m.pending != nil {
		return errors.New("model outcome pending")
	}
	release, err := m.coordinate(ctx)
	if err != nil {
		return errors.New("external controller busy or unknown")
	}
	if release == nil {
		return errors.New("coordination unavailable")
	}
	defer release()
	intent := modelctl.Result{Action: modelctl.Action(action), ModelID: id, State: modelctl.StateUnknown, Changed: true}
	if err = m.persistIntent(intent); err != nil {
		return errors.New("could not persist model intent")
	}
	m.pending = &intent
	ctx = context.WithValue(ctx, modelPermissionKey{}, modelPermission{ID: id, Action: intent.Action})
	var result modelctl.Result
	if action == "load" {
		result, err = m.api.Load(ctx, id, modelctl.LoadOptions{})
	} else {
		result, err = m.api.Unload(ctx, id)
	}
	if terminalModel(result) || (!result.Changed && !errors.Is(err, modelctl.ErrPending)) || (err != nil && !errors.Is(err, modelctl.ErrAmbiguous) && !errors.Is(err, modelctl.ErrPending)) {
		if e := m.clearIntent(); e != nil {
			return errors.New("model intent recovery required")
		}
	}
	return err
}

type consoleSettings struct {
	firmwareMu      sync.Mutex
	firmwareJournal string
	api             *devicectl.Client
	mu              sync.Mutex
	lastCheck       *devicectl.FirmwareCheck
	message         string
	secrets         []string
}

func reportedBool(raw json.RawMessage) bool { return string(raw) == "true" || string(raw) == "false" }

func known(s string) string {
	if strings.TrimSpace(s) == "" {
		return "Not reported"
	}
	return s
}
func (m *consoleSettings) Settings(ctx context.Context) webui.DeviceSettings {
	out := webui.DeviceSettings{}
	// AccountInfo uses the reference's status-only POST /connect with an empty
	// body. It never calls the password authentication/unlock route.
	var update webui.FirmwareView
	var statusReads sync.WaitGroup
	statusReads.Go(func() { update = m.Firmware(ctx) })
	snapshot := m.api.Snapshot(ctx, "")
	statusReads.Wait()
	if snapshot.WiFi != nil {
		w := snapshot.WiFi
		out.WiFi = []webui.Field{{Label: "Radio enabled", Value: fmt.Sprint(w.Enabled)}, {Label: "Connected", Value: fmt.Sprint(w.IsConnected)}, {Label: "Network", Value: known(w.ConnectedWiFiName)}, {Label: "Address", Value: known(w.Address())}}
		var reported map[string]json.RawMessage
		if json.Unmarshal(w.Raw(), &reported) != nil || !reportedBool(reported["enabled"]) || !reportedBool(reported["is_connected"]) {
			out.WiFi = []webui.Field{{Label: "Status", Value: "Incomplete response; radio state unknown"}}
		}
	} else {
		out.WiFi = []webui.Field{{Label: "Status", Value: "Unavailable"}}
	}
	if snapshot.Account != nil {
		a := snapshot.Account
		out.Account = []webui.Field{{Label: "Storage state", Value: known(a.DataState)}, {Label: "Display name", Value: known(a.Username)}, {Label: "Device name", Value: known(a.DeviceName)}}
	} else {
		out.Account = []webui.Field{{Label: "Status", Value: "Unavailable; no password or unlock attempt was made"}}
	}
	installed := "Not reported"
	if snapshot.Info != nil {
		installed = known(snapshot.Info.TiinyOS)
	}
	if update.Installed != "" {
		installed = update.Installed
	}
	out.Firmware = []webui.Field{{Label: "Installed", Value: installed}}
	out.Update = &update
	if !update.Reachable {
		out.Firmware = append(out.Firmware, webui.Field{Label: "Update service", Value: "Unavailable"})
	} else {
		out.Firmware = append(out.Firmware, webui.Field{Label: "Updater state", Value: known(update.State)}, webui.Field{Label: "Available", Value: known(update.Available)}, webui.Field{Label: "Prepared version", Value: known(update.Prepared)})
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lastCheck != nil {
		out.Firmware = append(out.Firmware, webui.Field{Label: "Last explicit check", Value: known(m.lastCheck.AvailableVersion)})
	}
	out.Message = m.message
	// Never render raw account/firmware JSON or a bearer key echoed in metadata.
	for _, fields := range [][]webui.Field{out.WiFi, out.Account, out.Firmware} {
		for i := range fields {
			for _, secret := range m.secrets {
				if secret != "" {
					fields[i].Value = strings.ReplaceAll(fields[i].Value, secret, "[redacted]")
				}
			}
		}
	}
	return out
}
func (m *consoleSettings) CheckUpdates(ctx context.Context) error {
	if !m.mu.TryLock() {
		return errors.New("update check busy")
	}
	defer m.mu.Unlock()
	// This is the sole check POST. Rendering never checks, prepares or installs.
	result, err := m.api.FirmwareCheck(ctx)
	if err != nil || result == nil || !result.Available {
		m.message = firmwareReadError(err) + " No automatic retry was made."
		return errors.New("update check unverified")
	}
	m.lastCheck = result
	m.message = "Update check completed. Nothing was downloaded or installed."
	return nil
}

func (m *consoleSettings) VaultUpload(ctx context.Context, device, name string, data []byte) (string, error) {
	return m.api.VaultUpload(ctx, device, name, data)
}
