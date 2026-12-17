// Package appadmin manages the Docker apps of one Tiiny Pocket device.
//
// It is the write-capable sibling of the read-only client in internal/device.
// The device runs an app manager (compose-manager) that exposes its own
// Docker service registry as a plain HTTP and JSON API on the management port
// behind the virtual host agent-services.api.tiiny:
//
//	GET    /api/services                   every registered service
//	POST   /api/services                   create one from a compose file
//	GET    /api/services/{id}              one service
//	DELETE /api/services/{id}              remove one (204, empty body)
//	POST   /api/services/{id}/start        start it
//	POST   /api/services/{id}/stop         stop it
//	GET    /api/services/{id}/status       runtime status
//	GET    /api/services/resource-usage    per-service CPU and memory
//
// The virtual host is not optional. Port 80 also serves the device's own
// management interface, so a request without the Host header is answered by
// the wrong service.
//
// # What this package guarantees
//
//   - The HTTP client is injected. Every call goes through the
//     http.Client the caller supplied, so a test can answer every request
//     with an httptest server and nothing in this package ever opens a
//     connection on its own.
//   - The device key is held in memory only. It is never written to a file,
//     never logged, and never put into an error message. Device text that
//     quotes the request that produced it has the key, and every registered
//     secret, taken out of it before it reaches the caller.
//   - Responses are bounded in size and in time. A device that answers with an
//     endless body, or that never answers at all, cannot exhaust the host's
//     memory or hang a request forever.
//   - Service identifiers are checked before they reach the device, against
//     the device's own rule, so a bad identifier is refused here instead of
//     arriving there as an opaque 422.
//   - Reserved core services are protected. The console cannot stop, remove
//     or overwrite the device's own app manager, its native model service, the
//     owner's own dashboards, or this console itself.
//   - Catalog and constrained custom packages are built on the server. A
//     private controller may recreate an owned ServiceDetail for rollback;
//     no browser route accepts arbitrary Docker YAML or host mounts.
//
// # Two behaviours of the device that shape the API
//
// A start request can outlast its own timeout. The start route waits for the
// container to report a runtime state before it answers, so a container that
// comes up and then crash-loops leaves the caller waiting on a reply that
// will never carry anything useful. The container may well be running fine.
// A timeout is therefore never reported as a failure: Start hands back a
// result with OutcomeAmbiguous and leaves the caller to re-check the status.
//
// A mutating call that times out is never repeated blindly. The device may
// still be working on it, and a second install or a second remove can damage
// a service the first call is still busy with. The confirm and re-check
// helpers in this package exist for exactly that: ConfirmRunning,
// ConfirmAbsent and ConfirmInstalled settle the question before the next
// action is taken.
//
// # Nothing is retried
//
// The read-only client in internal/device retries a read that fails in a way
// that could succeed on a second attempt. Nothing here retries, because a
// second install or a second removal of a service the first call is still
// working on can damage the device. A mutating call that fails is settled by
// looking at the service, not by sending the call again.
//
// # What this package does not do
//
// It does not persist the device key. The account helper obtains the key from
// the device's own account API and hands it back to the caller in memory;
// storing it securely, and the first-run browser login that would collect it,
// belong to a separate integration. See Authenticate.
//
// It does not change the device's network configuration. Installing Tailscale
// from the catalog does put the device on a tailnet, which is why that entry
// is marked NetworkAffects and the caller is expected to say so out loud
// before it installs it.
//
// It does not reach outside the device. The base address defaults to the
// device's own loopback, and nothing here contacts a registry, a mirror or a
// catalogue service.
//
// # A note on the compose files
//
// The catalog builds a compose file for each app, writes it, reads it back
// with an independent reader and compares the two before the file is handed
// to the device. The reader is deliberately strict, so a file that parses
// here is a file the device's own compose parser can read.
//
// The device stores the compose record, so the app's own credentials end up
// at rest on the device. There is no other way to hand a secret to a
// container through this API. The device's admin key is never one of those
// credentials and never appears in a compose file.
//
// # Integrating this package
//
// The seams other lanes need are these:
//
//   - A client is built with New. Give it the device's base address (the
//     default is the device's own loopback), the device's bearer key and an
//     http.Client. Nothing in this package opens a connection of its own, so
//     a caller that wants a particular transport, proxy or timeout injects
//     one.
//   - The key comes from Authenticate, which needs the device's serial and
//     the password the owner typed. The key it returns is held in memory
//     only. Storing it securely, and the first-run browser login that
//     collects the password in the first place, belong to a separate
//     integration: see the note on Authenticate.
//   - Reads are List, Get, Status, ResourceUsage and Summary. They never
//     change anything.
//   - Writes are Start, Stop, Install and Remove. Each of them returns a
//     result whose Outcome says whether the device confirmed the action.
//     When the outcome is OutcomeAmbiguous the service state has to be
//     settled with ConfirmInstalled, ConfirmRunning or ConfirmAbsent before
//     anything else is attempted.
//   - The destructive calls refuse the device's core services. An interface
//     can ask which those are with ReservedServices and IsReservedServiceID,
//     and withhold the controls for them.
//
// The administrative routes of the web layer are protected by default, and
// the console binds the loopback interface unless it is told otherwise. The
// app manager's key is a device-wide administrative credential, so a route
// that exposes these calls is an administrative route and has to be
// authenticated before it is reachable.
package appadmin
