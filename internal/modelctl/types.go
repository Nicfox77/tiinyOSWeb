package modelctl

import (
	"context"
	"strings"
)

// Action identifies an operation requiring an authenticated, explicit confirmation.
type Action string

const (
	ActionLoad           Action = "load"
	ActionUnload         Action = "unload"
	ActionDownload       Action = "download"
	ActionDelete         Action = "delete"
	ActionInterrupt      Action = "interrupt"
	ActionCancelDownload Action = "cancel-download"
)

// Authorizer must verify the caller's authenticated session, CSRF protection and
// explicit confirmation of this exact action and model. Returning nil authorizes
// one invocation only. It must honor ctx and must not call back into this Client.
// A device bearer key alone is not user confirmation.
type Authorizer func(ctx context.Context, action Action, modelID string) error

// Features enables optional routes only after the integrator has verified their
// availability on the target firmware. All are disabled by default. Enabling a
// route here is not authorization to mutate a model.
type Features struct {
	OnlineCatalog        bool
	Download             bool
	Delete               bool
	Progress             bool
	AdvanceConfirmedLoad bool
	IncludeDownloading   bool
}

// Model is a catalog record. ID is normalized from model_id, id, then name.
// NPUUsage is residency units out of 100, not utilization or bytes. Nil means
// unreported; an explicit zero is valid for models that do not use the NPU.
type Model struct {
	SizeBytes      int64             `json:"-"`
	Details        map[string]string `json:"-"`
	ID             string            `json:"model_id"`
	Name           string            `json:"display_name"`
	Type           string            `json:"type"`
	Capabilities   []string          `json:"capabilities"`
	NPUUsage       *float64          `json:"npu_usage"`
	Status         string            `json:"status"`
	DownloadStatus string            `json:"download_status"`
}

// CanChat follows the reference: nonempty capabilities take precedence over
// type. Older records without capabilities fall back to the two chat types.
func (m Model) CanChat() bool {
	var capabilities []string
	for _, c := range m.Capabilities {
		if c = strings.ToLower(strings.TrimSpace(c)); c != "" {
			capabilities = append(capabilities, c)
		}
	}
	if len(capabilities) > 0 {
		for _, c := range capabilities {
			if c == "main" {
				return true
			}
		}
		return false
	}
	t := strings.ToLower(strings.TrimSpace(m.Type))
	return t == "text generation" || t == "image-text-to-text"
}

// InstalledComplete refuses a row explicitly marked as still downloading or
// failed. A record on the installed endpoint with neither field is accepted
// for older firmware; online catalog records never establish installation.
func (m Model) InstalledComplete() bool {
	if m.DownloadStatus != "" && m.DownloadStatus != "downloaded" {
		return false
	}
	// Verified read-only on firmware 0.1.35: the installed catalog uses
	// status=running for a resident, fully installed model. This establishes
	// installation only; readiness still requires both running-list halves.
	return m.Status == "" || m.Status == "downloaded" || m.Status == "running"
}

// Instance describes residency. Only the exact status "running" establishes
// readiness; a flat running ID, missing status or unknown status does not.
type Instance struct {
	ModelID    string   `json:"model_id"`
	InstanceID string   `json:"instance_id"`
	Status     string   `json:"status"`
	NPUUsage   *float64 `json:"npu_usage"`
}

// Running preserves both independent halves of the device response.
type Running struct {
	IDs       []string `json:"running"`
	Instances struct {
		Running []Instance `json:"running"`
	} `json:"instances"`
}

// State distinguishes verified residency from asynchronous acceptance.
type State string

const (
	StateUnknown   State = "unknown"
	StateAbsent    State = "absent"
	StateLoading   State = "loading"
	StateReady     State = "ready"
	StateFailed    State = "failed"
	StateAccepted  State = "accepted"
	StateInstalled State = "installed"
)

// Result carries no raw device response or error text. Accepted and Unknown
// never mean success. Changed reports whether a mutation was attempted.
type Result struct {
	Action  Action
	ModelID string
	State   State
	Changed bool
}

// LoadOptions optionally requires chat capability. Generic loading deliberately
// supports speech, embedding and other installed models too.
type LoadOptions struct{ RequireChat bool }

// Progress is a download observation, never load readiness. Nil Percent means
// unreported. No rate, ETA, total or completion is invented from missing fields.
type Progress struct {
	ModelID string
	Status  string
	Percent *float64
}
