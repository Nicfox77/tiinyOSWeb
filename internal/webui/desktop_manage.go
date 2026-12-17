package webui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"pocket-console/internal/modellane"
	"pocket-console/internal/pocketmemory"
	"pocket-console/internal/pocketops"
)

func desktopData(w http.ResponseWriter, data any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(data)
}
func (s *Server) desktopModelList(w http.ResponseWriter, r *http.Request) {
	desktopData(w, s.controlCatalog(r))
}

type vendorJob struct {
	sync.Mutex
	active  bool
	message string
}

func (s *Server) vendorPath() string {
	return filepath.Join(filepath.Dir(s.modelStoreDir), "vendor-action.json")
}
func (s *Server) vendorStatus() (string, bool) {
	j := &s.vendorState
	j.Lock()
	defer j.Unlock()
	if !j.active {
		if _, err := os.Lstat(s.vendorPath()); !os.IsNotExist(err) {
			return "Previous app operation unconfirmed. Verify installed apps before acknowledging.", true
		}
	}
	return j.message, false
}

// The read-only preflight and the action use the same checks. Always
// recheck after the single-use confirmation, even for a recent preflight.
func (s *Server) powerBlock(ctx context.Context, r *http.Request) string {
	if s.firmwareManager() == nil {
		return "Updater unavailable"
	}
	fw := s.firmwareManager().Firmware(ctx)
	if !fw.Reachable || fw.Active || fw.Pending {
		return "Check firmware status"
	}
	models := s.modelManager.Models(ctx)
	if models.Pending || models.Blocked != "" || len(models.Jobs) > 0 || len(models.Tasks) > 0 {
		return "Check model operations"
	}
	if _, uncertain := s.vendorStatus(); uncertain {
		return "Check vendor app status"
	}
	if s.benchmarkView(r).BenchmarkActive != "" {
		return "Benchmark in progress"
	}
	if !s.pocket.Idle(ctx) {
		return "Inference busy or unconfirmed"
	}
	return ""
}

// Only the native gateway holds the TLS identity. This client never reads it.
var networkModes = map[string][]string{
	"local": {"lan", "usb"}, "all": {"lan", "usb", "mesh"}, "mesh": {"mesh"}, "ssh": {},
	"lan": {"lan"}, "usb": {"usb"}, "lan-mesh": {"lan", "mesh"}, "usb-mesh": {"usb", "mesh"},
}

func (s *Server) consoleAccess(ctx context.Context, w http.ResponseWriter, r *http.Request, mode string) {
	if s.localLane == nil || s.observe {
		http.Error(w, "Persistent management required", 403)
		return
	}
	ingress := r.Header.Get("X-Tiiny-Access")
	method, target := "GET", "http://localhost/"
	if mode != "" {
		enabled, ok := networkModes[mode]
		if !ok || (ingress != "" && !slices.Contains(enabled, ingress)) {
			http.Error(w, "Keep the current connection enabled or switch to SSH recovery first", 409)
			return
		}
		method, target = "POST", target+"?mode="+mode
	}
	client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", "/run/tiinyos-web-access/control.sock")
		}}}
	req, _ := http.NewRequestWithContext(ctx, method, target, nil)
	resp, err := client.Do(req)
	if err == nil {
		defer resp.Body.Close()
		var v map[string]any
		if resp.StatusCode == 200 && json.NewDecoder(io.LimitReader(resp.Body, 32768)).Decode(&v) == nil && v != nil {
			v["current"] = ingress
			desktopData(w, v)
			return
		}
	}
	http.Error(w, "Access gateway unavailable. Check automatic startup.", 503)
}

