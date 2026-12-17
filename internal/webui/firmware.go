package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
)

type FirmwareView struct {
	Eligible                                                            []string
	PreparedJobID                                                       string
	Installed, Available, Prepared, State, Step, Notes, Message         string
	Progress                                                            float64
	Reachable, UpdateAvailable, Active, Pending, CanPrepare, CanInstall bool
}

func (fw FirmwareView) Allows(action, id string) bool {
	if id == "" || id == fw.Installed {
		return false
	}
	if action == "install" {
		return fw.CanInstall && id == fw.Prepared
	}
	return action == "prepare" && fw.CanPrepare && (id == fw.Available || slices.Contains(fw.Eligible, id))
}

type FirmwareManager interface {
	Firmware(context.Context) FirmwareView
	FirmwareAction(context.Context, string, string) error
}

func (s *Server) firmwareManager() FirmwareManager {
	m, _ := s.settingsManager.(FirmwareManager)
	return m
}
func (s *Server) handleFirmwareStatus(w http.ResponseWriter, r *http.Request) {
	m := s.firmwareManager()
	if s.auth == nil || m == nil {
		http.Error(w, "Firmware status unavailable", 403)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(m.Firmware(r.Context()))
}

func (s *Server) handleFirmwareCheck(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil || s.settingsManager == nil {
		http.Error(w, "Firmware check unavailable", 403)
		return
	}
	err := s.settingsManager.CheckUpdates(r.Context())
	dest := "/settings#firmware-heading"
	if err != nil {
		dest = "/settings?operation=unverified#firmware-heading"
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}
