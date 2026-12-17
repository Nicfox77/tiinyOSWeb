package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"pocket-console/internal/adminauth"
	"pocket-console/internal/modelctl"
	"pocket-console/internal/modellane"
	"pocket-console/internal/webui"
)

type modelJob struct {
	Sent                                       bool
	ID, Action, ModelID, Phase, State, Message string
	Targets                                    []string
	Index                                      int
	Progress                                   *float64
	Started, Updated                           time.Time
}
type managedModels struct {
	catalogMu                   sync.Mutex
	storageMu                   sync.Mutex
	online                      []modelctl.Model
	onlineAt                    time.Time
	storageAt                   time.Time
	storageTotal, storageUnique int64
	api                         *modelctl.Client
	factory                     func() (*modelctl.Client, error)
	lane                        *modellane.Lane
	dir                         string
	free                        func(context.Context) (int64, error)
	mu                          sync.Mutex
	active                      map[string]*modelJob
	history                     []modelJob
	queue                       []modelJob
	interrupt                   bool
}

func jobKind(action string) string {
	if action == "download" || action == "cancel-download" {
		return "download"
	}
	if action == "interrupt" || action == "interrupt-all" {
		return "interrupt"
	}
	return "control"
}
func (m *managedModels) path(kind string) string { return filepath.Join(m.dir, "active-"+kind+".json") }
func newManagedModels(config modelctl.Config, lane *modellane.Lane, dir string, free func(context.Context) (int64, error)) (*managedModels, error) {
	factory := func() (*modelctl.Client, error) { return modelctl.New(config) }
	api, e := factory()
	if e != nil {
		return nil, e
	}
	m := &managedModels{api: api, factory: factory, lane: lane, dir: dir, free: free, active: map[string]*modelJob{}}
	if e = os.MkdirAll(dir, 0700); e != nil {
		return nil, e
	}
	var manifest struct {
		Interrupt bool `json:"interrupt_verified"`
	}
	raw, _ := os.ReadFile(filepath.Join(lane.Dir, "installation.json"))
	_ = json.Unmarshal(raw, &manifest)
	m.interrupt = manifest.Interrupt
	for _, kind := range []string{"control", "download", "interrupt"} {
		raw, e := adminauth.ReadPrivate(m.path(kind))
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			if _, s := os.Lstat(m.path(kind)); os.IsNotExist(s) {
				continue
			}
			return nil, errors.New("model journal needs recovery")
		}
		var job modelJob
		if json.Unmarshal(raw, &job) != nil || len(job.ID) != 32 || jobKind(job.Action) != kind || job.ModelID == "" || job.Index < 0 || (job.Action == "unload-all" && (len(job.Targets) == 0 || job.Index >= len(job.Targets))) {
			return nil, errors.New("invalid model operation journal")
		}
		m.active[kind] = &job
	}
	files, _ := filepath.Glob(filepath.Join(dir, "history", "*.json"))
	for _, file := range files {
		raw, e := adminauth.ReadPrivate(file)
		var job modelJob
		if e == nil && json.Unmarshal(raw, &job) == nil {
			m.history = append(m.history, job)
		}
	}
	sort.Slice(m.history, func(i, j int) bool { return m.history[i].Updated.After(m.history[j].Updated) })
	if len(m.history) > 30 {
		m.history = m.history[:30]
	}
	if raw, e := adminauth.ReadPrivate(filepath.Join(dir, "download-queue.json")); e == nil {
		if json.Unmarshal(raw, &m.queue) != nil || len(m.queue) > 20 {
			return nil, errors.New("download queue needs recovery")
		}
		seen := map[string]bool{}
		for _, job := range m.queue {
			if len(job.ID) != 32 || job.Action != "download" || job.ModelID == "" || job.Sent || job.Phase != "queued" || seen[job.ModelID] {
				return nil, errors.New("invalid queued download")
			}
			seen[job.ModelID] = true
		}
	} else if _, e := os.Lstat(filepath.Join(dir, "download-queue.json")); !os.IsNotExist(e) {
		return nil, errors.New("download queue unavailable")
	}
	// Promotion saves active intent first. A crash between the two saves must
	// never create a second request for the same accepted queue entry.
	filtered := m.queue[:0]
	for _, j := range m.queue {
		duplicate := false
		for _, a := range m.active {
			if a.ID == j.ID {
				duplicate = true
			}
		}
		if _, e := os.Stat(filepath.Join(dir, "history", j.ID+".json")); e == nil {
			duplicate = true
		}
		if !duplicate {
			filtered = append(filtered, j)
		}
	}
	m.queue = filtered
	if e = m.saveQueueLocked(); e != nil {
		return nil, e
	}
	startup := []*modelJob{}
	for _, job := range m.active {
		startup = append(startup, job)
	}
	for _, job := range startup {
		go m.run(job, true)
	}
	m.mu.Lock()
	m.startNextLocked()
	m.mu.Unlock()
	return m, nil
}
func batchID(ids []string) string {
	ids = append([]string{}, ids...)
	sort.Strings(ids)
	sum := sha256.Sum256([]byte(strings.Join(ids, "\x00")))
	return "loaded-" + hex.EncodeToString(sum[:8])
}
func residentIDs(r modelctl.Running) []string {
	ids := map[string]bool{}
	for _, id := range r.IDs {
		ids[id] = true
	}
	for _, inst := range r.Instances.Running {
		ids[inst.ModelID] = true
	}
	out := []string{}
	for id := range ids {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
func modelFields(model modelctl.Model) []webui.Field {
	keys := []string{}
	for k := range model.Details {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := []webui.Field{}
	for _, k := range keys {
		out = append(out, webui.Field{Label: k, Value: model.Details[k]})
	}
	return out
}
func (m *managedModels) Models(ctx context.Context) webui.ModelCatalog {
	out := webui.ModelCatalog{Budget: "Unknown", TasksMessage: "Native task reporting is unavailable; managed gateway activity and console jobs are shown separately."}
	var installed, online []modelctl.Model
	var running modelctl.Running
	var tasks modelctl.Tasks
	var ie, re, oe, te, se, fe error
	var total, unique, free int64
	var wg sync.WaitGroup
	wg.Go(func() { installed, ie = m.api.Installed(ctx) })
	wg.Go(func() { running, re = m.api.Running(ctx) })
	wg.Go(func() { online, oe = m.onlineCatalog(ctx) })
	wg.Go(func() { tasks, te = m.api.Tasks(ctx) })
	wg.Go(func() { total, unique, se = m.storage(ctx) })
	wg.Go(func() { free, fe = m.free(ctx) })
	wg.Wait()
	if ie != nil || re != nil {
		out.Blocked = "Installed or running model state is unavailable. No model change can be confirmed."
	}
	if se == nil {
		out.Storage = fmt.Sprintf("%.2f GiB in models · %.2f GiB unique on disk", float64(total)/(1<<30), float64(unique)/(1<<30))
	}
	if fe == nil {
		out.FreeSpace = fmt.Sprintf("%.2f GiB free", float64(free)/(1<<30))
	}
	if oe != nil {
		out.OnlineError = "The online model catalog is unavailable. Installed models remain separate."
	}
	if ie == nil && re == nil {
		if used, e := modelctl.ResidencyBudget(installed, running); e == nil {
			out.BudgetUsed = &used
			out.Budget = fmt.Sprintf("%g / 100 used · %g units free", used, 100-used)
		}
	}
	m.mu.Lock()
	control := m.active["control"]
	download := m.active["download"]
	interrupt := m.active["interrupt"]
	for _, job := range m.active {
		out.Jobs = append(out.Jobs, jobView(*job))
	}
	for _, job := range m.history {
		out.History = append(out.History, jobView(job))
	}
	queued := map[string]bool{}
	if download != nil {
		queued[download.ModelID] = true
	}
	for i, job := range m.queue {
		queued[job.ModelID] = true
		v := jobView(job)
		v.Message = fmt.Sprintf("Queue position %d. Starts after the current download is verified; space is checked again before transfer.", i+1)
		out.Jobs = append(out.Jobs, v)
	}
	m.mu.Unlock()
	// Copy only scalar state after releasing the mutex; worker records are snapshots.
	controlBusy := control != nil || interrupt != nil
	if controlBusy {
		out.Pending = true
		out.Message = "A model state operation is running or being reconciled. Its write will not be repeated."
	}
	installedSet := map[string]bool{}
	for _, model := range installed {
		installedSet[model.ID] = model.InstalledComplete()
		rows := modelRows([]modelctl.Model{model}, &running)
		row := rows[0]
		row.Details = modelFields(model)
		row.Resident = running.StateFor(model.ID) != modelctl.StateAbsent
		if model.SizeBytes > 0 {
			row.Size = fmt.Sprintf("%.2f GiB", float64(model.SizeBytes)/(1<<30))
		}
		if out.Blocked == "" && !controlBusy {
			if model.InstalledComplete() {
				if running.StateFor(model.ID) == modelctl.StateAbsent {
					row.Actions = []string{"delete"}
					if download != nil && download.ModelID == model.ID {
						row.Actions = nil
					}
					if out.BudgetUsed != nil && model.NPUUsage != nil && *model.NPUUsage <= 100-*out.BudgetUsed {
						row.Actions = append([]string{"load"}, row.Actions...)
					}
				} else {
					row.Actions = []string{"unload"}
					if m.interrupt && interrupt == nil && model.CanChat() && running.StateFor(model.ID) == modelctl.StateReady {
						row.Actions = append(row.Actions, "interrupt")
					}
				}
			} else if download == nil || download.ModelID == model.ID {
				row.Actions = []string{"cancel-download"}
			}
		}
		row.Action = ""
		out.Installed = append(out.Installed, row)
	}
	if out.Blocked == "" && !controlBusy {
		ids := residentIDs(running)
		if len(ids) > 0 {
			out.UnloadAllID = batchID(ids)
			out.BatchTargets = ids
		}
	}
	for _, model := range installed {
		if model.CanChat() && running.StateFor(model.ID) == modelctl.StateReady && m.interrupt && !controlBusy && interrupt == nil {
			out.CanInterruptAll = true
		}
	}
	for _, model := range online {
		row := modelRows([]modelctl.Model{model}, nil)[0]
		row.Details = modelFields(model)
		if model.SizeBytes > 0 {
			row.Size = fmt.Sprintf("%.2f GiB", float64(model.SizeBytes)/(1<<30))
		}
		if !installedSet[model.ID] && !queued[model.ID] && out.Blocked == "" && fe == nil && downloadFits(model.SizeBytes, free) {
			row.Actions = []string{"download"}
		}
		out.Online = append(out.Online, row)
	}
	if te == nil && tasks.Supported {
		out.TasksMessage = "Device-reported inference tasks"
		for _, task := range tasks.Items {
			out.Tasks = append(out.Tasks, webui.TaskInfo{Name: task.Name, ModelID: task.ModelID, Source: "Device"})
		}
	}
	if data := m.lane.Inference(); data != nil {
		why, _ := data["why"].(string)
		out.Tasks = append(out.Tasks, webui.TaskInfo{Name: why, Source: "Coordinated inference gateway"})
	}
	out.Watch = true
	return out
}
func jobView(job modelJob) webui.ModelJob {
	return webui.ModelJob{ID: job.ID, Action: job.Action, ModelID: job.ModelID, State: job.State, Message: job.Message, Progress: job.Progress, Started: job.Started.Format(time.RFC3339)}
}
func (m *managedModels) saveLocked(job *modelJob) error {
	job.Updated = time.Now().UTC()
	return modellane.Save(m.path(jobKind(job.Action)), job)
}
func (m *managedModels) update(job *modelJob, state, message string, p *float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job.State, job.Message, job.Progress = state, message, p
	_ = m.saveLocked(job)
}
func (m *managedModels) finish(job *modelJob, state, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job.State, job.Message, job.Phase = state, message, "done"
	job.Updated = time.Now().UTC()
	if e := modellane.Save(filepath.Join(m.dir, "history", job.ID+".json"), job); e != nil {
		job.State = "unknown"
		job.Message = "Could not persist the result; recovery is required."
		_ = m.saveLocked(job)
		return
	}
	if jobKind(job.Action) == "control" {
		if e := m.lane.Clear(job.ID); e != nil {
			job.State = "unknown"
			job.Message = "Shared intent remains unresolved."
			_ = m.saveLocked(job)
			return
		}
	}
	if jobKind(job.Action) == "interrupt" {
		if e := m.lane.ClearInterrupt(job.ID); e != nil {
			job.State = "unknown"
			job.Message = "The interruption intent remains unresolved."
			_ = m.saveLocked(job)
			return
		}
	}
	if e := os.Remove(m.path(jobKind(job.Action))); e != nil {
		job.State = "unknown"
		_ = m.saveLocked(job)
		return
	}
	delete(m.active, jobKind(job.Action))
	m.history = append([]modelJob{*job}, m.history...)
	if len(m.history) > 30 {
		m.history = m.history[:30]
	}
	if jobKind(job.Action) == "download" {
		m.startNextLocked()
	}
}
func (m *managedModels) ModelAction(ctx context.Context, id, action string) error {
	allowed := map[string]bool{"load": true, "unload": true, "delete": true, "download": true, "cancel-download": true, "unload-all": true, "interrupt": true, "interrupt-all": true}
	if !allowed[action] {
		return errors.New("model action unavailable")
	}
	catalog := m.Models(ctx)
	valid := false
	for _, rows := range [][]webui.ControlModel{catalog.Installed, catalog.Online} {
		for _, row := range rows {
			if row.ID == id {
				for _, a := range row.Actions {
					if a == action {
						valid = true
					}
				}
			}
		}
	}
	if action == "unload-all" && id == catalog.UnloadAllID && id != "" {
		valid = true
	}
	if action == "interrupt-all" && id == "all" && catalog.CanInterruptAll {
		valid = true
	}
	if action == "cancel-download" {
		for _, job := range catalog.Jobs {
			if job.ModelID == id && job.Action == "download" {
				valid = true
			}
		}
	}
	if !valid {
		return errors.New("the model state changed; review current controls")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if action == "cancel-download" {
		for i, job := range m.queue {
			if job.ModelID != id {
				continue
			}
			job.State = "cancelled"
			job.Phase = "done"
			job.Message = "Removed from the queue before any device request was sent."
			job.Updated = time.Now().UTC()
			if e := modellane.Save(filepath.Join(m.dir, "history", job.ID+".json"), job); e != nil {
				return e
			}
			m.queue = append(m.queue[:i], m.queue[i+1:]...)
			m.history = append([]modelJob{job}, m.history...)
			return m.saveQueueLocked()
		}
	}
	if action == "cancel-download" && m.active["download"] != nil {
		job := m.active["download"]
		if job.ModelID != id || job.Phase == "cancelling" {
			return errors.New("a different download owns the operation")
		}
		// Persist cancellation intent before the worker sends the sole delete.
		job.Phase = "cancel-requested"
		return m.saveLocked(job)
	}
	kind := jobKind(action)
	if kind == "download" {
		// Imports reserve the device across conversion/registry changes. The
		// import admission check shares mu, so a queued download cannot slip in
		// between that check and the durable Python ownership marker.
		for _, name := range []string{"control.json", "maintenance.json"} {
			if _, err := os.Lstat(filepath.Join(m.lane.Dir, name)); !os.IsNotExist(err) {
				return errors.New("device control is reserved; finish or observe the existing operation first")
			}
		}
	}
	if (m.active[kind] != nil && action != "download") || (kind == "control" && m.active["interrupt"] != nil) {
		return errors.New("another operation already owns this lane")
	}
	bytes := make([]byte, 16)
	if _, e := rand.Read(bytes); e != nil {
		return e
	}
	job := &modelJob{ID: hex.EncodeToString(bytes), Action: action, ModelID: id, Phase: "queued", State: "queued", Started: time.Now().UTC()}
	if action == "download" {
		if active := m.active["download"]; active != nil && active.ModelID == id {
			return errors.New("this model is already downloading")
		}
		for _, q := range m.queue {
			if q.ModelID == id {
				return errors.New("this model is already queued")
			}
		}
		if len(m.queue) >= 20 {
			return errors.New("the download queue is full (20 waiting models)")
		}
		m.queue = append(m.queue, *job)
		if e := m.saveQueueLocked(); e != nil {
			m.queue = m.queue[:len(m.queue)-1]
			return e
		}
		m.startNextLocked()
		return nil
	}
	if action == "unload-all" {
		running, e := m.api.Running(ctx)
		if e != nil {
			return e
		}
		job.Targets = residentIDs(running)
		if batchID(job.Targets) != id {
			return errors.New("the loaded model set changed")
		}
	}
	if e := m.saveLocked(job); e != nil {
		return e
	}
	m.active[kind] = job
	go m.run(job, false)
	return nil
}

func (m *managedModels) saveQueueLocked() error {
	return modellane.Save(filepath.Join(m.dir, "download-queue.json"), m.queue)
}
func (m *managedModels) startNextLocked() {
	if m.active["download"] != nil || len(m.queue) == 0 {
		return
	}
	job := m.queue[0]
	if e := m.saveLocked(&job); e != nil {
		return
	}
	m.active["download"] = &job
	m.queue = m.queue[1:]
	if e := m.saveQueueLocked(); e != nil {
		job.State = "unknown"
		job.Message = "Queue promotion could not be persisted. Nothing was sent; recovery is required."
		_ = m.saveLocked(&job)
		return
	}
	go m.run(&job, false)
}

func (m *managedModels) onlineCatalog(ctx context.Context) ([]modelctl.Model, error) {
	m.catalogMu.Lock()
	defer m.catalogMu.Unlock()
	if time.Since(m.onlineAt) < time.Minute {
		return m.online, nil
	}
	rows, e := m.api.OnlineCatalog(ctx)
	if e == nil {
		m.online = rows
		m.onlineAt = time.Now()
	}
	return rows, e
}
func (m *managedModels) storage(ctx context.Context) (int64, int64, error) {
	m.storageMu.Lock()
	defer m.storageMu.Unlock()
	if time.Since(m.storageAt) < 30*time.Second {
		return m.storageTotal, m.storageUnique, nil
	}
	total, unique, e := m.api.Storage(ctx)
	if e == nil {
		m.storageAt = time.Now()
		m.storageTotal = total
		m.storageUnique = unique
	}
	return total, unique, e
}

// The vendor online catalog can omit size. Require a larger free-space floor
// in that case, and disclose the unknown final size in the confirmation.
func downloadFits(size, free int64) bool {
	if size <= 0 {
		return free >= 10<<30
	}
	return free >= 2<<30 && size <= (free-(2<<30))/2
}
