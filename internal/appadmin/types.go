package appadmin

import (
	"bytes"
	"encoding/json"
	"errors"
)

// errUnexpectedShape is the failure for an answer that is not one of the
// shapes an endpoint is known to use.
//
// It is deliberately not nil: an answer that is neither the array shape nor
// the "data" wrapper shape is a wrong answer, and reading it as an empty
// list would hide it.
var errUnexpectedShape = errors.New("appadmin: the device sent a shape this client does not read")

// The payload shapes below were read off the reference Python client in
// ../ainode-pocket (pocket/apps.py, pocket/catalog.py) and the device
// deployment script (scripts/deploy-device.py). The reference is
// Apache-2.0 licensed; the types here are an independent Go statement of the
// same wire facts, and no code was copied from it.
//
// Two rules hold for every struct in this file:
//
//   - Unknown fields are ignored. The device is firmware, and a newer firmware
//     may add fields to any of these objects. Decoding a payload with extra
//     keys must not fail, because a console that breaks when the box is
//     updated is worse than one that shows the fields it knows about.
//   - A field whose *type* changed is a different matter. json.Unmarshal then
//     fails and the call reports KindDecode rather than inventing a value, so
//     a wrong number can never be shown as a right one.

// Service is one entry of GET /api/services.
//
// This is the device's own Docker service registry. The device sends more per
// service than this, including the compose file the service was created from;
// that file is only decoded by Get, because it can carry the app's own
// credentials.
type Service struct {
	// ID is the service's identifier.
	ID string `json:"id"`
	// Name is the service's display name.
	Name string `json:"name"`
	// Status is the runtime state, for example "running" or "stopped".
	Status string `json:"status"`
	// Description is the service's description.
	Description string `json:"description"`
}

// ServiceDetail is the answer of GET /api/services/{id}.
//
// It is the same object as a Service, plus the compose file the service was
// created from.
type ServiceDetail struct {
	EnvFile string `json:"env_file,omitempty"`
	// ID is the service's identifier.
	ID string `json:"id"`
	// Name is the service's display name.
	Name string `json:"name"`
	// Status is the runtime state.
	Status string `json:"status"`
	// Description is the service's description.
	Description string `json:"description"`
	// ComposeFile is the compose file the service was created from.
	//
	// It is a secret-bearing value: a compose file can carry the app's own
	// credentials in its environment section, and the device keeps the file
	// as the service record. Never log it, never put it in an error message,
	// and never send it to a browser.
	ComposeFile string `json:"compose_file"`
}

// ServiceStatus is the answer of GET /api/services/{id}/status.
//
// The device reports the runtime state in "status". The answer also carries
// the same "success" and "message" fields the lifecycle routes answer with,
// so one type covers both.
//
// The raw answer is kept so that a caller can read a field this client does
// not model yet without waiting for a firmware change.
type ServiceStatus struct {
	// ActualStatus and Containers are runtime evidence, distinct from the
	// service registry's remembered outcome of a timed-out lifecycle request.
	ActualStatus string             `json:"actual_status"`
	Containers   []RuntimeContainer `json:"containers"`
	// Status is the runtime state, for example "running" or "exited".
	Status string `json:"status"`
	// Message is the device's own explanation, when it sent one.
	Message string `json:"message"`
	// Success is the device's own verdict, when it sent one. It is a pointer
	// because "absent" and "false" are different answers.
	Success *bool `json:"success"`

	// raw is the whole answer, kept for fields this client does not model.
	raw json.RawMessage
}

// UnmarshalJSON records the whole answer alongside the modelled fields.
func (s *ServiceStatus) UnmarshalJSON(data []byte) error {
	type plain ServiceStatus
	var out plain
	if err := json.Unmarshal(data, &out); err != nil {
		return err
	}
	*s = ServiceStatus(out)
	s.raw = append(json.RawMessage(nil), data...)
	return nil
}

// Raw returns the whole answer the device sent.
//
// It is nil when the status was never read from a device.
func (s ServiceStatus) Raw() json.RawMessage {
	return s.raw
}

// Running reports whether the device says the service is running.
func (s ServiceStatus) Running() bool {
	return stateIsRunning(s.RuntimeStatus())
}

// RuntimeContainer holds only the explicit Docker state reported by the API.
type RuntimeContainer struct {
	Status string                 `json:"status"`
	State  *RuntimeContainerState `json:"state"`
}
type RuntimeContainerState struct {
	Status     string `json:"Status"`
	Running    *bool  `json:"Running"`
	Paused     bool   `json:"Paused"`
	Restarting bool   `json:"Restarting"`
}

