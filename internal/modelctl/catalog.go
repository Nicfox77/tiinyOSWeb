package modelctl

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
)

func validUnits(n *float64) bool {
	return n != nil && !math.IsNaN(*n) && !math.IsInf(*n, 0) && *n >= 0 && *n <= 100
}

func (c *Client) catalog(ctx context.Context, path string) ([]Model, error) {
	var raw json.RawMessage
	if err := c.request(ctx, http.MethodGet, path, &raw); err != nil {
		return nil, err
	}
	var rows []json.RawMessage
	if json.Unmarshal(raw, &rows) != nil {
		var list struct {
			Data []json.RawMessage `json:"data"`
		}
		if json.Unmarshal(raw, &list) != nil || list.Data == nil {
			return nil, failure(ErrResponse)
		}
		rows = list.Data
	}
	if rows == nil {
		return nil, failure(ErrResponse)
	}
	out := make([]Model, 0, len(rows))
	seen := map[string]bool{}
	for _, row := range rows {
		var m Model
		var aliases struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if json.Unmarshal(row, &m) != nil || json.Unmarshal(row, &aliases) != nil {
			return nil, failure(ErrResponse)
		}
		if m.ID == "" {
			m.ID = aliases.ID
		}
		if m.ID == "" {
			m.ID = aliases.Name
		}
		if !validID(m.ID) || seen[m.ID] || c.scrub(m.ID) != m.ID {
			return nil, failure(ErrResponse)
		}
		seen[m.ID] = true
		if m.Name == "" {
			m.Name = aliases.Name
		}
		m.Name, m.Type = c.scrub(m.Name), c.scrub(m.Type)
		m.Status, m.DownloadStatus = c.scrub(m.Status), c.scrub(m.DownloadStatus)
		for i := range m.Capabilities {
			m.Capabilities[i] = c.scrub(m.Capabilities[i])
		}
		var metadata map[string]json.RawMessage
		_ = json.Unmarshal(row, &metadata)
		m.Details = map[string]string{}
		for key, label := range map[string]string{"description": "Description", "desc": "Description", "context_window": "Context window", "fullname": "Full name", "params": "Parameters", "quantization": "Quantization", "context_length": "Context length", "source": "Source", "downloaded_at": "Downloaded", "updated_at": "Updated"} {
			if value := metadata[key]; len(value) > 0 && string(value) != "null" {
				var text string
				if json.Unmarshal(value, &text) != nil {
					text = string(value)
				}
				m.Details[label] = c.scrub(text)
			}
		}
		for _, key := range []string{"total_size", "size"} {
			var size int64
			if json.Unmarshal(metadata[key], &size) == nil && size > 0 {
				m.SizeBytes = size
				break
			}
		}
		if m.SizeBytes > 0 {
			m.Details["Download size"] = fmt.Sprintf("%.2f GiB", float64(m.SizeBytes)/(1<<30))
		}
		out = append(out, m)
	}
	return out, nil
}

// Installed reads the installed catalog, retaining incomplete download states.
// It never reads NPU status, starts a download or loads a model.
func (c *Client) Installed(ctx context.Context) ([]Model, error) {
	path := "/api/v1/models/"
	if c.features.IncludeDownloading {
		path += "?including_downloading=true"
	}
	return c.catalog(ctx, path)
}

// OnlineCatalog reads available models only when explicitly enabled. A record
// here does not mean that a model is installed or ready to load.
func (c *Client) OnlineCatalog(ctx context.Context) ([]Model, error) {
	if !c.features.OnlineCatalog {
		return nil, failure(ErrUnsupported)
	}
	return c.catalog(ctx, "/api/v1/models/online_models")
}

// Running reads residency and instance status. Missing lists are rejected so an
// incomplete response cannot masquerade as an empty device and permit deletion.
func (c *Client) Running(ctx context.Context) (Running, error) {
	var r Running
	if err := c.request(ctx, http.MethodGet, "/api/v1/models/running", &r); err != nil {
		return Running{}, err
	}
	if r.IDs == nil || r.Instances.Running == nil {
		return Running{}, failure(ErrResponse)
	}
	seen := map[string]bool{}
	for _, id := range r.IDs {
		if !validID(id) || c.scrub(id) != id || seen[id] {
			return Running{}, failure(ErrResponse)
		}
		seen[id] = true
	}
	for i := range r.Instances.Running {
		inst := &r.Instances.Running[i]
		if !validID(inst.ModelID) || c.scrub(inst.ModelID) != inst.ModelID {
			return Running{}, failure(ErrResponse)
		}
		inst.InstanceID, inst.Status = c.scrub(inst.InstanceID), c.scrub(inst.Status)
	}
	return r, nil
}

