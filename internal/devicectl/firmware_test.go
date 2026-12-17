package devicectl

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// newFirmwareClient builds a client whose firmware service is the test
// server.
func newFirmwareClient(t *testing.T, ts *testServer, mutate func(*Config)) *Client {
	t.Helper()
	return newTestClient(t, ts, func(cfg *Config) {
		cfg.FirmwarePort = portOf(t, ts.URL)
		cfg.PollInterval = time.Millisecond
		cfg.PrepareGrace = 50 * time.Millisecond
		cfg.MonitorTimeout = 2 * time.Second
		if mutate != nil {
			mutate(cfg)
		}
	})
}

// firmwareServer answers the firmware status route with a fixed state and
// records the commands it was given.
type firmwareServer struct {
	*testServer
	mu       sync.Mutex
	statuses []map[string]any
	commands []string
	// osVersion is what the device information route answers.
	osVersion string
	// hang makes the install command never answer.
	hang bool
}

// newFirmwareServer starts a server that answers the firmware routes.
func newFirmwareServer(t *testing.T, statuses []map[string]any) *firmwareServer {
	fs := &firmwareServer{statuses: statuses, osVersion: "0.1.33"}
	fs.testServer = newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == pathUpgradeStatus:
			fs.mu.Lock()
			status := fs.statuses[0]
			if len(fs.statuses) > 1 {
				status = fs.statuses[0]
				fs.statuses = fs.statuses[1:]
			}
			fs.mu.Unlock()
			writeJSON(w, http.StatusOK, status)
		case r.URL.Path == pathDeviceInfo:
			writeJSON(w, http.StatusOK, map[string]any{
				"device_name": "pocket",
				"tiiny_os":    fs.osVersion,
				"sn":          "EXAMPLE0000000001",
			})
		case r.URL.Path == pathUpgradeTo:
			fs.mu.Lock()
			fs.commands = append(fs.commands, r.URL.RequestURI())
			hang := fs.hang
			fs.mu.Unlock()
			if hang {
				time.Sleep(500 * time.Millisecond)
			}
			writeJSON(w, http.StatusOK, map[string]any{"error_code": "0"})
		case r.URL.Path == pathUpgradePrepare, r.URL.Path == pathUpgradeResume,
			r.URL.Path == pathUpgradeClear:
			fs.mu.Lock()
			fs.commands = append(fs.commands, r.URL.RequestURI())
			fs.mu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{"error_code": "0"})
		case r.URL.Path == pathUpgradeCheck:
			fs.mu.Lock()
			fs.commands = append(fs.commands, r.URL.RequestURI())
			status := fs.statuses[0]
			fs.mu.Unlock()
			writeJSON(w, http.StatusOK, status)
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "unknown route"})
		}
	})
	return fs
}

// seenCommands returns the commands the server was given.
func (fs *firmwareServer) seenCommands() []string {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return append([]string(nil), fs.commands...)
}

func TestFirmwareStatusIsSummarized(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{
		{
			"error_code": "0",
			"data": map[string]any{
				"current_version":   "0.1.33",
				"available_version": "0.1.35",
				"update_available":  true,
				"description":       "Release notes",
				"size":              1234,
				"state_machine": map[string]any{
					"global_status": map[string]any{
						"current_status": "PREPARING",
						"target_version": "0.1.35",
						"upgrade_path":   []string{"0.1.34", "0.1.35"},
					},
					"prepare_version":  "",
					"overall_progress": 102,
					"current_step":     "Downloading",
					"error_message":    "",
					"versions": map[string]any{
						"0.1.35": map[string]any{
							"os_download_bytes":   10,
							"os_total_bytes":      100,
							"os_install_progress": 5,
						},
					},
				},
			},
		},
	})
	client := newFirmwareClient(t, fs.testServer, nil)

	status, err := client.FirmwareStatus(context.Background())
	if err != nil {
		t.Fatalf("FirmwareStatus: %v", err)
	}
	if !status.Reachable {
		t.Fatal("the status says the service is not reachable")
	}
	if status.State != "preparing" {
		t.Fatalf("the state is %q", status.State)
	}
	if status.Progress != 100 {
		t.Fatalf("the progress is %v", status.Progress)
	}
	if status.CurrentVersion != "0.1.33" {
		t.Fatalf("the current version is %q", status.CurrentVersion)
	}
	if status.AvailableVersion != "0.1.35" || !status.UpdateAvailable {
		t.Fatalf("the available version is %q", status.AvailableVersion)
	}
	if status.DownloadSize != 1234 {
		t.Fatalf("the download size is %d", status.DownloadSize)
	}
	if len(status.Downloads) != 1 || status.Downloads[0].Total != 100 {
		t.Fatalf("the downloads are %+v", status.Downloads)
	}
	if len(status.UpgradePath) != 2 {
		t.Fatalf("the upgrade path is %+v", status.UpgradePath)
	}
}