func (s *Server) manageRead(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()
	switch r.PathValue("section") {
	case "access":
		s.consoleAccess(ctx, w, r, "")
		return
	case "speed":
		if s.benchmarks != nil {
			desktopData(w, latestSustained(s.benchmarks.History()))
			return
		}
	case "custom":
		if s.administration != nil && s.appManager != nil {
			data := s.administration.Administration(ctx, "apps", false)
			rows := []map[string]any{}
			for _, app := range data.Apps {
				rows = append(rows, map[string]any{"name": app.Name, "status": app.Status, "backups": len(app.Backups), "persistent": app.DataPath != ""})
			}
			desktopData(w, rows)
			return
		}
	case "apps":
		if rows, e := s.pocket.Catalog(ctx); e == nil {
			msg, uncertain := s.vendorStatus()
			desktopData(w, map[string]any{"apps": rows, "message": msg, "uncertain": uncertain})
			return
		}
	case "readiness":
		reason := "Device operation in progress"
		if s.deviceWrite.TryLock() {
			defer s.deviceWrite.Unlock()
			reason = s.powerBlock(ctx, r)
		}
		desktopData(w, map[string]string{"blocked": reason})
		return
	case "power":
		if on, e := s.pocket.Power(ctx); e == nil {
			desktopData(w, map[string]bool{"enabled": on})
			return
		}
	case "files":
		id, path := r.URL.Query().Get("id"), r.URL.Query().Get("path")
		if validEnvID(id) && len(path) <= 300 {
			if v, e := s.hostAction(ctx, "files", id, path); e == nil {
				desktopData(w, v)
				return
			}
		}
	case "comfy":
		if v, e := s.hostAction(ctx, "comfy", "", ""); e == nil {
			var data struct {
				State  string `json:"state"`
				Origin string `json:"origin"`
			}
			if json.Unmarshal(v, &data) == nil {
				data.Origin = s.site.Origin("9444")
				desktopData(w, data)
				return
			}
		}
	case "mesh", "usage", "zero-docker":
		if v, e := s.hostAction(ctx, r.PathValue("section"), "", ""); e == nil {
			desktopData(w, v)
			return
		}
	case "services":
		if s.localLane != nil {
			enabled, err := s.restoreEnabled()
			if err != nil {
				break
			}
			policy := "disabled"
			if enabled {
				policy = "enabled"
			}
			var saved struct {
				Models  []string `json:"models"`
				Attempt []string `json:"attempt"`
			}
			raw, err := os.ReadFile(filepath.Join(s.localLane.Dir, "residency.json"))
			if err != nil && !os.IsNotExist(err) || err == nil && json.Unmarshal(raw, &saved) != nil {
				break
			}
			data := map[string]any{}
			if v, e := s.hostAction(ctx, "services", "", ""); e == nil {
				_ = json.Unmarshal(v, &data)
			}
			units, ok := data["units"].(map[string]any)
			if !ok {
				units = map[string]any{}
			}
			units["Model residency"] = map[string]string{"policy": policy}
			data["standalone"], data["models"], data["pending"], data["units"] = true, saved.Models, len(saved.Attempt) > 0, units
			desktopData(w, data)
			return
		}
		if v, e := s.hostAction(ctx, "services", "", ""); e == nil {
			desktopData(w, v)
			return
		}
	case "host":
		if v, e := s.hostAction(ctx, "status", "", ""); e == nil {
			desktopData(w, v)
			return
		}
	}
	http.Error(w, "Service unavailable", 503)
}

var meshServer = regexp.MustCompile(`^https://(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]{2,63}(:[0-9]{1,5})?/?$`)
var meshProfile = regexp.MustCompile("^[0-9a-f]{4,32}$")
var vendorID = regexp.MustCompile("^wa-[a-z0-9][a-z0-9_-]{0,79}$")
var envLimits = regexp.MustCompile(`^(small|medium|large|([1-9]|10)-([2-9]|1[0-9]|20)-(512|1024|2048|4096))$`)
var envID = regexp.MustCompile("^[a-z](?:[a-z0-9-]{0,26}[a-z0-9])?$")

func validEnvID(id string) bool {
	// The legacy owner workspace is reserved independently of its current existence.
	return id != "pocket-dev" && envID.MatchString(id)
}

