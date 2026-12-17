package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"pocket-console/internal/adminauth"
	"pocket-console/internal/appadmin"
	"pocket-console/internal/devicectl"
	"pocket-console/internal/modellane"
	"pocket-console/internal/webui"
)

type administrationAPI interface {
	AccountInfo(context.Context) (*devicectl.AccountInfo, error)
	SetDisplayName(context.Context, string, devicectl.Confirmation) (*devicectl.AccountResult, error)
	ChangePassword(context.Context, string, string, devicectl.Confirmation) (*devicectl.AccountResult, error)
	CheckPassword(context.Context, string) error
	Authenticate(context.Context, string) (string, error)
	EmailAction(context.Context, string, string, string, string, devicectl.Confirmation) error
	WiFiStatus(context.Context) (*devicectl.WiFiStatus, error)
	WiFiNetworks(context.Context) ([]devicectl.WiFiNetwork, error)
	ApplyWiFi(context.Context, devicectl.WiFiRequest) (*devicectl.WiFiResult, error)
}
type administrationJob struct{ ID, Group, Action, Target, State, Message, Started string }
type consoleAdministration struct {
	appDataDir  string
	prepareData func(appadmin.CustomApp) error
	lane        *modellane.Lane
	api         administrationAPI
	apps        *consoleApps
	private     string
	mu          sync.Mutex
	jobs        []administrationJob
	broken      bool
}