func TestTheFirmwareStatusKeepsTheInstalledVersionAndBoundsTheProgress(t *testing.T) {
	payload := firmwareReply("FAILED", "0.1.33", "0.1.35")
	machine := payload["data"].(map[string]any)["state_machine"].(map[string]any)
	// The updater's own state machine can name the target version before
	// the system has actually changed.
	machine["current_version"] = "0.1.35"
	machine["overall_progress"] = 102
	machine["error_message"] = deviceUnknownError

	fs := newFirmwareServer(t, []map[string]any{payload})
	client := newFirmwareClient(t, fs.testServer, nil)

	status, err := client.FirmwareStatus(context.Background())
	if err != nil {
		t.Fatalf("FirmwareStatus: %v", err)
	}
	if status.CurrentVersion != "0.1.33" {
		t.Fatalf("the current version is %q", status.CurrentVersion)
	}
	if status.State != "failed" {
		t.Fatalf("the state is %q", status.State)
	}
	if status.Progress != 100 {
		t.Fatalf("the progress is %v", status.Progress)
	}
	if !strings.Contains(status.Error, "unknown error") {
		t.Fatalf("the error is %q", status.Error)
	}
}

func TestFirmwareCheckAsksWithoutInstalling(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{firmwareReply("idle", "0.1.33", "0.1.35")})
	client := newFirmwareClient(t, fs.testServer, nil)

	check, err := client.FirmwareCheck(context.Background())
	if err != nil {
		t.Fatalf("FirmwareCheck: %v", err)
	}
	if !check.Available {
		t.Fatal("the check says the service is not available")
	}
	if check.AvailableVersion != "0.1.35" {
		t.Fatalf("the available version is %q", check.AvailableVersion)
	}
	commands := fs.seenCommands()
	if len(commands) != 1 || commands[0] != pathUpgradeCheck {
		t.Fatalf("the commands are %+v", commands)
	}
}

func TestAnUnavailableFirmwareServiceDoesNotClaimThereIsNoUpdate(t *testing.T) {
	fs := newFirmwareServer(t, nil)
	client := newFirmwareClient(t, fs.testServer, nil)
	// The update service is not there: the status route answers 404.
	fs.testServer.Close()

	check, err := client.FirmwareCheck(context.Background())
	if err == nil {
		t.Fatal("the check did not fail")
	}
	if check.Available {
		t.Fatal("the check says the service is available")
	}
	if !strings.Contains(check.Message, "unavailable") {
		t.Fatalf("the message is %q", check.Message)
	}
}

func TestPrepareFirmwareDownloadsTheVersion(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{firmwareReply("idle", "0.1.33", "0.1.35")})
	client := newFirmwareClient(t, fs.testServer, nil)

	_, err := client.PrepareFirmware(context.Background(), FirmwareRequest{
		TargetVersion: "0.1.35",
		Confirm:       ConfirmFirmwareUpdate("0.1.35"),
	})
	if err != nil {
		t.Fatalf("PrepareFirmware: %v", err)
	}
	commands := fs.seenCommands()
	if len(commands) != 1 {
		t.Fatalf("the commands are %+v", commands)
	}
	if commands[0] != pathUpgradePrepare+"?target_version=0.1.35" {
		t.Fatalf("the command is %q", commands[0])
	}
}

func TestPrepareFirmwareRefusesAVersionTheDeviceDoesNotOffer(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{firmwareReply("idle", "0.1.33", "0.1.36")})
	client := newFirmwareClient(t, fs.testServer, nil)

	_, err := client.PrepareFirmware(context.Background(), FirmwareRequest{
		TargetVersion: "0.1.35",
		Confirm:       ConfirmFirmwareUpdate("0.1.35"),
	})
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if !strings.Contains(err.Error(), "available version changed") {
		t.Fatalf("the error is %v", err)
	}
	if len(fs.seenCommands()) != 0 {
		t.Fatalf("the commands are %+v", fs.seenCommands())
	}
}

