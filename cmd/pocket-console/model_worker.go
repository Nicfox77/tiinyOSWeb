package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"pocket-console/internal/modelctl"
	"pocket-console/internal/modellane"
	"strings"
	"time"
)

func permission(ctx context.Context, id string, action modelctl.Action) context.Context {
	return context.WithValue(ctx, modelPermissionKey{}, modelPermission{ID: id, Action: action})
}
func (m *managedModels) run(job *modelJob, restore bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	maintenanceWait, maintenanceStop := context.WithTimeout(ctx, 2*time.Minute)
	for {
		if _, e := os.Lstat(filepath.Join(m.lane.Dir, "maintenance.json")); os.IsNotExist(e) {
			break
		}
		select {
		case <-maintenanceWait.Done():
			maintenanceStop()
			m.update(job, "unknown", "Native maintenance remains unresolved. No command was sent.", nil)
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
	maintenanceStop()
	api, e := m.factory()
	if e != nil {
		m.update(job, "unknown", "The model client could not start.", nil)
		return
	}
	kind := jobKind(job.Action)
	m.mu.Lock()
	savedPhase := job.Phase
	savedIndex := job.Index
	m.mu.Unlock()
	if restore && savedPhase == "queued" && kind != "download" {
		m.finish(job, "interrupted", "The console restarted before this command was sent. Submit a fresh request.")
		return
	}
	if kind == "download" {
		// This phase is saved before preflight; sent intent is persisted before
		// every native download. A never-sent promoted queue entry may resume.
		if restore && savedPhase == "queued" {
			restore = false
		}
		m.download(ctx, api, job, restore)
		return
	}
	if kind == "interrupt" {
		if e = m.lane.SaveInterrupt(modellane.Record{ID: job.ID, Action: job.Action, Model: job.ModelID}); e != nil {
			m.update(job, "unknown", "Could not persist interruption ownership.", nil)
			return
		}
		if restore {
			_ = m.lane.SaveInterrupt(modellane.Record{ID: job.ID, Action: job.Action, Model: job.ModelID})
			m.update(job, "unknown", "The interruption outcome is unknown; no request was repeated.", nil)
			return
		}
		m.mu.Lock()
		job.Phase = "sent"
		e = m.saveLocked(job)
		m.mu.Unlock()
		if e != nil {
			m.update(job, "unknown", "Could not persist interruption intent.", nil)
			return
		}
		id := job.ModelID
		if job.Action == "interrupt-all" {
			id = "all"
		}
		e = api.Interrupt(permission(ctx, id, modelctl.ActionInterrupt), id)
		if errors.Is(e, modelctl.ErrAmbiguous) {
			m.update(job, "unknown", "The interruption reply was lost. New managed inference is blocked until this outcome is resolved.", nil)
			return
		}
		if errors.Is(e, modelctl.ErrNoActive) {
			m.finish(job, "idle", "No active chat generation was interrupted. Models remain loaded.")
		} else if e != nil {
			m.finish(job, "unverified", "The device did not confirm interruption. No request was retried.")
		} else {
			m.finish(job, "requested", "Interruption accepted by the device. Models remain loaded.")
		}
		return
	}
	acquireCtx, acquireCancel := context.WithTimeout(ctx, 2*time.Minute)
	release, e := m.lane.Acquire(acquireCtx, job.ID)
	acquireCancel()
	if e != nil {
		if !restore {
			m.finish(job, "busy", "The device is busy or another operation is unresolved. Nothing was sent.")
		} else {
			m.update(job, "unknown", "Waiting for the existing operation's shared lane.", nil)
		}
		return
	}
	defer release()
	if e = m.lane.Save(modellane.Record{ID: job.ID, Action: job.Action, Model: job.ModelID}); e != nil {
		m.update(job, "unknown", "Could not persist shared model intent.", nil)
		return
	}
	targets := []string{job.ModelID}
	action := modelctl.Action(job.Action)
	if job.Action == "unload-all" {
		targets = job.Targets
		action = modelctl.ActionUnload
		if !restore {
			r, e := api.Running(ctx)
			if e != nil || batchID(residentIDs(r)) != job.ModelID {
				m.finish(job, "changed", "The loaded model set changed before execution. Nothing was sent.")
				return
			}
		}
	}
	for index := savedIndex; index < len(targets); index++ {
		id := targets[index]
		opCtx := permission(ctx, id, action)
		var result modelctl.Result
		if restore {
			result = modelctl.Result{Action: action, ModelID: id, Changed: true, State: modelctl.StateUnknown}
			if e = api.RestorePending(opCtx, result); e != nil {
				m.update(job, "unknown", "The saved operation needs recovery.", nil)
				return
			}
		} else {
			m.mu.Lock()
			job.Index = index
			job.Phase = "sent"
			job.State = "working"
			job.Message = fmt.Sprintf("%s %s", action, id)
			e = m.saveLocked(job)
			m.mu.Unlock()
			if e != nil {
				m.update(job, "unknown", "Could not persist command intent; nothing was sent.", nil)
				return
			}
			switch action {
			case modelctl.ActionLoad:
				result, e = api.Load(opCtx, id, modelctl.LoadOptions{})
			case modelctl.ActionUnload:
				result, e = api.Unload(opCtx, id)
			case modelctl.ActionDelete:
				result, e = api.Delete(opCtx, id)
			}
			if e != nil && !result.Changed {
				m.finish(job, "refused", e.Error())
				return
			}
		}
		for !terminalModel(result) {
			if e != nil && !errors.Is(e, modelctl.ErrAmbiguous) && !errors.Is(e, modelctl.ErrPending) {
				m.finish(job, "failed", e.Error())
				return
			}
			m.update(job, "working", "Following the device's existing operation. The write is never repeated.", nil)
			select {
			case <-ctx.Done():
				m.update(job, "unknown", "Observation deadline reached. The saved intent remains; inspect status before another action.", nil)
				return
			case <-time.After(2 * time.Second):
			}
			result, e = api.Reconcile(opCtx)
		}
		if result.State == modelctl.StateFailed {
			m.finish(job, "failed", "The device reports that model loading failed. Use Unload to remove the failed runtime.")
			return
		}
		if restore && index+1 < len(targets) {
			m.finish(job, "partial", "The interrupted command is now verified. Review the remaining loaded models before another Unload all request.")
			return
		}
		restore = false
	}
	m.finish(job, "completed", "Verified against the device's installed and running model state.")
}
func (m *managedModels) download(ctx context.Context, api *modelctl.Client, job *modelJob, restore bool) {
	id := job.ModelID
	m.mu.Lock()
	initialPhase := job.Phase
	sent := job.Sent
	m.mu.Unlock()
	if initialPhase == "cancel-requested" && !sent {
		m.finish(job, "cancelled", "The queued download was cancelled before it was sent.")
		return
	}
	if !restore && job.Action == "download" {
		wait, stop := context.WithTimeout(ctx, 2*time.Minute)
		for {
			if _, e := os.Lstat(filepath.Join(m.lane.Dir, "maintenance.json")); os.IsNotExist(e) {
				break
			}
			select {
			case <-wait.Done():
				stop()
				m.update(job, "unknown", "Native maintenance remains unresolved; the queued command has not been sent.", nil)
				return
			case <-time.After(250 * time.Millisecond):
			}
		}
		stop()
		catalog, e := api.OnlineCatalog(ctx)
		if e != nil {
			m.finish(job, "refused", "Online catalog unavailable; nothing downloaded.")
			return
		}
		size := int64(0)
		for _, model := range catalog {
			if model.ID == id {
				size = model.SizeBytes
			}
		}
		free, e := m.free(ctx)
		if e != nil || !downloadFits(size, free) {
			m.finish(job, "refused", "The download size/free-space check did not pass.")
			return
		}
		m.mu.Lock()
		if job.Phase == "cancel-requested" {
			m.mu.Unlock()
			m.finish(job, "cancelled", "The queued download was cancelled before it was sent.")
			return
		}
		job.Phase = "sent"
		job.Sent = true
		job.State = "downloading"
		e = m.saveLocked(job)
		m.mu.Unlock()
		if e != nil {
			m.update(job, "unknown", "Could not persist download intent.", nil)
			return
		}
		result, e := api.Download(permission(ctx, id, modelctl.ActionDownload), id)
		if e != nil && (!result.Changed || (!errors.Is(e, modelctl.ErrAmbiguous) && !errors.Is(e, modelctl.ErrPending))) {
			m.finish(job, "refused", e.Error())
			return
		}
		if result.State == modelctl.StateInstalled {
			m.finish(job, "completed", "The model is already fully installed.")
			return
		}
	} else if job.Action == "download" && initialPhase != "cancelling" {
		if e := api.RestorePending(ctx, modelctl.Result{Action: modelctl.ActionDownload, ModelID: id, Changed: true}); e != nil {
			m.update(job, "unknown", "Could not restore download observations.", nil)
			return
		}
	}
	if job.Action == "cancel-download" && !restore {
		m.mu.Lock()
		job.Phase = "cancel-requested"
		m.mu.Unlock()
	}
	for {
		m.mu.Lock()
		phase := job.Phase
		m.mu.Unlock()
		if phase == "cancel-requested" {
			m.mu.Lock()
			job.Phase = "cancelling"
			e := m.saveLocked(job)
			m.mu.Unlock()
			if e != nil {
				m.update(job, "unknown", "Could not persist cancellation intent.", nil)
				return
			}
			e = api.CancelDownload(permission(ctx, id, modelctl.ActionCancelDownload), id)
			if errors.Is(e, modelctl.ErrRunning) {
				models, readErr := api.Installed(ctx)
				if readErr == nil {
					for _, model := range models {
						if model.ID == id && model.InstalledComplete() {
							m.finish(job, "completed", "The download finished before cancellation; its files were retained.")
							return
						}
					}
				}
			}
			if e != nil && !errors.Is(e, modelctl.ErrAmbiguous) {
				m.update(job, "unknown", "Cancellation was not confirmed. No delete will be repeated.", nil)
			}
			phase = "cancelling"
		}
		if phase == "cancelling" {
			absent, e := api.CancelledDownload(ctx, id)
			if e == nil && absent {
				m.finish(job, "cancelled", "The selected download and its files are absent from the model catalog.")
				return
			}
		} else {
			result, e := api.Reconcile(ctx)
			if e == nil && result.State == modelctl.StateInstalled {
				m.finish(job, "completed", "The device reports a complete installed model.")
				return
			}
			progress, e := api.DownloadProgress(ctx, id)
			if e == nil {
				state := strings.ToLower(progress.Status)
				if state == "failed" || state == "error" || state == "download_failed" {
					m.finish(job, "failed", "The device reports a failed download. Files were retained for inspection or explicit cancellation.")
					return
				}
				m.update(job, "downloading", progress.Status, progress.Percent)
			}
		}
		select {
		case <-ctx.Done():
			m.update(job, "unknown", "Download observation timed out. No start/delete request was repeated.", nil)
			return
		case <-time.After(3 * time.Second):
		}
	}
}
