// Package devicectl reaches the Tiiny Pocket's device settings, Wi-Fi and
// firmware services.
//
// It is the Go side of the reference Python client's settings and firmware
// half (pocket/settings.py and pocket/firmware.py in the ainode-pocket
// reference). The reference is Apache-2.0 licensed; the code here is an
// independent Go statement of the same wire facts, and no code was copied
// from it.
//
// # The services this package speaks to
//
// One Tiiny Pocket serves several HTTP services on the same management port,
// and they are told apart by the Host header. Without the right header port 80
// answers with the device's own management interface, so these headers are
// load-bearing rather than decorative:
//
//	GET  /api/v1/sys/device_info              the management plane, no virtual host
//	GET  /api/v1/sys/status                   the management plane, no virtual host
//	GET  /api/v1/sys/wifi/connection_status   Host: wifi.api.tiiny
//	GET  /api/v1/sys/wifi/wifi_list           Host: wifi.api.tiiny
//	POST /api/v1/sys/wifi/connection_switch   Host: wifi.api.tiiny
//	POST /api/v1/sys/wifi/wifi_connect        Host: wifi.api.tiiny
//	POST /api/v1/sys/wifi/wifi_disconnect     Host: wifi.api.tiiny
//	POST /api/v1/connect                      Host: auth.api.tiiny.local
//	POST /api/v1/account/set_local_account_info  Host: auth.api.tiiny.local
//	POST /api/v1/account/check_main_password  Host: auth.api.tiiny.local
//	POST /api/v1/account/change_password      Host: auth.api.tiiny.local
//	POST /api/upgrade/check                   Host: hardware-upgrade.api.tiiny
//	GET  /api/upgrade/status/v2               Host: hardware-upgrade.api.tiiny
//	POST /api/upgrade/clear_cache             Host: hardware-upgrade.api.tiiny
//	POST /api/upgrade/download_and_ota_prepare  Host: hardware-upgrade.api.tiiny
//	POST /api/upgrade/resume_prepare          Host: hardware-upgrade.api.tiiny
//	POST /api/upgrade/upgrade_to              Host: hardware-upgrade.api.tiiny
//	GET  /api/web/logs                        Host: hardware-upgrade.api.tiiny
//
// Every path above was read off the reference client. Nothing here was
// guessed: a route that the reference does not call is not called here either.
// The firmware service answers on port 80. The reference notes that the
// documented upgrade.api.tiiny:5555 refuses connections, so Config.FirmwarePort
// defaults to 80.
//
// # What this package guarantees
//
//   - The HTTP client is injected. Every call goes through the http.Client the
//     caller supplied, so a test can answer every request with an httptest
//     server, and nothing in this package opens a connection of its own.
//   - The device key is held in memory only. It is never written to a file,
//     never logged, and never put into an error message. The same is true of
//     the Wi-Fi password and of the one-time token the device hands out when it
//     verifies a password: the device quotes the request that produced an
//     error, and that request carries the secret.
//   - Responses are bounded in size and in time. A device that answers with an
//     endless body, or that never answers at all, cannot exhaust the host's
//     memory or hang a request forever.
//   - Every command needs an explicit confirmation. A caller says out loud
//     which change it wants, and a confirmation for one command cannot be used
//     for another: ConfirmWiFiChange names the action, ConfirmFirmwareUpdate
//     names the version. A command without the right confirmation is refused
//     here, before anything is sent.
//   - Nothing is retried. A read that fails in a way that could succeed on
//     another address is tried there, because a read changes nothing. A
//     command is never sent twice and never sent to a second address, because
//     the device may still be doing the work the first call asked for.
//
// # Two behaviours of the device that shape the API
//
// A command can outlast its own timeout. The device may still be working on
// it, and the answer says nothing about what it did. A command that runs out
// of time therefore comes back with OutcomeAmbiguous, and the caller settles
// the question by looking at the device's state rather than by sending the
// command again: a second Wi-Fi switch can interrupt the connection the first
// one was still setting up, and a second firmware installation can start an
// installation on top of the first.
//
// A firmware update has two halves that must not be confused with each other.
// Preparing a version downloads it and leaves it on the device; installing it
// is what actually replaces the running system. InstallPreparedFirmware reads
// the device's status again immediately before it sends the install command,
// and refuses to install unless the version the device has prepared is
// exactly the version that was asked for. The device's updater names a
// target version in its own state machine before the system has actually
// changed, so the installed version is confirmed against the device's own
// information and never against the updater's word for it.
//
// # What this package does not do
//
// It does not install firmware on its own. Preparing, installing and watching
// an update are three separate calls, and the caller decides whether the
// device is updated at all.
//
// It does not hold the device's account tokens. The account route answers
// with the device's authentication key and token; the profile type in this
// package has no field for either of them, so they cannot reach the caller
// or an error message.
//
// It does not unlock the device's storage. A Tiiny that rebooted into a
// locked state is reported as locked, because unlocking it is a separate
// decision with its own password prompt.
//
// It does not reach outside the device. The base address defaults to the
// device's own loopback, and nothing here contacts a registry, a mirror or a
// catalogue service.
//
// # Integrating this package
//
// The seams other lanes need are these:
//
//   - A client is built with New. Give it the device's base address, the
//     device's bearer key and an http.Client.
//   - Reads are DeviceInfo, SystemStatus, AccountInfo, WiFiStatus,
//     WiFiNetworks, FirmwareStatus and FirmwareCheck. They never change
//     anything. Snapshot reads several of them at once and keeps the results
//     it managed to read when one of them fails.
//   - Commands are ApplyWiFi, SetDisplayName, ChangePassword,
//     PrepareFirmware, InstallPreparedFirmware and MonitorFirmware. Each of
//     them needs the confirmation that belongs to it.
//   - The administrative routes of the web layer are protected by default, and
//     the console binds the loopback interface unless it is told otherwise.
//     The device key is a device-wide administrative credential, so a route
//     that exposes these calls is an administrative route and has to be
//     authenticated before it is reachable.
package devicectl