func findModel(models []Model, id string) (Model, bool) {
	for _, m := range models {
		if m.ID == id {
			return m, true
		}
	}
	return Model{}, false
}

func (r Running) resident(id string) bool {
	for _, v := range r.IDs {
		if v == id {
			return true
		}
	}
	for _, inst := range r.Instances.Running {
		if inst.ModelID == id {
			return true
		}
	}
	return false
}

// state does not promote a flat ID or an unknown/omitted status to ready.
func (r Running) state(id string) State {
	if !r.resident(id) {
		return StateAbsent
	}
	listed := false
	for _, v := range r.IDs {
		if v == id {
			listed = true
		}
	}
	state, count := StateUnknown, 0
	for _, inst := range r.Instances.Running {
		if inst.ModelID != id {
			continue
		}
		count++
		switch inst.Status {
		case "running":
			state = StateReady
		case "loading":
			state = StateLoading
		case "failed", "error":
			state = StateFailed
		default:
			state = StateUnknown
		}
	}
	if count != 1 || (!listed && state == StateReady) {
		return StateUnknown
	}
	return state
}

// StateFor reports observed residency without treating a flat ID as readiness.
func (r Running) StateFor(id string) State { return r.state(id) }

// ResidencyBudget returns conservative used residency percent units. It uses
// exactly the same guard as Load; unknown costs and duplicate instances fail
// closed. This does not contact either NPU endpoint.
func ResidencyBudget(models []Model, running Running) (float64, error) {
	zero := 0.0
	if err := budget(models, running, Model{NPUUsage: &zero}); err != nil {
		return 0, err
	}
	residents := map[string]float64{}
	for _, id := range running.IDs {
		m, _ := findModel(models, id)
		if m.NPUUsage != nil {
			residents[id] = *m.NPUUsage
		}
	}
	for _, inst := range running.Instances.Running {
		m, _ := findModel(models, inst.ModelID)
		cost := residents[inst.ModelID]
		if m.NPUUsage != nil && *m.NPUUsage > cost {
			cost = *m.NPUUsage
		}
		if inst.NPUUsage != nil && *inst.NPUUsage > cost {
			cost = *inst.NPUUsage
		}
		residents[inst.ModelID] = cost
	}
	used := 0.0
	for _, cost := range residents {
		used += cost
	}
	return used, nil
}

// budget derives the reference's used+cost<=100 residency check without either
// NPU status endpoint. Every resident is counted, including loading/unknown or
// failed instances. Conflicting costs use the larger claim. Multiple instances
// of one model are refused rather than guessing how they share memory.
func budget(models []Model, running Running, target Model) error {
	if !validUnits(target.NPUUsage) {
		return failure(ErrBudgetUnknown)
	}
	residents := map[string]bool{}
	for _, id := range running.IDs {
		residents[id] = true
	}
	instances := map[string]Instance{}
	for _, inst := range running.Instances.Running {
		residents[inst.ModelID] = true
		if _, duplicate := instances[inst.ModelID]; duplicate {
			return failure(ErrBudgetUnknown)
		}
		instances[inst.ModelID] = inst
	}
	used := 0.0
	for id := range residents {
		m, _ := findModel(models, id)
		cost := m.NPUUsage
		if inst, ok := instances[id]; ok && inst.NPUUsage != nil {
			if !validUnits(inst.NPUUsage) {
				return failure(ErrBudgetUnknown)
			}
			if cost == nil || *inst.NPUUsage > *cost {
				cost = inst.NPUUsage
			}
		}
		if !validUnits(cost) {
			return failure(ErrBudgetUnknown)
		}
		used += *cost
	}
	if used+*target.NPUUsage > 100 {
		return failure(ErrBudget)
	}
	return nil
}

// DownloadProgress reads only the verified progress endpoint; it never uses the
// POST SSE download route (which would initiate a download). Missing progress is
// unknown; malformed, out-of-range and mismatched model data are rejected.
func (c *Client) DownloadProgress(ctx context.Context, id string) (Progress, error) {
	if !validID(id) {
		return Progress{}, failure(ErrInvalid)
	}
	if !c.features.Progress {
		return Progress{}, failure(ErrUnsupported)
	}
	var p struct {
		ID      string   `json:"model_id"`
		Status  string   `json:"status"`
		Percent *float64 `json:"progress"`
	}
	if err := c.request(ctx, http.MethodGet, modelPath(id, "/get_progress"), &p); err != nil {
		return Progress{}, err
	}
	if (p.ID != "" && p.ID != id) || (p.Percent != nil && !validUnits(p.Percent)) || (p.Status == "" && p.Percent == nil) {
		return Progress{}, failure(ErrResponse)
	}
	return Progress{ModelID: c.scrub(id), Status: c.scrub(p.Status), Percent: p.Percent}, nil
}