func newAdministration(api administrationAPI, apps *consoleApps, private string, controlDir ...string) *consoleAdministration {
	m := &consoleAdministration{api: api, apps: apps, private: private}
	if len(controlDir) > 1 {
		m.appDataDir = controlDir[1]
	}
	if len(controlDir) > 0 && controlDir[0] != "" {
		var manifest struct {
			Ready bool `json:"credential_handover"`
		}
		raw, _ := os.ReadFile(filepath.Join(controlDir[0], "installation.json"))
		_ = json.Unmarshal(raw, &manifest)
		if manifest.Ready {
			m.lane, _ = modellane.New(controlDir[0])
		}
	}
	raw, e := adminauth.ReadPrivate(filepath.Join(private, "administration.json"))
	if e == nil {
		if json.Unmarshal(raw, &m.jobs) != nil {
			m.broken = true
		}
	} else if _, e = os.Lstat(filepath.Join(private, "administration.json")); !os.IsNotExist(e) {
		m.broken = true
	}
	for i := range m.jobs {
		if m.jobs[i].State == "working" {
			m.jobs[i].State = "unknown"
			m.jobs[i].Message = "The console restarted. Status will be observed; no command is repeated."
		}
	}
	return m
}
func (m *consoleAdministration) saveLocked() error {
	return modellane.Save(filepath.Join(m.private, "administration.json"), m.jobs)
}
func (m *consoleAdministration) GatewayKey() (string, error) {
	raw, e := adminauth.ReadPrivate(filepath.Join(m.private, "open-webui.json"))
	if e != nil {
		return "", e
	}
	var c map[string]string
	if json.Unmarshal(raw, &c) != nil || c["openai_api_key"] == "" {
		return "", errors.New("Application credential unavailable")
	}
	return c["openai_api_key"], nil
}
func (m *consoleAdministration) Administration(ctx context.Context, section string, scan bool) webui.Administration {
	out := webui.Administration{Section: section, PasswordReady: m.lane != nil}
	if section == "account" {
		a, e := m.api.AccountInfo(ctx)
		if e == nil && a != nil {
			out.Ready = true
			out.Name = a.Username
			out.Email = a.Email
		} else {
			out.Message = "The device account service is unavailable."
		}
	}
	if section == "wifi" {
		w, e := m.api.WiFiStatus(ctx)
		if e == nil && w != nil {
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(w.Raw(), &fields)
			out.Ready = reportedBool(fields["enabled"]) && reportedBool(fields["is_connected"])
			out.Enabled = w.Enabled
			out.Connected = w.IsConnected
			out.SSID = w.ConnectedWiFiName
			out.Address = w.Address()
		} else {
			out.Message = "Wi-Fi status is unavailable."
		}
		if scan {
			networks, e := m.api.WiFiNetworks(ctx)
			if e != nil {
				out.Message = "The scan did not complete. Refresh the scan when ready."
			} else {
				for _, n := range networks {
					out.Networks = append(out.Networks, webui.AdminNetwork{SSID: n.Name(), Signal: n.Signal(), Connected: n.IsConnected})
				}
			}
		}
	}
	if section == "apps" && m.apps != nil {
		m.appAdministration(ctx, &out)
	}
	m.reconcile(ctx, section, out)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken {
		out.Ready = false
		out.Message = "Administration journal needs recovery; changes are blocked."
	}
	for _, job := range m.jobs {
		if job.Group == section {
			out.Jobs = append(out.Jobs, webui.AdminJob{Action: job.Action, Target: job.Target, State: job.State, Message: job.Message, Started: job.Started})
		}
	}
	if len(out.Jobs) > 0 {
		current := out.Jobs[0]
		out.Current = &current
		out.Jobs = out.Jobs[1:]
		if len(out.Jobs) > 9 {
			out.Jobs = out.Jobs[:9]
		}
	}
	return out
}
func (m *consoleAdministration) reconcile(ctx context.Context, section string, out webui.Administration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	changed := false
	for i := range m.jobs {
		j := &m.jobs[i]
		if j.Group != section || j.State != "unknown" || !out.Ready {
			continue
		}
		settled := false
		switch j.Action {
		case "display-name":
			settled = out.Name == j.Target
		case "email-bind", "email-update":
			settled = out.Email == j.Target
		case "wifi-connect":
			settled = out.Connected && out.SSID == j.Target
		case "wifi-disconnect":
			settled = !out.Connected
		case "wifi-on":
			settled = out.Enabled
		case "wifi-off":
			settled = !out.Enabled && !out.Connected
		}
		if settled {
			j.State = "completed"
			j.Message = "Desired state confirmed by the device. No command was repeated."
			changed = true
		}
	}
	if changed {
		if m.saveLocked() != nil {
			m.broken = true
		}
	}
}
func (m *consoleAdministration) AdminAction(ctx context.Context, r webui.AdminRequest) (string, error) {
	if r.Action == "wifi-test" {
		message, e := m.testWiFiConnection(ctx)
		if e != nil {
			message = e.Error()
		}
		state := "completed"
		if e != nil {
			state = "unavailable"
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.jobs = append([]administrationJob{{ID: fmt.Sprint(time.Now().UnixNano()), Group: "wifi", Action: r.Action, Target: "current connection", State: state, Message: message, Started: time.Now().UTC().Format(time.RFC3339)}}, m.jobs...)
		if len(m.jobs) > 50 {
			m.jobs = m.jobs[:50]
		}
		return message, m.saveLocked()
	}
	if strings.HasPrefix(r.Action, "app-") {
		return m.appAction(ctx, r)
	}
	group := "account"
	target := "device"
	switch r.Action {
	case "display-name":
		r.Value = strings.TrimSpace(r.Value)
		if r.Value == "" || len([]rune(r.Value)) > 64 {
			return "", errors.New("Enter a display name of 1–64 characters.")
		}
		target = r.Value
	case "device-password", "device-repair":
		if m.lane == nil {
			return "", errors.New("Credential handover must be installed before changing the device password")
		}
		if r.Current == "" || (r.Action == "device-password" && (len(r.Password) < 8 || len(r.Password) > 80)) {
			return "", errors.New("Enter current and new device passwords.")
		}
	case "device-password-verify":
		if e := m.verifyAndRepairPassword(ctx, r.Current); e != nil {
			return "", errors.New("The device did not verify this password.")
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		for i := range m.jobs {
			if (m.jobs[i].Action == "device-password" || m.jobs[i].Action == "device-repair") && m.jobs[i].State == "unknown" {
				m.jobs[i].State = "resolved"
				m.jobs[i].Message = "A working device password was verified. The earlier change was not repeated."
			}
		}
		return "Password verified", m.saveLocked()
	case "email-send", "email-bind", "email-update-send", "email-update":
		a, e := mail.ParseAddress(r.Email)
		if e != nil || a.Address != r.Email || len(r.Email) > 254 {
			return "", errors.New("Enter a valid email address.")
		}
		target = r.Email
	case "wifi-connect", "wifi-disconnect":
		group = "wifi"
		target = r.Target
		if strings.TrimSpace(target) == "" || len(target) > 32 || len([]rune(r.Password)) > 128 {
			return "", errors.New("Enter a valid Wi-Fi name and password.")
		}
	case "wifi-on", "wifi-off":
		group = "wifi"
		target = strings.TrimPrefix(r.Action, "wifi-")
	default:
		return "", errors.New("Unknown device action.")
	}
	m.mu.Lock()
	if m.broken {
		m.mu.Unlock()
		return "", errors.New("Administration journal needs recovery.")
	}
	for _, j := range m.jobs {
		if j.Group == group && (j.State == "working" || j.State == "unknown") {
			m.mu.Unlock()
			return "", errors.New("A previous operation is active or unresolved. Refresh status before making another change.")
		}
	}
	id := fmt.Sprintf("%d", time.Now().UnixNano())
	job := administrationJob{ID: id, Group: group, Action: r.Action, Target: target, State: "working", Message: "Request saved. Follow the status below; it will not be sent twice.", Started: time.Now().UTC().Format(time.RFC3339)}
	m.jobs = append([]administrationJob{job}, m.jobs...)
	if len(m.jobs) > 50 {
		m.jobs = m.jobs[:50]
	}
	if e := m.saveLocked(); e != nil {
		m.broken = true
		m.mu.Unlock()
		return "", errors.New("Could not save operation intent. Nothing was sent.")
	}
	m.mu.Unlock()
	go m.runAdministration(job, r)
	return "Operation started", nil
}
func (m *consoleAdministration) runAdministration(job administrationJob, r webui.AdminRequest) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var e error
	switch r.Action {
	case "display-name":
		_, e = m.api.SetDisplayName(ctx, r.Value, devicectl.ConfirmDisplayName())
	case "device-password":
		e = m.changeDevicePassword(ctx, job, r.Current, r.Password)
	case "device-repair":
		e = m.repairDeviceAccess(ctx, job, r.Current)
	case "email-send", "email-update-send", "email-bind", "email-update":
		action := map[string]string{"email-send": "send", "email-update-send": "update-send", "email-bind": "bind", "email-update": "update-bind"}[r.Action]
		e = m.api.EmailAction(ctx, action, r.Email, r.Code, r.Current, devicectl.ConfirmEmail(action))
	default:
		request := devicectl.WiFiRequest{SSID: r.Target, Password: r.Password}
		switch r.Action {
		case "wifi-connect":
			request.Action = devicectl.WiFiActionConnect
		case "wifi-disconnect":
			request.Action = devicectl.WiFiActionDisconnect
		default:
			request.Action = devicectl.WiFiActionSwitch
			enabled := r.Action == "wifi-on"
			request.Enabled = &enabled
		}
		request.Confirm = devicectl.ConfirmWiFiChange(request.Action)
		_, e = m.api.ApplyWiFi(ctx, request)
	}
	state, message := "unknown", "The device outcome is not yet verified. Refresh status; no command will be repeated."
	if e != nil {
		var de *devicectl.Error
		if errors.As(e, &de) && (de.Kind == devicectl.KindInvalid || de.Kind == devicectl.KindUnconfirmed || de.Kind == devicectl.KindAPI || de.Kind == devicectl.KindNotFound || (de.Status >= 400 && de.Status < 500)) {
			state = "refused"
			message = "The device refused the change. Check the entered values and supported firmware capability before a fresh request."
		}
	} else if r.Action == "device-repair" {
		state = "completed"
		message = "Console and managed inference device credentials were refreshed. Your storage password was not changed."
	} else if r.Action == "device-password" {
		state = "completed"
		message = "Device password changed and managed controllers re-paired. Use the new storage password on your next unlock. External SDK/CLI clients must log in again; console, Linux and app passwords are separate."
	} else if r.Action == "email-send" || r.Action == "email-update-send" {
		state = "completed"
		message = "Verification code requested. Enter the received code in the next form; nothing is bound yet."
	}
	m.mu.Lock()
	for i := range m.jobs {
		if m.jobs[i].ID == job.ID {
			m.jobs[i].State = state
			m.jobs[i].Message = message
		}
	}
	if m.saveLocked() != nil {
		m.broken = true
	}
	m.mu.Unlock()
	if state == "unknown" {
		for i := 0; i < 15; i++ {
			m.Administration(ctx, job.Group, false)
			m.mu.Lock()
			done := true
			for _, j := range m.jobs {
				if j.ID == job.ID && j.State == "unknown" {
					done = false
				}
			}
			m.mu.Unlock()
			if done {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
	}
}

func administrationOption(settings *consoleSettings, manager webui.AppManager, private string, controlDir string, appDataDir string) webui.AdministrationManager {
	if settings == nil {
		return nil
	}
	apps, _ := manager.(*consoleApps)
	return newAdministration(settings.api, apps, private, controlDir, appDataDir)
}