func validChange(op, id, option string) bool {
	switch op {
	case "console-access":
		_, ok := networkModes[option]
		return id == "console" && ok
	case "zero-install", "zero-start", "zero-stop":
		return id == "pocket-zeroclaw" && option == ""
	case "comfy-install", "comfy-start", "comfy-stop":
		return id == "pocket-comfyui" && option == ""
	case "service-start", "service-stop":
		return option == "" && slices.Contains([]string{"vault", "residency", "hindsight"}, id)
	case "mesh-login":
		if id != "pocket" || len(option) > 255 || !meshServer.MatchString(option) {
			return false
		}
		u, err := url.Parse(option)
		if err != nil {
			return false
		}
		name := strings.ToLower(u.Hostname())
		if strings.HasSuffix(name, ".localhost") || strings.HasSuffix(name, ".localdomain") {
			return false
		}
		if u.Port() == "" {
			return true
		}
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		return err == nil && port > 0
	case "mesh-switch":
		return id == "pocket" && meshProfile.MatchString(option)
	case "mesh-down", "shutdown", "restart", "ac-on", "ac-off", "tailscale", "install-mesh":
		return id == "pocket" && option == ""
	case "install", "start", "stop":
		return vendorID.MatchString(id) && len(option) <= 200
	case "acknowledge":
		return id == "reviewed" && option == ""
	case "create", "resize":
		if op == "create" {
			option = strings.TrimSuffix(strings.TrimSuffix(option, "-browser"), "-dev")
		}
		return validEnvID(id) && envLimits.MatchString(option)
	case "enable-dev", "disable-dev", "dev-tools", "enable-browser", "disable-browser", "zeroclaw", "boot", "halt", "remove":
		return validEnvID(id) && option == ""
	case "snapshot", "restore":
		return validEnvID(id) && option == ""
	case "snapshot-create", "snapshot-restore", "snapshot-delete":
		return validEnvID(id) && validEnvID(option)
	}
	return false
}
func (s *Server) hostAction(ctx context.Context, op, id, option string) (json.RawMessage, error) {
	return s.hostRequest(ctx, op, id, option)
}
func (s *Server) hostRequest(ctx context.Context, op, id string, option any) (json.RawMessage, error) {
	var d net.Dialer
	sock := filepath.Join(filepath.Dir(s.modelStoreDir), "host.sock")
	if s.localLane != nil {
		sock = "/run/tiinyos-web/host.sock"
	}
	c, e := d.DialContext(ctx, "unix", sock)
	if e != nil {
		return nil, e
	}
	defer c.Close()
	deadline, _ := ctx.Deadline()
	c.SetDeadline(deadline)
	if e = json.NewEncoder(c).Encode(map[string]any{"op": op, "id": id, "option": option}); e != nil {
		return nil, e
	}
	var v struct{ Value json.RawMessage }
	if e = json.NewDecoder(io.LimitReader(c, 1<<20)).Decode(&v); e != nil || len(v.Value) == 0 {
		return nil, errors.New("host refused")
	}
	return v.Value, nil
}
func (s *Server) manageChange(w http.ResponseWriter, r *http.Request) {
	op, id, opt := r.PostForm.Get("op"), r.PostForm.Get("id"), r.PostForm.Get("option")
	v := confirmation{Session: s.auth.CSRF(r), ID: id, Action: op, Area: "desktop:" + opt}
	if !validChange(op, id, opt) {
		http.Error(w, "Invalid selection", 400)
		return
	}
	if r.PathValue("step") == "review" {
		ticket, e := s.confirmations.issue(v)
		if e != nil {
			http.Error(w, "Too many pending reviews", 429)
			return
		}
		desktopData(w, map[string]string{"ticket": ticket})
		return
	}
	if r.PathValue("step") != "apply" || !s.confirmations.consume(r.PostForm.Get("ticket"), v) {
		http.Error(w, "New review required", 403)
		return
	}
	if !s.deviceWrite.TryLock() {
		http.Error(w, "Device operation in progress", 409)
		return
	}
	release := true
	defer func() {
		if release {
			s.deviceWrite.Unlock()
		}
	}()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 90*time.Second)
	defer cancel()
	switch op {
	case "console-access":
		s.consoleAccess(ctx, w, r, opt)
		return
	case "acknowledge":
		if _, u := s.vendorStatus(); u && os.Remove(s.vendorPath()) == nil {
			desktopData(w, true)
			return
		}
	case "install", "start", "stop":
		apps, e := s.pocket.Catalog(ctx)
		if e != nil {
			break
		}
		for _, a := range apps {
			if a.ID != id || opt != a.Version+"|"+a.Service || !slices.Contains(a.Actions, op) {
				continue
			}
			f, e := os.OpenFile(s.vendorPath(), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if e != nil {
				break
			}
			e = json.NewEncoder(f).Encode(vendorIntent{op, id})
			if e == nil {
				e = f.Sync()
			}
			f.Close()
			if e != nil {
				break
			}
			j := &s.vendorState
			j.Lock()
			j.active = true
			j.message = op + " · " + id + " in progress"
			j.Unlock()
			release = false
			go s.runVendor(op, a)
			desktopData(w, true)
			return
		}
	case "service-start", "service-stop":
		if s.localLane != nil && id == "residency" {
			if err := s.setRestore(ctx, op == "service-start"); err != nil {
				http.Error(w, "Restore setting unavailable. Check current operations and pending restore.", 409)
				return
			}
			desktopData(w, true)
			return
		}
		if reason := s.powerBlock(ctx, r); reason != "" {
			http.Error(w, reason, 409)
			return
		}
		if op == "service-stop" && id == "hindsight" {
			stats, e := pocketmemory.Status(ctx)
			if e != nil || stats.Pending != 0 {
				http.Error(w, "Check pending memory operations", 409)
				return
			}
		}
		if result, e := s.hostAction(ctx, op, id, opt); e == nil {
			desktopData(w, result)
			return
		}
	case "restart", "shutdown", "ac-on", "ac-off":
		if op == "restart" || op == "shutdown" {
			if s.powerBlock(ctx, r) != "" {
				http.Error(w, "Device busy or idle status unavailable", 409)
				return
			}
		}
		if s.pocket.SetPower(ctx, op) == nil {
			desktopData(w, true)
			return
		}
	default:
		if result, e := s.hostAction(ctx, op, id, opt); e == nil {
			desktopData(w, result)
			return
		}
	}
	http.Error(w, "Change unconfirmed. Check status before retrying.", 502)
}