// RuntimeStatus does not confuse a failed control request with a stopped
// container. When container evidence exists, incomplete or contradictory
// evidence stays unknown rather than falling back to a stale registry value.
func (s ServiceStatus) RuntimeStatus() string {
	if len(s.Containers) > 0 {
		running, stopped := 0, 0
		for _, c := range s.Containers {
			st := c.State
			if st == nil || st.Running == nil {
				return "unknown"
			}
			if st.Restarting {
				return "starting"
			}
			if st.Paused {
				return "paused"
			}
			if *st.Running {
				if lower(st.Status) != "running" || (c.Status != "" && lower(c.Status) != "running") {
					return "unknown"
				}
				running++
			} else {
				switch lower(st.Status) {
				case "exited", "dead", "created":
					stopped++
				default:
					return "unknown"
				}
			}
		}
		if running == len(s.Containers) {
			return "running"
		}
		if stopped == len(s.Containers) {
			return "stopped"
		}
		return "unknown"
	}
	if s.ActualStatus != "" {
		return lower(s.ActualStatus)
	}
	return lower(s.Status)
}

// ResourceUsage is one row of GET /api/services/resource-usage.
//
// The snapshot is allowed to be incomplete. A service that is not running has
// no row, so a missing row means "no numbers for this service", never "no
// such service".
type ResourceUsage struct {
	// ServiceID names the service this row belongs to.
	ServiceID string `json:"service_id"`
	// Status is the runtime state, when the snapshot carries one.
	Status string `json:"status"`
	// TotalMemoryUsageBytes is the container's memory use.
	TotalMemoryUsageBytes int64 `json:"total_memory_usage_bytes"`
	// TotalMemoryLimitBytes is the container's memory limit.
	TotalMemoryLimitBytes int64 `json:"total_memory_limit_bytes"`
	// TotalCPUPercent is the container's CPU use. The device reports Docker
	// CPU percentages as they are, so 0.02 means 0.02 percent and is not
	// scaled here.
	TotalCPUPercent float64 `json:"total_cpu_percent"`
}

// ServiceList accepts both shapes recorded for GET /api/services.
//
// The reference app client reads a bare JSON array, and so does the
// reference deployment script. Other device endpoints answer with the rows
// under "data", so that shape is accepted as well: the two references
// disagree about the other endpoints and neither is known to be the whole
// truth.
type ServiceList []Service

// UnmarshalJSON accepts the array shape and the "data" wrapper shape.
func (l *ServiceList) UnmarshalJSON(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		*l = nil
		return nil
	}
	if trimmed[0] == '[' {
		var rows []Service
		if err := json.Unmarshal(trimmed, &rows); err != nil {
			return err
		}
		*l = rows
		return nil
	}
	rowsRaw, ok := dataField(trimmed)
	if !ok {
		// The answer is an object, but it is not the shape this endpoint
		// answers with. An empty list would be a quiet lie, so the shape is
		// refused instead.
		return errUnexpectedShape
	}
	var rows []Service
	if err := json.Unmarshal(rowsRaw, &rows); err != nil {
		return err
	}
	*l = rows
	return nil
}

// dataField finds the "data" field of a wrapper object.
func dataField(trimmed []byte) (json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil, false
	}
	raw, ok := fields["data"]
	return raw, ok
}

// UsageList accepts both shapes recorded for GET /api/services/resource-usage.
//
// The reference app client reads a bare JSON array. The reference deployment
// script reads the same path as either an array or an object with the rows
// under "data", which is the shape other device endpoints use. Both are
// accepted here, because the two references disagree and neither is known to
// be the whole truth.
type UsageList []ResourceUsage

// UnmarshalJSON accepts the array shape and the "data" wrapper shape.
func (l *UsageList) UnmarshalJSON(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		*l = nil
		return nil
	}
	if trimmed[0] == '[' {
		var rows []ResourceUsage
		if err := json.Unmarshal(trimmed, &rows); err != nil {
			return err
		}
		*l = rows
		return nil
	}
	rowsRaw, ok := dataField(trimmed)
	if !ok {
		return errUnexpectedShape
	}
	var rows []ResourceUsage
	if err := json.Unmarshal(rowsRaw, &rows); err != nil {
		return err
	}
	*l = rows
	return nil
}

// ServiceSummary is one row of a merged service and usage listing.
//
// It is what an interface shows: the service, its state, and the numbers the
// device knows about. A service with no usage row still gets a row, because a
// missing row means "no numbers", never "no such service".
type ServiceSummary struct {
	// ID is the service's identifier.
	ID string
	// Name is the service's display name, falling back to the identifier.
	Name string
	// Status is the runtime state, falling back to the usage snapshot and
	// finally to "unknown".
	Status string
	// Description is the service's description.
	Description string
	// MemoryBytes is the container's memory use, or 0 when the device did not
	// report one.
	MemoryBytes int64
	// MemoryLimitBytes is the container's memory limit, or 0 when the device
	// did not report one.
	MemoryLimitBytes int64
	// CPUPercent is the container's CPU use.
	CPUPercent float64
	// Reserved reports whether the service is a protected core service. An
	// interface uses it to withhold the destructive controls.
	Reserved bool
}

