// Command pocket-console serves the authenticated single-device console.
//
// The binary is self-contained: the templates, stylesheet, scripts and icons
// are embedded, so it runs offline and needs no assets on disk.
//
// Live mode requires private credential files. Explicit demo mode serves
// sample data on loopback for host preview.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"pocket-console/internal/modellane"
	"pocket-console/internal/pocketops"
	"pocket-console/internal/site"
	"strings"
	"syscall"
	"time"

	"pocket-console/internal/adminauth"
	"pocket-console/internal/appadmin"
	"pocket-console/internal/device"
	"pocket-console/internal/importsvc"
	"pocket-console/internal/webui"
)

// version is the prototype version shown in the interface.
var version = "0.17.2-model"

// defaultAddr is the loopback address the prototype listens on.
const defaultAddr = "127.0.0.1:8431"

func main() {
	addr := flag.String("addr", defaultAddr, "address to listen on (loopback only by default)")
	appTestInstance := flag.Bool("app-test-instance", false, "scope Open WebUI controls to an isolated verification instance on 8081")
	modelStoreDir := flag.String("model-store-dir", "/data/private/tiinyos-1.1.1", "trusted private tiinyOS renderer directory (optional)")
	controlDir := flag.String("model-control-dir", "", "verified shared device model-control mount")
	appDataDir := flag.String("managed-app-data-dir", "", "private bind mount for managed custom app data ownership")
	allowAppAdmin := flag.Bool("app-admin", false, "enable authenticated approved app controls")
	mode := flag.String("mode", "live", "live or demo (demo requires loopback bind)")
	adminFile := flag.String("admin-file", "/data/private/admin.json", "0600 provisioned admin password record")
	keyFile := flag.String("device-key-file", "/data/private/device-key", "0600 device bearer key file (never an environment variable)")
	deviceHost := flag.String("device-host", "127.0.0.1", "device API address")
	publicOrigin := flag.String("public-origin", "", "exact allowed browser origin(s), comma separated; required for external bind")
	bootstrapUSB := flag.String("bootstrap-usb", "", "if unprovisioned, pair on this USB address before serving; existing credentials are preserved")
	pairingAddr := flag.String("pairing-addr", "", "one-shot provisioning on the actual USB address, then exit")
	provision := flag.String("provision-admin", "", "create a new 0600 password record at this path, reading password from stdin, then exit")
	standalone := flag.Bool("standalone", false, "owner setup verified a standalone model controller")
	observe := flag.Bool("observe", false, "block authenticated console writes, allowing login and logout")
	preflight := flag.Bool("preview-check", false, "read-only local Pocket compatibility check using a device key on stdin")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("pocket-console %s\n", version)
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	if *preflight {
		if err := previewCheck(os.Stdin); err != nil {
			logger.Error("preview unavailable", "reason", err)
			os.Exit(1)
		}
		logger.Info("preview compatibility checks passed")
		return
	}
	if *provision != "" {
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, 1026))
		if err == nil {
			err = adminauth.Provision(*provision, strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r"))
		}
		if err != nil {
			logger.Error("admin provisioning failed", "error", err)
			os.Exit(1)
		}
		logger.Info("admin password record created", "path", *provision)
		return
	}
	if *bootstrapUSB != "" {
		if *pairingAddr != "" || *mode != "live" {
			logger.Error("bootstrap-usb requires live mode and cannot be combined with pairing-addr")
			os.Exit(1)
		}
		if _, e := adminauth.ReadPrivate(*adminFile); e != nil {
			*pairingAddr = *bootstrapUSB
		}
		if _, e := adminauth.ReadPrivate(*keyFile); e != nil {
			*pairingAddr = *bootstrapUSB
		}
	}
	if *pairingAddr != "" {
		if filepath.Base(*adminFile) != "admin.json" || filepath.Base(*keyFile) != "device-key" || filepath.Dir(*adminFile) != filepath.Dir(*keyFile) {
			logger.Error("pairing requires admin.json and device-key in the same private directory")
			os.Exit(1)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		logger.Info("awaiting one-shot provisioning from attached USB host", "addr", *pairingAddr)
		if err := adminauth.PairUSB(ctx, *pairingAddr, filepath.Dir(*adminFile), *deviceHost); err != nil {
			logger.Error("USB provisioning stopped", "error", err)
			os.Exit(1)
		}
		logger.Info("private credentials provisioned; pairing receiver closed")
		if *bootstrapUSB == "" {
			return
		}
	}
	provider, auth, err := configure(*mode, *addr, *deviceHost, *keyFile, *adminFile, *publicOrigin)
	if err != nil {
		logger.Error("configuration rejected", "error", err)
		os.Exit(1)
	}

	var manager webui.AppManager
	if *allowAppAdmin {
		if *mode != "live" || auth == nil {
			logger.Error("app administration requires authenticated live mode")
			os.Exit(1)
		}
		scoped, managerErr := newAppManager(*deviceHost, *keyFile, filepath.Dir(*adminFile))
		err = managerErr
		if scoped != nil {
			scoped.testInstance = *appTestInstance
		}
		manager = scoped
		if err != nil {
			logger.Error("app administration configuration failed", "error", err)
			os.Exit(1)
		}
	}
	var localLane *modellane.Lane
	if *standalone {
		*controlDir = filepath.Join(filepath.Dir(*adminFile), "model-control")
		st, e := os.Lstat(*controlDir)
		if *observe || *mode != "live" || *addr != "127.0.0.1:18431" || *deviceHost != "127.0.0.1" || auth == nil || e != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
			logger.Error("invalid standalone management configuration")
			os.Exit(1)
		}
		localLane = &modellane.Lane{Dir: *controlDir}
	}
	var models *consoleModels
	var settings *consoleSettings
	if *mode == "live" {
		models, settings, err = newControls(*deviceHost, *keyFile, filepath.Dir(*adminFile), *controlDir, localLane)
		if err != nil {
			logger.Error("device controls configuration rejected", "error", err)
			os.Exit(1)
		}
	}
	if _, err := os.Stat(filepath.Join(*modelStoreDir, "index.html")); err != nil {
		*modelStoreDir = ""
	}
	administration := administrationOption(settings, manager, filepath.Dir(*adminFile), *controlDir, *appDataDir)
	var benchmarks webui.BenchmarkService
	if runner, benchmarkErr := newBenchmarks(provider, models, administration, filepath.Dir(*adminFile)); benchmarkErr != nil {
		logger.Warn("benchmark integration unavailable", "error", benchmarkErr)
	} else if runner != nil {
		benchmarks = runner
	}
	location, siteErr := site.Load(filepath.Join(filepath.Dir(*adminFile), site.Filename))
	if siteErr != nil && !errors.Is(siteErr, os.ErrNotExist) {
		logger.Warn("Private app endpoints disabled: check site.json")
	}
	server, err := webui.New(webui.Options{
		LocalLane: localLane, Observe: *observe, Site: location,
		Benchmarks:    benchmarks,
		Pocket:        &pocketops.Client{HTTP: managementHTTP(), Key: keyProvider(*keyFile), Apps: *allowAppAdmin},
		ModelStoreDir: *modelStoreDir,
		Imports: func() webui.ImportService {
			if auth == nil {
				return nil
			}
			c, e := importsvc.FromFile(filepath.Join(filepath.Dir(*adminFile), "imports.json"))
			if e != nil {
				return nil
			}
			if models == nil || models.managed == nil {
				return nil
			}
			return &managedImportService{backend: c, models: models.managed}
		}(),
		MaintenanceFile: func() string {
			if *controlDir != "" {
				return filepath.Join(*controlDir, "maintenance.json")
			}
			return ""
		}(),
		Provider:              provider,
		AppManager:            manager,
		ModelManager:          modelManagerOption(models),
		SettingsManager:       settingsManagerOption(settings),
		AdministrationManager: administration,
		Auth:                  auth,
		Logger:                logger,
		Version:               version,
	})
	if err != nil {
		logger.Error("could not build the console", "error", err)
		os.Exit(1)
	}

	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("pocket console listening", "addr", *addr, "mode", *mode)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		logger.Error("server stopped unexpectedly", "error", err)
		os.Exit(1)
	case <-ctx.Done():
		logger.Info("shutting down")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("shutdown failed", "error", err)
	}
}