func TestPrepareFirmwareRefusesADeviceThatIsAlreadyUpdating(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{firmwareReply("downloading", "0.1.33", "0.1.35")})
	client := newFirmwareClient(t, fs.testServer, nil)

	_, err := client.PrepareFirmware(context.Background(), FirmwareRequest{
		TargetVersion: "0.1.35",
		Confirm:       ConfirmFirmwareUpdate("0.1.35"),
	})
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if !strings.Contains(err.Error(), "already has an update running") {
		t.Fatalf("the error is %v", err)
	}
	if len(fs.seenCommands()) != 0 {
		t.Fatalf("the commands are %+v", fs.seenCommands())
	}
}

func TestAFreshPrepareClearsTheCacheFirst(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{firmwareReply("failed", "0.1.33", "0.1.35")})
	client := newFirmwareClient(t, fs.testServer, nil)

	_, err := client.PrepareFirmware(context.Background(), FirmwareRequest{
		TargetVersion: "0.1.35",
		Fresh:         true,
		Confirm:       ConfirmFirmwareUpdate("0.1.35"),
	})
	if err != nil {
		t.Fatalf("PrepareFirmware: %v", err)
	}
	commands := fs.seenCommands()
	if len(commands) != 2 {
		t.Fatalf("the commands are %+v", commands)
	}
	if commands[0] != pathUpgradeClear {
		t.Fatalf("the first command is %q", commands[0])
	}
	if commands[1] != pathUpgradePrepare+"?target_version=0.1.35" {
		t.Fatalf("the second command is %q", commands[1])
	}
}

func TestAPausedPreparationIsResumed(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{firmwareReply("paused", "0.1.33", "0.1.35")})
	client := newFirmwareClient(t, fs.testServer, nil)

	_, err := client.PrepareFirmware(context.Background(), FirmwareRequest{
		TargetVersion: "0.1.35",
		Confirm:       ConfirmFirmwareUpdate("0.1.35"),
	})
	if err != nil {
		t.Fatalf("PrepareFirmware: %v", err)
	}
	commands := fs.seenCommands()
	if len(commands) != 1 || commands[0] != pathUpgradeResume {
		t.Fatalf("the commands are %+v", commands)
	}
}

func TestPrepareFirmwareRefusesWhatItCannotSend(t *testing.T) {
	cases := []struct {
		name    string
		request FirmwareRequest
	}{
		{
			name: "a version that is not a version",
			request: FirmwareRequest{
				TargetVersion: "../reset",
				Confirm:       ConfirmFirmwareUpdate("../reset"),
			},
		},
		{
			name: "no confirmation",
			request: FirmwareRequest{
				TargetVersion: "0.1.35",
			},
		},
		{
			name: "a confirmation for another version",
			request: FirmwareRequest{
				TargetVersion: "0.1.35",
				Confirm:       ConfirmFirmwareUpdate("0.1.36"),
			},
		},
		{
			name: "a confirmation for another command",
			request: FirmwareRequest{
				TargetVersion: "0.1.35",
				Confirm:       ConfirmDisplayName(),
			},
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fs := newFirmwareServer(t, []map[string]any{firmwareReply("idle", "0.1.33", "0.1.35")})
			client := newFirmwareClient(t, fs.testServer, nil)

			_, err := client.PrepareFirmware(context.Background(), test.request)
			if err == nil {
				t.Fatal("the call did not fail")
			}
			if len(fs.seenCommands()) != 0 {
				t.Fatalf("the commands are %+v", fs.seenCommands())
			}
		})
	}
}

func TestInstallPreparedFirmwareSendsTheInstallOnce(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{firmwareReply("prepared", "0.1.33", "0.1.35")})
	client := newFirmwareClient(t, fs.testServer, nil)

	_, err := client.InstallPreparedFirmware(context.Background(), FirmwareRequest{
		TargetVersion: "0.1.35",
		Confirm:       ConfirmFirmwareUpdate("0.1.35"),
	})
	if err != nil {
		t.Fatalf("InstallPreparedFirmware: %v", err)
	}
	commands := fs.seenCommands()
	if len(commands) != 1 {
		t.Fatalf("the commands are %+v", commands)
	}
	if commands[0] != pathUpgradeTo+"?target_version=prepared" {
		t.Fatalf("the command is %q", commands[0])
	}
}

