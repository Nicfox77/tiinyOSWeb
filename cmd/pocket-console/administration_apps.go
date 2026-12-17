package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"pocket-console/internal/adminauth"
	"pocket-console/internal/appadmin"
	"pocket-console/internal/modellane"
	"pocket-console/internal/webui"
)

type recordCreator interface {
	CreateRecord(context.Context, appadmin.ServiceDetail) error
}
type appTransaction struct {
	Action, Phase, Backup string
	Desired               appadmin.ServiceDetail
}

func (m *consoleAdministration) customApps() (map[string]appadmin.CustomApp, error) {
	out := map[string]appadmin.CustomApp{}
	path := filepath.Join(m.private, "managed-apps.json")
	raw, e := adminauth.ReadPrivate(path)
	if _, s := os.Lstat(path); os.IsNotExist(s) {
		return out, nil
	}
	if e != nil || json.Unmarshal(raw, &out) != nil {
		return nil, errors.New("Managed app configuration needs recovery")
	}
	for id, spec := range out {
		if id != spec.ID || appadmin.ValidateCustom(spec) != nil {
			return nil, errors.New("Invalid managed app configuration")
		}
	}
	return out, nil
}
func (m *consoleAdministration) transactionPath(id string) string {
	return filepath.Join(m.private, "app-transactions", id+".json")
}
func (m *consoleAdministration) managedID(id string) bool {
	if id == "open-webui" {
		return true
	}
	if appadmin.ValidateServiceID(id) != nil || !strings.HasPrefix(id, "community-") {
		return false
	}
	apps, e := m.customApps()
	if e != nil {
		return false
	}
	_, ok := apps[id]
	return ok
}
func (m *consoleAdministration) appAdministration(ctx context.Context, out *webui.Administration) {
	custom, e := m.customApps()
	if e != nil {
		out.Message = e.Error()
		return
	}
	out.Ready = true
	out.CredentialReady = m.apps.credentialReady()
	out.AppDataReady = m.prepareData != nil || m.appDataDirectoryReady()
	openIP := ""
	if iface, e := net.InterfaceByName("tailscale0"); e == nil {
		addresses, _ := iface.Addrs()
		for _, address := range addresses {
			ip, _, e := net.ParseCIDR(address.String())
			if e == nil && ip.To4() != nil {
				openIP = ip.String()
				break
			}
		}
	}
	if openIP == "" {
		if w, e := m.api.WiFiStatus(ctx); e == nil && w != nil && net.ParseIP(w.Address()) != nil {
			openIP = w.Address()
		}
	}
	ids := []string{"open-webui"}
	for id := range custom {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		a := webui.ManagedApp{ID: id, Name: id, Status: "not installed"}
		if id == "open-webui" {
			a.Name = "Open WebUI"
			a.Image = appadmin.OpenWebUIImage
			a.Port = "8080"
			a.DataPath = appadmin.DefaultDataRoot + "/open-webui"
		} else {
			a.OwnerUID = custom[id].OwnerUID
			a.OwnerGID = custom[id].OwnerGID
			a.Image = custom[id].Image
			a.Port = strconv.Itoa(custom[id].HostPort)
			a.DataPath = "/data/backend/pocket-apps/" + id
			if openIP != "" {
				a.OpenURL = "http://" + net.JoinHostPort(openIP, a.Port) + "/"
			}
		}
		if saved, e := m.savedAppRecord(id); e == nil && saved != nil {
			a.Image, _ = appadmin.ImageFromRecord(*saved)
		}
		d, e := m.apps.api.Get(ctx, id)
		if e == nil && d != nil {
			a.Status = "unknown"
			a.Image, _ = appadmin.ImageFromRecord(*d)
			if status, se := m.apps.api.Status(ctx, id); se == nil && status != nil {
				a.Status = status.RuntimeStatus()
			}
		} else if !errors.Is(e, appadmin.ErrNotFound) {
			a.Status = "unavailable"
		}
		backups, _ := filepath.Glob(filepath.Join(m.private, "app-backups", id+"-*.json"))
		sort.Sort(sort.Reverse(sort.StringSlice(backups)))
		for i, f := range backups {
			if i == 5 {
				break
			}
			a.Backups = append(a.Backups, filepath.Base(f))
		}
		out.Apps = append(out.Apps, a)
	}
	m.reconcileApps(ctx)
}
func (m *consoleAdministration) reconcileApps(ctx context.Context) {
	m.mu.Lock()
	jobs := append([]administrationJob{}, m.jobs...)
	m.mu.Unlock()
	for _, job := range jobs {
		if job.Group != "apps" || job.State != "unknown" {
			continue
		}
		settled := false
		raw, e := adminauth.ReadPrivate(m.transactionPath(job.Target))
		if e == nil {
			var tx appTransaction
			if json.Unmarshal(raw, &tx) == nil {
				d, e := m.apps.api.Get(ctx, job.Target)
				if e == nil && d != nil && d.ComposeFile == tx.Desired.ComposeFile {
					if m.rememberAppRecord(*d) == nil {
						settled = true
						_ = os.Remove(m.transactionPath(job.Target))
					}
				}
			}
		} else {
			switch job.Action {
			case "app-start", "app-stop":
				s, e := m.apps.api.Status(ctx, job.Target)
				if e == nil && s != nil {
					settled = job.Action == "app-start" && s.Running() || job.Action == "app-stop" && (s.RuntimeStatus() == "stopped" || s.RuntimeStatus() == "exited" || s.RuntimeStatus() == "created")
				}
			case "app-remove":
				_, e := m.apps.api.Get(ctx, job.Target)
				settled = errors.Is(e, appadmin.ErrNotFound)
			case "app-create", "app-install":
				d, e := m.apps.api.Get(ctx, job.Target)
				if e == nil && d != nil {
					specs, se := m.customApps()
					if spec, ok := specs[job.Target]; se == nil && ok {
						expected, _ := appadmin.CustomCompose(spec)
						settled = d.ComposeFile == expected
					}
				}
			}
		}
		if settled {
			m.finishAdminJob(job.ID, "completed", "Confirmed by current app state. No command was repeated.")
		}
	}
}
func (m *consoleAdministration) finishAdminJob(id, state, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.jobs {
		if m.jobs[i].ID == id {
			m.jobs[i].State = state
			m.jobs[i].Message = message
		}
	}
	if m.saveLocked() != nil {
		m.broken = true
	}
}
func (m *consoleAdministration) appAction(ctx context.Context, r webui.AdminRequest) (string, error) {
	if m.apps == nil {
		return "", errors.New("App management is unavailable")
	}
	if r.Action == "app-health" {
		if m.managedID(r.Target) {
			_ = m.checkLegacyAppIntent(ctx, r.Target)
		}
		if !m.managedID(r.Target) {
			return "", errors.New("Unknown managed app")
		}
		m.reconcileApps(ctx)
		status, e := m.apps.api.Status(ctx, r.Target)
		if e != nil || status == nil {
			return "", errors.New("App runtime status is unavailable")
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.jobs = append([]administrationJob{{ID: fmt.Sprint(time.Now().UnixNano()), Group: "apps", Action: r.Action, Target: r.Target, State: status.RuntimeStatus(), Message: "Runtime status checked. Open the app to verify its own account and inference configuration.", Started: time.Now().UTC().Format(time.RFC3339)}}, m.jobs...)
		if len(m.jobs) > 50 {
			m.jobs = m.jobs[:50]
		}
		return "Status checked", m.saveLocked()
	}
	switch r.Action {
	case "app-setup":
		r.Target = "open-webui"
	case "app-create":
		if m.prepareData == nil && !m.appDataDirectoryReady() {
			return "", errors.New("Managed custom app data setup is not installed")
		}
		custom, e := m.customApps()
		if e != nil {
			return "", e
		}
		if _, exists := custom[r.Target]; exists {
			return "", errors.New("This managed app already exists. Use Install, Update or Repair.")
		}
		spec, e := customRequest(r)
		if e != nil {
			return "", e
		}
		if conn, dialErr := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(spec.HostPort)), time.Second); dialErr == nil {
			conn.Close()
			return "", errors.New("The selected host port is already in use")
		}
	case "app-start", "app-stop", "app-remove", "app-update", "app-rollback", "app-install", "app-repair", "app-forget", "app-data-owner":
		if !m.managedID(r.Target) {
			return "", errors.New("Core services and unmanaged apps are protected")
		}
	default:
		return "", errors.New("Unknown app action")
	}
	if r.Action == "app-update" && !appadmin.ValidPinnedImage(r.Image) {
		return "", errors.New("Enter an explicitly tagged or digest-pinned image")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken {
		return "", errors.New("Administration journal needs recovery")
	}
	for _, j := range m.jobs {
		if j.Group == "apps" && (j.State == "working" || j.State == "unknown") {
			if r.Action != "app-repair" || j.State == "working" || j.Target != r.Target {
				return "", errors.New("An app operation is active or unresolved. Check health before another change.")
			}
		}
	}
	job := administrationJob{ID: fmt.Sprint(time.Now().UnixNano()), Group: "apps", Action: r.Action, Target: r.Target, State: "working", Message: "App operation saved. Persistent data will be retained.", Started: time.Now().UTC().Format(time.RFC3339)}
	m.jobs = append([]administrationJob{job}, m.jobs...)
	if len(m.jobs) > 50 {
		m.jobs = m.jobs[:50]
	}
	if e := m.saveLocked(); e != nil {
		m.broken = true
		return "", errors.New("Could not save app intent")
	}
	go m.runAppAdministration(job, r)
	return "App operation started", nil
}
func customRequest(r webui.AdminRequest) (appadmin.CustomApp, error) {
	uid, gid, e := parseDataOwner(r.OwnerUID, r.OwnerGID)
	if e != nil {
		return appadmin.CustomApp{}, e
	}
	host, _ := strconv.Atoi(r.HostPort)
	container, _ := strconv.Atoi(r.ContainerPort)
	spec := appadmin.CustomApp{ID: r.Target, Image: r.Image, DataPath: r.DataPath, HostPort: host, ContainerPort: container, OwnerUID: uid, OwnerGID: gid}
	if strings.TrimSpace(r.Environment) != "" {
		if len(r.Environment) > 4096 || json.Unmarshal([]byte(r.Environment), &spec.Environment) != nil {
			return spec, errors.New("Environment must be a JSON object of string values (at most 4 KiB)")
		}
	}
	return spec, appadmin.ValidateCustom(spec)
}
func (m *consoleAdministration) runAppAdministration(job administrationJob, r webui.AdminRequest) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	if !m.apps.mu.TryLock() {
		m.finishAdminJob(job.ID, "refused", "Another app operation is active. Nothing was sent.")
		return
	}
	defer m.apps.mu.Unlock()
	e := m.performApp(ctx, r)
	if e == nil && r.Action == "app-repair" {
		m.mu.Lock()
		for i := range m.jobs {
			j := &m.jobs[i]
			if j.Target == r.Target && j.Group == "apps" && j.State == "unknown" {
				j.State = "resolved"
				j.Message = "Explicit repair confirmed the saved app configuration."
			}
		}
		_ = m.saveLocked()
		m.mu.Unlock()
	}
	if e == nil {
		m.finishAdminJob(job.ID, "completed", "App operation verified. Persistent app data was retained. Start and open the app separately after installation or update.")
	} else {
		state := "refused"
		if errors.Is(e, errAppUncertain) {
			state = "unknown"
		}
		if _, statErr := os.Lstat(m.transactionPath(r.Target)); statErr == nil {
			state = "unknown"
		}
		m.finishAdminJob(job.ID, state, e.Error())
	}
}
func (m *consoleAdministration) performApp(ctx context.Context, r webui.AdminRequest) error {
	if r.Target != "" {
		if e := m.checkLegacyAppIntent(ctx, r.Target); e != nil {
			return e
		}
	}
	creator, ok := m.apps.api.(recordCreator)
	if !ok {
		return errors.New("Managed installation is unavailable")
	}
	if r.Action == "app-setup" {
		if m.apps.credentialReady() {
			return nil
		}
		if len(r.Password) < 16 {
			return errors.New("Enter the application gateway API key to finish Open WebUI setup")
		}
		secret, e := appadmin.NewSecret()
		if e != nil {
			return errors.New("Could not generate the app session secret")
		}
		return m.apps.writePrivate(filepath.Join(m.private, "open-webui.json"), map[string]string{appadmin.CredentialOpenAIKey: r.Password, appadmin.CredentialWebUISecret: secret})
	}
	txPath := m.transactionPath(r.Target)
	if raw, e := adminauth.ReadPrivate(txPath); e == nil {
		var tx appTransaction
		if json.Unmarshal(raw, &tx) != nil {
			return errors.New("Private app transaction needs recovery")
		}
		d, e := m.apps.api.Get(ctx, r.Target)
		if e == nil && d != nil && d.ComposeFile == tx.Desired.ComposeFile {
			_ = os.Remove(txPath)
			return nil
		}
		if r.Action == "app-repair" && tx.Phase == "refused-create" && errors.Is(e, appadmin.ErrNotFound) {
			tx.Phase = "creating"
			if modellane.Save(txPath, tx) != nil {
				return errors.New("Could not save repair intent")
			}
			return m.createAndVerify(ctx, creator, txPath, tx)
		}
		return errors.New("An earlier app replacement is unresolved. Its saved configuration and data are retained; no command was repeated")
	} else if _, e := os.Lstat(txPath); !os.IsNotExist(e) {
		return errors.New("Private app transaction needs recovery")
	}
	if r.Action == "app-create" || r.Action == "app-install" {
		if r.Action == "app-install" {
			saved, e := m.savedAppRecord(r.Target)
			if e != nil {
				return e
			}
			if saved != nil {
				return m.installRecord(ctx, creator, *saved)
			}
		}
		specs, e := m.customApps()
		if e != nil {
			return e
		}
		spec, exists := specs[r.Target]
		if r.Action == "app-create" {
			if _, getErr := m.apps.api.Get(ctx, r.Target); !errors.Is(getErr, appadmin.ErrNotFound) {
				return errors.New("This service ID is already present or could not be checked; nothing was claimed or replaced")
			}
			spec, e = customRequest(r)
			if e != nil {
				return e
			}
			specs[r.Target] = spec
			if modellane.Save(filepath.Join(m.private, "managed-apps.json"), specs) != nil {
				return errors.New("Could not save app settings")
			}
		} else if !exists {
			if r.Target != "open-webui" {
				return errors.New("App settings unavailable")
			}
			if !m.apps.credentialReady() {
				return errors.New("Finish Open WebUI credential setup first")
			}
			compose, e := appadmin.BuildCompose("open-webui", appadmin.BuildOptions{ServiceID: "open-webui", CredentialFile: "/data/backend/pocket-console/private/open-webui.json", DataRoot: appadmin.DefaultDataRoot, Port: 8080})
			if e != nil {
				return errors.New("Could not prepare the approved app")
			}
			return m.installRecord(ctx, creator, appadmin.ServiceDetail{ID: "open-webui", Name: "Open WebUI", ComposeFile: compose})
		}
		if e := m.initializeAppData(spec); e != nil {
			return e
		}
		compose, e := appadmin.CustomCompose(spec)
		if e != nil {
			return e
		}
		return m.installRecord(ctx, creator, appadmin.ServiceDetail{ID: spec.ID, Name: spec.ID, Description: "Owner-managed community container", ComposeFile: compose})
	}
	if r.Action == "app-forget" {
		if r.Target == "open-webui" {
			return errors.New("The approved package cannot be forgotten")
		}
		if _, e := m.apps.api.Get(ctx, r.Target); !errors.Is(e, appadmin.ErrNotFound) {
			return errors.New("Remove the service record before forgetting its settings")
		}
		specs, e := m.customApps()
		if e != nil {
			return e
		}
		if spec, ok := specs[r.Target]; ok {
			backup := filepath.Join(m.private, "app-config-backups", r.Target+"-"+fmt.Sprint(time.Now().UnixNano())+".json")
			if m.apps.writePrivate(backup, spec) != nil {
				return errors.New("Could not back up private app settings")
			}
		}
		delete(specs, r.Target)
		return modellane.Save(filepath.Join(m.private, "managed-apps.json"), specs)
	}
	d, e := m.apps.api.Get(ctx, r.Target)
	if e != nil || d == nil {
		return errors.New("App record is unavailable; use Install if it is absent")
	}
	if r.Action == "app-start" {
		_, e = m.apps.api.Start(ctx, r.Target)
		status, se := m.apps.api.Status(ctx, r.Target)
		if se == nil && status != nil && status.Running() {
			return nil
		}
		return fmt.Errorf("Start is not yet verified. Check health; it will not be repeated automatically: %w", errAppUncertain)
	}
	status, e := m.apps.api.Status(ctx, r.Target)
	if e != nil || status == nil {
		return errors.New("Could not verify the app runtime state")
	}
	if r.Action == "app-stop" {
		_, e = m.apps.api.Stop(ctx, r.Target)
		status, se := m.apps.api.Status(ctx, r.Target)
		if se == nil && status != nil && !status.Running() && (status.RuntimeStatus() == "stopped" || status.RuntimeStatus() == "exited" || status.RuntimeStatus() == "created") {
			return nil
		}
		return fmt.Errorf("Stop is not yet verified. Check health; no request was repeated: %w", errAppUncertain)
	}
	switch status.RuntimeStatus() {
	case "stopped", "exited", "created", "dead":
	default:
		return errors.New("Stop this app before update, rollback or removal")
	}
	if r.Action == "app-data-owner" {
		if r.Target == "open-webui" {
			return errors.New("Approved Open WebUI data ownership is managed by its package")
		}
		uid, gid, e := parseDataOwner(r.OwnerUID, r.OwnerGID)
		if e != nil {
			return e
		}
		specs, e := m.customApps()
		if e != nil {
			return e
		}
		spec, ok := specs[r.Target]
		if !ok {
			return errors.New("Custom app settings unavailable")
		}
		spec.OwnerUID = uid
		spec.OwnerGID = gid
		if e = m.initializeAppData(spec); e != nil {
			return e
		}
		specs[r.Target] = spec
		return modellane.Save(filepath.Join(m.private, "managed-apps.json"), specs)
	}
	backup := filepath.Join(m.private, "app-backups", r.Target+"-"+time.Now().UTC().Format("20060102T150405.000000000Z")+".json")
	if e = m.apps.writePrivate(backup, d); e != nil {
		return errors.New("Could not save a private service backup; nothing removed")
	}
	if r.Action == "app-remove" {
		if e = m.rememberAppRecord(*d); e != nil {
			return errors.New("Could not preserve the reinstall configuration; nothing removed")
		}
		_, e = m.apps.api.Remove(ctx, r.Target)
		_, readErr := m.apps.api.Get(ctx, r.Target)
		if errors.Is(readErr, appadmin.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("Service removal is not yet verified. Its data and private backup were retained: %w", errAppUncertain)
	}
	desired := *d
	switch r.Action {
	case "app-update":
		desired, e = appadmin.RecordWithImage(*d, r.Image)
		if e != nil {
			return e
		}
	case "app-rollback":
		if filepath.Base(r.Value) != r.Value || !strings.HasPrefix(r.Value, r.Target+"-") {
			return errors.New("Select an exact private service backup")
		}
		raw, e := adminauth.ReadPrivate(filepath.Join(m.private, "app-backups", r.Value))
		if e != nil || json.Unmarshal(raw, &desired) != nil || desired.ID != r.Target {
			return errors.New("The selected service backup is unavailable")
		}
	default:
		return errors.New("There is no failed app replacement to repair")
	}
	tx := appTransaction{Action: r.Action, Phase: "removing", Backup: filepath.Base(backup), Desired: desired}
	if e = modellane.Save(txPath, tx); e != nil {
		return errors.New("Could not persist replacement intent")
	}
	_, e = m.apps.api.Remove(ctx, r.Target)
	_, readErr := m.apps.api.Get(ctx, r.Target)
	if !errors.Is(readErr, appadmin.ErrNotFound) {
		return errors.New("Replacement paused: the original record is not confirmed absent. No request will be repeated")
	}
	tx.Phase = "creating"
	if e = modellane.Save(txPath, tx); e != nil {
		return errors.New("Replacement paused before creation; private service backup retained")
	}
	return m.createAndVerify(ctx, creator, txPath, tx)
}
func (m *consoleAdministration) installRecord(ctx context.Context, c recordCreator, d appadmin.ServiceDetail) error {
	_, e := m.apps.api.Get(ctx, d.ID)
	if !errors.Is(e, appadmin.ErrNotFound) {
		return errors.New("Installation requires a verified absent service record")
	}
	tx := appTransaction{Action: "install", Phase: "creating", Desired: d}
	p := m.transactionPath(d.ID)
	if modellane.Save(p, tx) != nil {
		return errors.New("Could not save installation intent")
	}
	return m.createAndVerify(ctx, c, p, tx)
}
func (m *consoleAdministration) createAndVerify(ctx context.Context, c recordCreator, path string, tx appTransaction) error {
	e := c.CreateRecord(ctx, tx.Desired)
	d, readErr := m.apps.api.Get(ctx, tx.Desired.ID)
	if readErr == nil && d != nil && d.ComposeFile == tx.Desired.ComposeFile {
		if m.rememberAppRecord(*d) != nil {
			return errors.New("The app exists, but its reinstall configuration could not be saved; private intent retained")
		}
		if os.Remove(path) != nil {
			return errors.New("App created, but private intent could not be cleared")
		}
		return nil
	}
	if definiteRejection(e) {
		tx.Phase = "refused-create"
		_ = modellane.Save(path, tx)
		return errors.New("The device refused creation. Use Repair after reviewing the app configuration; data and service backup were retained")
	}
	return fmt.Errorf("App creation outcome is unknown. Check health; no request will be repeated: %w", errAppUncertain)
}

var errAppUncertain = errors.New("Outcome is uncertain; observe status before another change")

func (m *consoleAdministration) checkLegacyAppIntent(ctx context.Context, id string) error {
	path := m.apps.journalPath(id)
	raw, e := adminauth.ReadPrivate(path)
	if _, statErr := os.Lstat(path); os.IsNotExist(statErr) {
		return nil
	}
	var prior operationJournal
	if e != nil || json.Unmarshal(raw, &prior) != nil {
		return errors.New("An earlier app journal needs recovery")
	}
	if m.apps.settled(ctx, id, prior.Action) {
		if e = os.Remove(path); e != nil {
			return errors.New("The prior app intent could not be cleared")
		}
		return nil
	}
	return fmt.Errorf("Earlier app operation remains unresolved; no request was sent: %w", errAppUncertain)
}

// Preserve the last verified service spec for data-preserving reinstallation.
// A removed app must not fall back to an older catalog image against a newer DB.
func (m *consoleAdministration) rememberAppRecord(record appadmin.ServiceDetail) error {
	if record.ID != "open-webui" {
		specs, e := m.customApps()
		if e != nil {
			return e
		}
		spec, ok := specs[record.ID]
		if !ok {
			return errors.New("Managed app settings unavailable")
		}
		image, e := appadmin.ImageFromRecord(record)
		if e != nil {
			return errors.New("The app image could not be preserved")
		}
		spec.Image = image
		specs[record.ID] = spec
		if e = modellane.Save(filepath.Join(m.private, "managed-apps.json"), specs); e != nil {
			return e
		}
	}
	return modellane.Save(filepath.Join(m.private, "app-records", record.ID+".json"), record)
}
func (m *consoleAdministration) savedAppRecord(id string) (*appadmin.ServiceDetail, error) {
	path := filepath.Join(m.private, "app-records", id+".json")
	raw, e := adminauth.ReadPrivate(path)
	if _, statErr := os.Lstat(path); os.IsNotExist(statErr) {
		return nil, nil
	}
	var record appadmin.ServiceDetail
	if e != nil || json.Unmarshal(raw, &record) != nil || record.ID != id {
		return nil, errors.New("The saved app service configuration needs recovery")
	}
	return &record, nil
}