// Outcome says what the device confirmed about a mutating call.
type Outcome int

const (
	// OutcomeNone is the zero value: nothing was reported. A result that was
	// never filled in claims nothing.
	OutcomeNone Outcome = iota
	// OutcomeConfirmed means the device answered and accepted the action.
	OutcomeConfirmed
	// OutcomeAmbiguous means the request ran out of time. The device may or
	// may not have performed the action, so the state of the service has to
	// be re-checked before anything else is attempted.
	OutcomeAmbiguous
)

// String returns a short, stable name for the outcome.
func (o Outcome) String() string {
	switch o {
	case OutcomeConfirmed:
		return "confirmed"
	case OutcomeAmbiguous:
		return "ambiguous"
	default:
		return "none"
	}
}

// ActionResult is what a mutating call reports.
//
// A mutating call has two possible shapes of answer, and the difference
// matters:
//
//   - The device answered. The action either happened or it did not, and the
//     answer says which.
//   - The device did not answer in time. The action may still be running on
//     the device, and the answer says nothing about it. That case is
//     OutcomeAmbiguous, and the caller re-checks the service state instead of
//     retrying blindly: a second install or a second remove can damage a
//     service that the first call is still working on.
type ActionResult struct {
	// ServiceID is the service the call acted on.
	ServiceID string
	// Action names the call, for example "start", "stop", "install" or
	// "remove".
	Action string
	// Outcome says whether the device confirmed the action.
	Outcome Outcome
	// Status is the runtime state the device reported, when it reported one.
	Status string
	// Message is the device's own explanation, with every secret taken out.
	Message string
}

// Confirmed reports whether the device confirmed the action.
func (r ActionResult) Confirmed() bool {
	return r.Outcome == OutcomeConfirmed
}

// Ambiguous reports whether the outcome is unknown and has to be re-checked.
func (r ActionResult) Ambiguous() bool {
	return r.Outcome == OutcomeAmbiguous
}

// InstallRequest asks for one catalog app to be installed as a device service.
//
// There is no field for a compose file. This package builds the compose file
// itself from a catalog entry, so an arbitrary YAML document cannot reach the
// device through this API. See the package comment for why.
type InstallRequest struct {
	// CredentialFile selects the approved private JSON mount instead of compose environment secrets.
	CredentialFile string
	Port           int
	// AppID names a catalog entry, for example "open-webui" or "tailscale".
	AppID string
	// ServiceID is the identifier the service gets on the device. It defaults
	// to AppID when it is empty.
	ServiceID string
	// Credentials holds the app's own credentials, keyed by the names the
	// catalog advertises. The values are written into the app's own compose
	// environment; the device's admin key is never one of them.
	Credentials map[string]string
	// DataRoot is where the app keeps its persistent state on the device. It
	// must be an absolute path. It defaults to DefaultDataRoot.
	DataRoot string
	// GatewayBaseURL is the console's OpenAI-compatible gateway, as the
	// device's loopback address. It is used by Open WebUI and defaults to
	// DefaultGatewayBaseURL.
	GatewayBaseURL string
	// Start asks for the service to be started right after it is created.
	//
	// It is false by default. Creating a service and running it are two
	// separate decisions, and this package never takes the second one on its
	// own.
	Start bool
}

// InstallResult is what an install reports.
//
// When the request asks for a start and the start fails, the result still
// describes the service that was created, and the error is returned as well.
// The service exists in that case, and a caller that only looks at the error
// would install it a second time.
type InstallResult struct {
	// ServiceID is the identifier the service was created under.
	ServiceID string
	// AppID names the catalog entry that was installed.
	AppID string
	// Outcome says whether the device confirmed the creation.
	Outcome Outcome
	// Started reports whether the start call was confirmed. It stays false
	// when the request did not ask for a start.
	Started bool
	// StartOutcome is the outcome of the start call, when a start was asked
	// for.
	StartOutcome Outcome
	// Status is the runtime state the device reported, when it reported one.
	Status string
	// Message is the device's own explanation, with every secret taken out.
	Message string
}

// Confirmed reports whether the device confirmed the creation.
func (r InstallResult) Confirmed() bool {
	return r.Outcome == OutcomeConfirmed
}

// Ambiguous reports whether the outcome is unknown and has to be re-checked.
func (r InstallResult) Ambiguous() bool {
	return r.Outcome == OutcomeAmbiguous
}

// stateIsRunning reports whether a device-reported state means "running".
//
// The device uses lower case words for the container states, and the exact
// wording has been seen as "running". The comparison is case insensitive so
// that a firmware change in capitalisation does not turn a running service
// into a stopped one.
func stateIsRunning(state string) bool {
	switch lower(state) {
	case "running", "up", "started":
		return true
	default:
		return false
	}
}

// lower is a small helper for the case insensitive comparisons above.
func lower(text string) string {
	out := make([]byte, 0, len(text))
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out = append(out, c)
	}
	return string(out)
}