func TestInstallPreparedFirmwareRefusesADifferentPreparedVersion(t *testing.T) {
	// The device has prepared another version than the one that was asked
	// for. The install is not started.
	payload := firmwareReply("prepared", "0.1.33", "0.1.36")
	machine := payload["data"].(map[string]any)["state_machine"].(map[string]any)
	machine["prepare_version"] = "0.1.36"

	fs := newFirmwareServer(t, []map[string]any{payload})
	client := newFirmwareClient(t, fs.testServer, nil)

	_, err := client.InstallPreparedFirmware(context.Background(), FirmwareRequest{
		TargetVersion: "0.1.35",
		Confirm:       ConfirmFirmwareUpdate("0.1.35"),
	})
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if !strings.Contains(err.Error(), "prepared a different version") {
		t.Fatalf("the error is %v", err)
	}
	if len(fs.seenCommands()) != 0 {
		t.Fatalf("the commands are %+v", fs.seenCommands())
	}
}

func TestInstallPreparedFirmwareRefusesADeviceWithNothingPrepared(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{firmwareReply("idle", "0.1.33", "0.1.35")})
	client := newFirmwareClient(t, fs.testServer, nil)

	_, err := client.InstallPreparedFirmware(context.Background(), FirmwareRequest{
		TargetVersion: "0.1.35",
		Confirm:       ConfirmFirmwareUpdate("0.1.35"),
	})
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if len(fs.seenCommands()) != 0 {
		t.Fatalf("the commands are %+v", fs.seenCommands())
	}
}

func TestThePreparedVersionIsReadAgainRightBeforeTheInstall(t *testing.T) {
	// The owner was shown that the device has prepared 0.1.35. Between that
	// reading and the install, the device changed its mind and prepared
	// something else. The install has to be refused, because the version
	// that is installed must be the version that was asked for.
	changed := firmwareReply("prepared", "0.1.33", "0.1.36")
	machine := changed["data"].(map[string]any)["state_machine"].(map[string]any)
	machine["prepare_version"] = "0.1.36"

	fs := newFirmwareServer(t, []map[string]any{
		firmwareReply("prepared", "0.1.33", "0.1.35"),
		changed,
	})
	client := newFirmwareClient(t, fs.testServer, nil)

	seen, err := client.FirmwareStatus(context.Background())
	if err != nil {
		t.Fatalf("FirmwareStatus: %v", err)
	}
	if seen.PreparedVersion != "0.1.35" {
		t.Fatalf("the prepared version is %q", seen.PreparedVersion)
	}

	_, err = client.InstallPreparedFirmware(context.Background(), FirmwareRequest{
		TargetVersion: "0.1.35",
		Confirm:       ConfirmFirmwareUpdate("0.1.35"),
	})
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if !strings.Contains(err.Error(), "different version") {
		t.Fatalf("the error is %v", err)
	}
	if len(fs.seenCommands()) != 0 {
		t.Fatalf("the commands are %+v", fs.seenCommands())
	}
}

func TestALostInstallReplyIsObservedAndNotRepeated(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{firmwareReply("prepared", "0.1.33", "0.1.35")})
	fs.mu.Lock()
	fs.hang = true
	fs.mu.Unlock()
	client := newFirmwareClient(t, fs.testServer, func(cfg *Config) {
		cfg.MutationTimeout = 40 * time.Millisecond
	})

	_, err := client.InstallPreparedFirmware(context.Background(), FirmwareRequest{
		TargetVersion: "0.1.35",
		Confirm:       ConfirmFirmwareUpdate("0.1.35"),
	})
	if err == nil {
		t.Fatal("the call did not fail")
	}
	var de *Error
	if !errors.As(err, &de) || !de.Ambiguous() {
		t.Fatalf("the error is %v, want an ambiguous one", err)
	}
	if !strings.Contains(de.Message, "sent") {
		t.Fatalf("the message is %q", de.Message)
	}
	commands := fs.seenCommands()
	if len(commands) != 1 {
		t.Fatalf("the install command was sent %d times", len(commands))
	}
}