type vendorIntent struct{ Action, ID string }

func (s *Server) runVendor(op string, a pocketops.App) {
	defer s.deviceWrite.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	err := s.pocket.Vendor(ctx, op, a)
	j := &s.vendorState
	j.Lock()
	defer j.Unlock()
	j.active = false
	j.message = ""
	if err == nil && os.Remove(s.vendorPath()) == nil {
		j.message = op + " · " + a.ID + " accepted. Refresh to check the service."
	}
}

func (s *Server) restoreEnabled() (bool, error) {
	info, err := os.Lstat(filepath.Join(s.localLane.Dir, "enabled"))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return false, errors.New("invalid restore setting")
	}
	return true, nil
}

func (s *Server) setRestore(ctx context.Context, enable bool) error {
	if s.observe || s.localLane == nil {
		return errors.New("management required")
	}
	unlock, err := s.localLane.Acquire(ctx, "")
	if err != nil {
		return err
	}
	defer unlock()
	current, err := s.restoreEnabled()
	if err != nil || current == enable {
		return err
	}
	marker := filepath.Join(s.localLane.Dir, "enabled")
	if !enable {
		return os.Remove(marker)
	}
	// Re-enabling starts a new baseline rather than replaying a disabled profile.
	path := filepath.Join(s.localLane.Dir, "residency.json")
	if raw, err := os.ReadFile(path); err == nil {
		var saved struct {
			Attempt []string `json:"attempt"`
		}
		if json.Unmarshal(raw, &saved) != nil || len(saved.Attempt) > 0 {
			return errors.New("unresolved restore")
		}
		if err = os.Remove(path); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return modellane.Save(marker, true)
}
