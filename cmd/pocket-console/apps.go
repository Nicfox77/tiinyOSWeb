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
	"pocket-console/internal/appadmin"
	"pocket-console/internal/webui"
)

type appAPI interface {
	Get(context.Context, string) (*appadmin.ServiceDetail, error)
	Status(context.Context, string) (*appadmin.ServiceStatus, error)
	Install(context.Context, appadmin.InstallRequest) (*appadmin.InstallResult, error)
	Start(context.Context, string) (*appadmin.ActionResult, error)
	Stop(context.Context, string) (*appadmin.ActionResult, error)
	Remove(context.Context, string) (*appadmin.ActionResult, error)
}
type consoleApps struct {
	api          appAPI
	private      string
	testInstance bool
	mu           sync.Mutex
}
type operationJournal struct {
	Action  string    `json:"action"`
	Started time.Time `json:"started"`
}

func newAppManager(host, keyFile, private string) (*consoleApps, error) {
	key, e := adminauth.ReadPrivate(keyFile)
	if e != nil {
		return nil, e
	}
	client, e := appadmin.New(appadmin.Config{BaseURL: "http://" + net.JoinHostPort(host, "80"), Key: strings.TrimSpace(string(key)), KeyProvider: keyProvider(keyFile), Timeout: 4 * time.Second, MutationTimeout: 20 * time.Second, StartTimeout: 12 * time.Second, HTTPClient: managementHTTP()})
	if e != nil {
		return nil, e
	}
	return &consoleApps{api: client, private: private}, nil
}
func (m *consoleApps) target() (string, string, int) {
	if m.testInstance {
		return "pocket-console-webui-check", "/data/backend/pocket-console/app-tests", 8081
	}
	return "open-webui", appadmin.DefaultDataRoot, 8080
}
func (m *consoleApps) credentialReady() bool {
	raw, e := adminauth.ReadPrivate(filepath.Join(m.private, "open-webui.json"))
	if e != nil {
		return false
	}
	var c map[string]string
	return json.Unmarshal(raw, &c) == nil && len(c) == 2 && c[appadmin.CredentialOpenAIKey] != "" && c[appadmin.CredentialWebUISecret] != ""
}
func (m *consoleApps) Catalog() []webui.GalleryApp {
	var out []webui.GalleryApp
	for _, a := range appadmin.Catalog() {
		if a.ID == "tailscale" {
			continue
		}
		ready := a.ID == "open-webui" && m.credentialReady()
		summary := a.Summary
		target, _, port := m.target()
		if a.ID != "open-webui" {
			target = a.ID
		}
		if a.ID == "open-webui" && m.testInstance {
			summary = fmt.Sprintf("Separate Open WebUI verification instance on port %d. The existing Open WebUI and its data are protected.", port)
		}
		if !ready {
			summary += " Installation is not configured."
		}
		if a.NetworkAffects {
			summary += " Changes network reachability; network-changing operations are unavailable in this installation."
		}
		out = append(out, webui.GalleryApp{ID: a.ID, ServiceID: target, Name: a.Name, Summary: summary, InstallReady: ready, ManagementURL: "/apps/manage"})
	}
	return out
}
func (m *consoleApps) journalPath(id string) string {
	return filepath.Join(m.private, "operations", id+".json")
}
func (m *consoleApps) writePrivate(path string, value any) error {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	b, e := json.Marshal(value)
	if e != nil {
		return e
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	return ce
}
func (m *consoleApps) settled(ctx context.Context, id, action string) bool {
	if action == "install" || action == "remove" {
		d, e := m.api.Get(ctx, id)
		if action == "install" {
			_, root, port := m.target()
			expected, buildErr := appadmin.BuildCompose("open-webui", appadmin.BuildOptions{ServiceID: id, CredentialFile: "/data/backend/pocket-console/private/open-webui.json", DataRoot: root, Port: port})
			return e == nil && buildErr == nil && d != nil && d.ID == id && d.ComposeFile == expected
		}
		return errors.Is(e, appadmin.ErrNotFound)
	}
	s, e := m.api.Status(ctx, id)
	if e != nil || s == nil {
		return false
	}
	if action == "start" {
		return s.Running()
	}
	return action == "stop" && (s.RuntimeStatus() == "stopped" || s.RuntimeStatus() == "exited" || s.RuntimeStatus() == "created")
}
func (m *consoleApps) Action(ctx context.Context, id, action string) (webui.AppResult, error) {
	if id != "open-webui" {
		return webui.AppResult{Message: "This app is not configured for administrative changes."}, errors.New("app administration unavailable")
	}
	switch action {
	case "install", "start", "stop", "remove":
	default:
		return webui.AppResult{}, errors.New("invalid operation")
	}
	if !m.mu.TryLock() {
		return webui.AppResult{Message: "An app operation is in progress. Refresh Apps after it finishes.", Unknown: true}, nil
	}
	defer m.mu.Unlock()
	target, root, port := m.target()
	id = target
	journal := m.journalPath(id)
	if raw, e := adminauth.ReadPrivate(journal); e == nil {
		var pending operationJournal
		if json.Unmarshal(raw, &pending) != nil {
			return webui.AppResult{}, errors.New("operation journal unreadable; administrative recovery required")
		}
		if m.settled(ctx, id, pending.Action) {
			if e = os.Remove(journal); e != nil {
				return webui.AppResult{}, e
			}
			return webui.AppResult{Message: fmt.Sprintf("Previous %s is now confirmed. No new %s request was sent; refresh Apps.", pending.Action, action)}, nil
		}
		return webui.AppResult{Message: "A previous " + pending.Action + " request still has an uncertain outcome. Status was polled; no new request was sent.", Unknown: true}, nil
	} else if !os.IsNotExist(e) {
		// ReadPrivate deliberately returns sanitized errors, so distinguish absence
		// with Lstat rather than mistaking an unsafe file for an absent journal.
		if _, se := os.Lstat(journal); !os.IsNotExist(se) {
			return webui.AppResult{}, errors.New("operation journal unavailable; administrative recovery required")
		}
	}
	if (action == "install" || action == "remove") && !m.credentialReady() {
		return webui.AppResult{Message: "Installation credentials are not provisioned; removal is blocked to preserve recovery."}, errors.New("app recovery is not ready")
	}
	if action == "install" {
		if d, e := m.api.Get(ctx, id); e == nil && d != nil {
			return webui.AppResult{Message: "This app already has a service record. Installation will not replace it."}, errors.New("service already exists")
		} else if !errors.Is(e, appadmin.ErrNotFound) {
			return webui.AppResult{}, errors.New("could not verify service absence")
		}
	} else {
		detail, e := m.api.Get(ctx, id)
		if e != nil || detail == nil || detail.ID != id {
			return webui.AppResult{}, errors.New("could not verify service record")
		}
		if action == "remove" {
			status, statusErr := m.api.Status(ctx, id)
			if statusErr != nil || status == nil || (status.RuntimeStatus() != "stopped" && status.RuntimeStatus() != "exited" && status.RuntimeStatus() != "created" && status.RuntimeStatus() != "dead") {
				return webui.AppResult{Message: "Stop this app and verify its stopped status before removing the service record."}, errors.New("confirmed stop required before removal")
			}
		}
		if action == "remove" || action == "stop" {
			if !strings.Contains(detail.ComposeFile, root+"/"+id+":/app/backend/data") {
				return webui.AppResult{Message: "The app uses an unrecognized data mount; this operation is blocked."}, errors.New("data preservation could not be verified")
			}
			backup := filepath.Join(m.private, "backups", time.Now().UTC().Format("20060102T150405.000000000Z")+"-"+id+".json")
			if e = m.writePrivate(backup, detail); e != nil {
				return webui.AppResult{}, errors.New("private service backup failed")
			}
		}
	}
	if e := m.writePrivate(journal, operationJournal{Action: action, Started: time.Now().UTC()}); e != nil {
		return webui.AppResult{}, errors.New("could not persist operation intent")
	}
	var callErr error
	switch action {
	case "install":
		_, callErr = m.api.Install(ctx, appadmin.InstallRequest{AppID: "open-webui", ServiceID: id, DataRoot: root, Port: port, CredentialFile: "/data/backend/pocket-console/private/open-webui.json"})
	case "start":
		_, callErr = m.api.Start(ctx, id)
	case "stop":
		_, callErr = m.api.Stop(ctx, id)
	case "remove":
		_, callErr = m.api.Remove(ctx, id)
	}
	// Every response, timeout, cancellation, interrupted body, or server failure
	// is followed by a read. The journal survives process restarts until the
	// expected state is observed; the mutation is never repeated automatically.
	if m.settled(ctx, id, action) {
		if e := os.Remove(journal); e != nil {
			return webui.AppResult{}, e
		}
		message := action + " confirmed by device status."
		if action == "install" {
			message = "Installation confirmed. The service was created; choose Start separately."
		}
		return webui.AppResult{Message: message}, nil
	}
	if definiteRejection(callErr) {
		_ = os.Remove(journal)
		return webui.AppResult{Message: "The device rejected the request. No automatic retry was attempted."}, errors.New("device rejected operation")
	}
	return webui.AppResult{Message: "Outcome unknown. Status was polled and the operation intent was saved. No automatic retry will occur.", Unknown: true}, nil
}
func definiteRejection(e error) bool {
	var a *appadmin.Error
	return errors.As(e, &a) && (a.Kind == appadmin.KindInvalid || a.Kind == appadmin.KindProtected || a.Kind == appadmin.KindConflict || a.Kind == appadmin.KindNotFound || (a.Status >= 400 && a.Status < 500))
}