func TestTheMonitorWaitsForTheVersionToBePrepared(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{
		firmwareReply("preparing", "0.1.33", "0.1.35"),
		firmwareReply("prepared", "0.1.33", "0.1.35"),
	})
	client := newFirmwareClient(t, fs.testServer, nil)

	status, err := client.MonitorFirmware(context.Background(), "0.1.35", PhasePrepared)
	if err != nil {
		t.Fatalf("MonitorFirmware: %v", err)
	}
	if status.State != FirmwareStatePrepared {
		t.Fatalf("the state is %q", status.State)
	}
	if status.PreparedVersion != "0.1.35" {
		t.Fatalf("the prepared version is %q", status.PreparedVersion)
	}
}

func TestTheMonitorToleratesTheStaleFailureOfAJustStartedPreparation(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{
		firmwareReply("failed", "0.1.33", "0.1.35"),
		firmwareReply("prepared", "0.1.33", "0.1.35"),
	})
	client := newFirmwareClient(t, fs.testServer, func(cfg *Config) {
		cfg.PrepareGrace = 200 * time.Millisecond
	})

	status, err := client.MonitorFirmware(context.Background(), "0.1.35", PhasePrepared)
	if err != nil {
		t.Fatalf("MonitorFirmware: %v", err)
	}
	if status.State != FirmwareStatePrepared {
		t.Fatalf("the state is %q", status.State)
	}
}

func TestTheMonitorReportsAFailureThatOutlivesTheGrace(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{firmwareReply("failed", "0.1.33", "0.1.35")})
	client := newFirmwareClient(t, fs.testServer, func(cfg *Config) {
		cfg.PrepareGrace = 10 * time.Millisecond
	})

	_, err := client.MonitorFirmware(context.Background(), "0.1.35", PhasePrepared)
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if !strings.Contains(err.Error(), "failed") {
		t.Fatalf("the error is %v", err)
	}
}

func TestTheMonitorRefusesADifferentPreparedVersion(t *testing.T) {
	payload := firmwareReply("prepared", "0.1.33", "0.1.36")
	machine := payload["data"].(map[string]any)["state_machine"].(map[string]any)
	machine["prepare_version"] = "0.1.36"

	fs := newFirmwareServer(t, []map[string]any{payload})
	client := newFirmwareClient(t, fs.testServer, nil)

	_, err := client.MonitorFirmware(context.Background(), "0.1.35", PhasePrepared)
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if !strings.Contains(err.Error(), "different version") {
		t.Fatalf("the error is %v", err)
	}
}

func TestTheMonitorConfirmsTheInstallAgainstTheDeviceItself(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{firmwareReply("success", "0.1.35", "0.1.35")})
	fs.osVersion = "0.1.35"
	client := newFirmwareClient(t, fs.testServer, nil)

	status, err := client.MonitorFirmware(context.Background(), "0.1.35", PhaseInstalled)
	if err != nil {
		t.Fatalf("MonitorFirmware: %v", err)
	}
	if status.State != FirmwareStateSuccess {
		t.Fatalf("the state is %q", status.State)
	}
}

func TestTheMonitorKeepsWaitingWhenTheDeviceIsNotRunningTheVersionYet(t *testing.T) {
	// The updater says the update succeeded, but the device still runs the
	// old version. The updater's word for it is not the device's.
	fs := newFirmwareServer(t, []map[string]any{firmwareReply("success", "0.1.35", "0.1.35")})
	fs.osVersion = "0.1.33"
	client := newFirmwareClient(t, fs.testServer, func(cfg *Config) {
		cfg.MonitorTimeout = 60 * time.Millisecond
		cfg.PollInterval = 5 * time.Millisecond
	})

	_, err := client.MonitorFirmware(context.Background(), "0.1.35", PhaseInstalled)
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("the error is %v", err)
	}
}

func TestTheMonitorRefusesAVersionItCannotCheck(t *testing.T) {
	fs := newFirmwareServer(t, nil)
	client := newFirmwareClient(t, fs.testServer, nil)

	_, err := client.MonitorFirmware(context.Background(), "latest", PhaseInstalled)
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if fs.count() != 0 {
		t.Fatalf("the server saw %d requests", fs.count())
	}
}

