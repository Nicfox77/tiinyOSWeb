// Package modelctl implements explicitly authorized model lifecycle operations
// for one Tiiny Pocket. It is isolated from the read-only device client and UI;
// importing or constructing it makes no requests and changes no host services.
// Only the Go standard library is used.
//
// # Wire contract and reference
//
// Routes and guards were checked against the Apache-2.0 AINode Pocket reference
// pocket/device.py (models, running, start, stop, catalog, delete, download,
// progress and error envelopes), pocket/fleet.py (installed records, capabilities
// and residency), and pocket/server.py (refuse_load and instance/model actions).
// This is an independent implementation; no Python source or vendor assets are
// redistributed. The routes are gateway routes, not dashboard /api/models/*:
//
//	GET    /api/v1/models/                         installed catalog
//	GET    /api/v1/models/running                  residency and instance status
//	POST   /api/v1/models/{encoded-id}/start       asynchronous load
//	POST   /api/v1/models/{encoded-id}/stop        unload
//	GET    /api/v1/models/online_models            optional online catalog
//	POST   /api/v1/models/{encoded-id}/download    optional download
//	DELETE /api/v1/models/{encoded-id}             optional delete
//	GET    /api/v1/models/{encoded-id}/get_progress optional download progress
//
// Model IDs are exact, case-sensitive strings encoded once as a single path
// segment, matching Python quote(safe=""). An input containing %2F identifies
// a literal percent sequence; it is never decoded into a slash by this package.
// GatewayVirtualHost is used by default; Direct selects an explicitly supplied
// direct gateway origin. There is no route fallback, discovery or implicit
// connection to a default device. HTTP redirects are never followed.
//
// # Integrating authenticated actions
//
// Keep all model mutation routes protected by default. At the higher HTTP layer,
// authenticate the owner, enforce same-origin/CSRF protection, validate a fresh
// explicit confirmation bound to the exact model and action, and populate a
// trusted request context. Configure Authorize to check that context at execution
// time. Do not derive confirmation from query parameters, a public form field,
// mere possession of the device bearer key, or a background refresh. A missing
// Authorize denies every mutation before any HTTP preflight, including no-ops.
// The callback's error is discarded to keep credentials out of error chains.
// Its nil return authorizes one method invocation; callbacks must honor context
// cancellation and must not call the same Client recursively.
//
// Construct one long-lived Client per physical device using the existing
// authenticated key held in memory and the already verified gateway route. Inject
// an HTTPClient using a non-retrying transport; this package copies the client to
// disable redirects without changing the caller's redirect policy. Do not attach
// a cookie jar or a RoundTripper that logs credentials, replays writes or follows
// redirects independently. The key and additional Secrets are never persisted;
// this package has no account-login or credential-file reader. Do not log Config.
// Raw remote messages, bodies and transport errors are not exposed. Returned
// metadata redacts configured secrets, and errors expose only stable categories,
// HTTP status, numeric API code and standard context cancellation/deadline errors.
// Escape all device metadata at the UI boundary; it is untrusted text.
//
// Call Load(ctx, id, LoadOptions{}) for general models, or RequireChat for a
// conversation entry point. Capabilities take precedence over the legacy type
// fallback: a non-chat model must never be offered as a ready chat model. Calls
// require a complete installed record and never fetch a missing model on demand.
// Enable Features only after verifying those optional routes on the target
// firmware. Download requires both Download and OnlineCatalog; Progress is
// separate. The presence of routes in a reference implementation does not prove
// support on another firmware. No SSE download route is exposed, since its POST
// initiates a download rather than just observing it.
//
// # Residency budget and readiness
//
// The reference's used+cost<=total check prevents loads the device may accept
// and silently roll back. This device has 100 NPU memory-residency units (also
// documented in internal/device.Model); units are neither MB nor utilization.
// This package derives used units from both running lists and installed costs,
// using the greater catalog/instance claim when both exist. Loading, failed and
// unknown residents still reserve units. Missing costs, malformed snapshots or
// duplicate instances fail closed. Explicit zero-cost models are supported.
// This assumes the verified single-device, 100-unit firmware contract; an
// integration for a different capacity must adapt the implementation first.
//
// Neither /api/v1/models/npu/status nor /api/v1/npu/status is requested. NPU
// status polling can advance pending loads on some firmware. Readiness polling
// uses only /api/v1/models/running and requires an unambiguous instance with
// status "running", also present in the flat list. A flat ID, missing status,
// unknown status, HTTP 200 or load progress 100 is insufficient. StateReady
// means the device reports the runtime running; no inference probe is sent.
// Silent rollback after observed loading is failed; absence before any loading
// observation remains unknown. This can intentionally time out on firmware that
// needs a separate privileged mechanism to advance loads; never introduce NPU
// polling into an overview refresh to conceal that limitation.
//
// # Results, progress and recovery UX
//
// Present acceptance as a pending action, never as successful readiness. Load
// waits for running; Unload waits for absence from both lists; Delete refuses
// every resident state and waits for catalog absence. None implicitly unloads
// another model. Download returns StateAccepted and is installed only after
// Reconcile observes a complete installed record. DownloadProgress reports only
// fields actually supplied; missing percentage stays nil. Download progress
// never establishes load readiness. Busy code 150004, even in HTTP 200, maps to
// ErrBusy; show a busy message and require another explicit user action.
//
// Every mutation is serialized through authorization, preflight, its sole write
// attempt and readiness verification. The whole action and each request have
// positive time/size bounds, including waits for the action lane. This lock only
// coordinates callers sharing this Client in this process: all integrations must
// share it and separately coordinate with other apps/processes. External races
// cannot be eliminated by a local preflight.
//
// A timeout, lost reply, malformed acknowledgment, HTTP 408/5xx or failed
// verification after a write may mean the device is still working. Match
// ErrAmbiguous with errors.Is, display an unknown outcome, and disable new
// mutations. An unresolved operation latches ErrPending across method calls.
// Explicit read-only Reconcile performs one observation, without replaying any
// action. Inspect Result.Action and Result.State even when Reconcile returns
// nil: success is ready for load, installed for download, and absent for
// unload/delete. A ready observation during unload means it is still resident.
// Only verified terminal evidence clears the latch. A load
// absent after an ambiguous request may start later, so absence alone cannot
// clear it. There is deliberately no blind reset. No call retries or switches
// transports after a write; never retry an action automatically at the HTTP
// handler, proxy or job-queue layer either.
//
// The latch is in memory, not durable. A higher-level integration must retain
// unresolved-action evidence across process restarts and prevent new clients
// from bypassing it; manual recovery requires independently verified terminal
// device evidence. Do not wire these methods to unauthenticated handlers or
// polling jobs. This package itself installs no routes, starts no goroutines,
// deploys nothing and never makes live-device requests in its tests.
package modelctl