// isLoopback reports whether the address only accepts connections from the
// local machine.
func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// configure fails closed before opening a listening socket. Demonstration data
// is available only through an explicit mode and a literal loopback bind.
func configure(mode, addr, host, keyFile, adminFile, origins string) (webui.Provider, *adminauth.Auth, error) {
	if mode == "demo" {
		if !isLoopback(addr) {
			return nil, nil, errors.New("demo requires a loopback bind")
		}
		return webui.NewSampleProvider(), nil, nil
	}
	if mode != "live" {
		return nil, nil, errors.New("mode must be live or demo")
	}
	if origins == "" {
		if !isLoopback(addr) {
			return nil, nil, errors.New("external bind requires an explicit public-origin and provisioned authentication")
		}
		origins = "http://" + addr
	}
	allowed, e := adminauth.OriginList(origins)
	if e != nil {
		return nil, nil, e
	}
	auth, e := adminauth.New(adminFile, allowed)
	if e != nil {
		return nil, nil, e
	}
	key, e := adminauth.ReadPrivate(keyFile)
	if e != nil {
		return nil, nil, e
	}
	value := strings.TrimSpace(string(key))
	if value == "" || strings.ContainsAny(value, "\r\n") {
		return nil, nil, errors.New("invalid device key file")
	}
	live, e := liveProvider(host, value, keyProvider(keyFile))
	return live, auth, e
}
func liveProvider(host, value string, provider func() (string, error)) (*webui.LiveProvider, error) {
	client, e := device.New(device.Config{Host: host, Key: value, KeyProvider: provider, Timeout: 8 * time.Second, Transport: device.TransportVirtualHost,
		HTTPClient: managementHTTP(),
	})
	if e != nil {
		return nil, e
	}
	identity, e := device.New(device.Config{Host: host, Timeout: 5 * time.Second, HTTPClient: managementHTTP()})
	if e != nil {
		return nil, e
	}
	runtimeReader, e := appadmin.New(appadmin.Config{BaseURL: "http://" + net.JoinHostPort(host, "80"), Key: value, KeyProvider: provider, Timeout: 4 * time.Second, HTTPClient: managementHTTP()})
	if e != nil {
		return nil, e
	}
	return webui.NewLiveProvider(liveDeviceReader{Client: client, identity: identity, runtime: runtimeReader}, host), nil
}

// Discovery is public and must not receive the management bearer key.
type liveDeviceReader struct {
	*device.Client
	identity *device.Client
	runtime  *appadmin.Client
}

func (r liveDeviceReader) DeviceJSON(ctx context.Context) (*device.DeviceIdentity, error) {
	return r.identity.DeviceJSON(ctx)
}

// AppRuntime uses GET-only runtime evidence when summary state is stale.
func (r liveDeviceReader) AppRuntime(ctx context.Context, id string) (string, error) {
	s, e := r.runtime.Status(ctx, id)
	if e != nil {
		return "unknown", e
	}
	return s.RuntimeStatus(), nil
}

func modelManagerOption(m *consoleModels) webui.ModelManager {
	if m == nil {
		return nil
	}
	return m
}
func settingsManagerOption(m *consoleSettings) webui.SettingsManager {
	if m == nil {
		return nil
	}
	return m
}