func TestAFirmwareCommandIsOnlyEverSentToOneAddress(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{firmwareReply("prepared", "0.1.33", "0.1.35")})
	client := newFirmwareClient(t, fs.testServer, func(cfg *Config) {
		cfg.FallbackURLs = []string{"http://192.0.2.9:80"}
	})

	// A read may be tried on the next address.
	reads := client.addresses(request{op: "FirmwareStatus", port: client.firmwarePort})
	if len(reads) != 2 {
		t.Fatalf("the read addresses are %+v", reads)
	}
	// A command is never sent to a second address: the device may still be
	// doing the work the first call asked for.
	commands := client.addresses(request{op: "InstallPreparedFirmware", mutating: true, port: client.firmwarePort})
	if len(commands) != 1 {
		t.Fatalf("the command addresses are %+v", commands)
	}
	if commands[0] != client.BaseURL() && !strings.HasPrefix(commands[0], client.BaseURL()) {
		t.Fatalf("the command address is %q, want the primary one", commands[0])
	}
}

func TestTheFirmwareFailureHintReadsTheDeviceLog(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, pathUpgradeLogs):
			writeJSON(w, http.StatusOK, map[string]any{
				"data": map[string]any{
					"total_lines": 900,
					"lines": []string{
						"lookup images.tiinycdn.com: connection refused",
					},
				},
			})
		default:
			writeJSON(w, http.StatusOK, map[string]any{})
		}
	})
	client := newFirmwareClient(t, ts, nil)

	hint := client.firmwareFailureHint(context.Background())
	if hint == "" {
		t.Fatal("the log hint is empty")
	}
	if !strings.Contains(hint, "resolve") {
		t.Fatalf("the hint is %q", hint)
	}
}

func TestTheFirmwareStatusReportsALockedDevice(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pathUpgradeStatus:
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "gone"})
		case pathAccountConnect:
			writeJSON(w, http.StatusOK, map[string]any{
				"data_state": "locked",
				"auth_key":   "account-key-secret",
			})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "unknown"})
		}
	})
	client := newFirmwareClient(t, ts, nil)

	status, err := client.FirmwareStatus(context.Background())
	if err == nil {
		t.Fatal("the call did not fail")
	}
	if status.Reachable {
		t.Fatal("the status says the service is reachable")
	}
	if !status.Locked {
		t.Fatal("the status does not say the device is locked")
	}
	if !strings.Contains(status.Message, "Unlock") {
		t.Fatalf("the message is %q", status.Message)
	}
	if containsSecret(status.Message, "account-key-secret") {
		t.Fatalf("the message holds an account token: %s", status.Message)
	}
}

func TestTheFirmwareStatusSummarizesAnAnswerItCannotRead(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, []any{"not", "the", "shape"})
	})
	client := newFirmwareClient(t, ts, nil)

	_, err := client.FirmwareStatus(context.Background())
	if err == nil {
		t.Fatal("the call did not fail")
	}
	var de *Error
	if !errors.As(err, &de) || de.Kind != KindDecode {
		t.Fatalf("the error is %v, want a decode error", err)
	}
}

func TestTheFirmwareServiceIsCalledWithItsVirtualHost(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{firmwareReply("idle", "0.1.33", "0.1.35")})
	client := newFirmwareClient(t, fs.testServer, nil)

	if _, err := client.FirmwareStatus(context.Background()); err != nil {
		t.Fatalf("FirmwareStatus: %v", err)
	}
	requests := fs.requests()
	for _, request := range requests {
		if request.Host != FirmwareVirtualHost {
			t.Fatalf("the host header is %q, want %q", request.Host, FirmwareVirtualHost)
		}
	}
}

func TestTheFirmwarePrepareCommandCarriesTheVersionInTheQuery(t *testing.T) {
	fs := newFirmwareServer(t, []map[string]any{firmwareReply("idle", "0.1.33", "0.1.35")})
	client := newFirmwareClient(t, fs.testServer, nil)

	_, err := client.PrepareFirmware(context.Background(), FirmwareRequest{
		TargetVersion: "0.1.35",
		Confirm:       ConfirmFirmwareUpdate("0.1.35"),
	})
	if err != nil {
		t.Fatalf("PrepareFirmware: %v", err)
	}
	requests := fs.requests()
	found := false
	for _, request := range requests {
		if request.Path != pathUpgradePrepare {
			continue
		}
		found = true
		if request.Query != "target_version=0.1.35" {
			t.Fatalf("the query is %q", request.Query)
		}
	}
	if !found {
		t.Fatalf("the paths are %+v", fs.paths())
	}
}
