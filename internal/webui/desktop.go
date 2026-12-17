package webui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"pocket-console/internal/appadmin"
	"pocket-console/internal/benchmark"
	"pocket-console/internal/device"
	mem "pocket-console/internal/pocketmemory"
)

func (s *Server) desktopResources(w http.ResponseWriter, r *http.Request) {
	live, ok := s.provider.(*snapshotCache).source.(*LiveProvider)
	if !ok {
		http.Error(w, "Readings unavailable", 503)
		return
	}
	if s.observe {
		// A dedicated NPU status request can advance pending loads on some firmware.
		// Use only passive system counters in observation mode.
		sys, e := live.client.SystemStatus(r.Context())
		if e != nil || sys == nil || sys.Memory.TotalBytes <= 0 {
			http.Error(w, "Readings unavailable", 503)
			return
		}
		data := map[string]any{"passive": true}
		if len(sys.CPU.PerCorePercent) > 0 || sys.CPU.TotalPercent > 0 {
			data["soc"] = sys.CPU.TotalPercent
		}
		if sys.Memory.UsedBytes > 0 {
			data["ram"] = 100 * float64(sys.Memory.UsedBytes) / float64(sys.Memory.TotalBytes)
		} else if sys.Memory.UsagePercent > 0 {
			data["ram"] = sys.Memory.UsagePercent
		}
		if len(sys.NPUs) > 0 {
			n := sys.NPUs[0]
			data["npu"] = n.UtilizationPercent
			data["usedMB"] = n.MemoryUsedMB
			data["totalMB"] = n.MemoryTotalMB
		}
		if sys.Disk.TotalBytes > 0 && sys.Disk.UsedBytes >= 0 && sys.Disk.UsedBytes <= sys.Disk.TotalBytes {
			data["diskTotal"] = sys.Disk.TotalBytes
			data["diskUsed"] = sys.Disk.UsedBytes
		}
		desktopData(w, data)
		return
	}
	reader, ok := live.client.(interface {
		NPUStatus(context.Context) (*device.NPUStatusResponse, error)
	})
	if !ok {
		http.Error(w, "Readings unavailable", 503)
		return
	}
	status, err := reader.NPUStatus(r.Context())
	if err != nil || status == nil || len(status.Devices) == 0 {
		http.Error(w, "Readings unavailable", 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	d := status.Devices[0]
	desktopData(w, map[string]any{"npu": d.UtilPercent, "ram": status.Memory.UsagePercent, "soc": status.CPU.TotalPercent,
		"temperature": d.TempC, "watts": d.PowerW, "usedMB": d.MemUsedMB, "totalMB": d.MemTotalMB})
}

func (s *Server) desktopChat(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.administration == nil {
		http.Error(w, "Chat unavailable", 503)
		return
	}
	client, err := benchmark.NewClient(appadmin.DefaultGatewayBaseURL, s.administration.GatewayKey)
	if err != nil {
		http.Error(w, "Chat unavailable", 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet {
		models, preferred, err := s.desktopModels(r.Context(), client)
		if err != nil {
			http.Error(w, "Models unavailable", 503)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"models": models, "preferred": preferred, "csrf": s.auth.CSRF(r)})
		return
	}
	var messages []benchmark.Message
	if json.Unmarshal([]byte(r.PostForm.Get("messages")), &messages) != nil {
		http.Error(w, "Invalid messages", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 52*time.Second)
	defer cancel()
	question, retain := s.withMemory(ctx, messages)
	answer, err := client.Chat(ctx, r.PostForm.Get("model"), messages)
	if err != nil {
		http.Error(w, "Response not confirmed. Check Tasks before resubmitting.", 502)
		return
	}
	if retain {
		s.remember(ctx, question, answer)
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"answer": answer})
}

func (s *Server) desktopDetails(w http.ResponseWriter, r *http.Request) {
	snapshot, err := s.provider.Snapshot(r.Context())
	if err != nil {
		http.Error(w, "Device details unavailable", 503)
		return
	}
	d := snapshot.Device
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]string{"serial": d.Serial, "deviceName": d.Name, "deviceModel": d.Product, "ram": d.MemoryTotal, "storageCapacityText": d.StorageTotal})
}

func (s *Server) desktopReport(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("section") == "catalog" {
		http.NotFound(w, r)
		return
	}
	live, ok := s.provider.(*snapshotCache).source.(*LiveProvider)
	if !ok {
		http.Error(w, "Report unavailable", 503)
		return
	}
	reader, ok := live.client.(interface {
		DesktopReport(context.Context, string) (any, error)
	})
	if !ok {
		http.Error(w, "Report unavailable", 503)
		return
	}
	report, err := reader.DesktopReport(r.Context(), r.PathValue("section"))
	if err != nil {
		http.Error(w, "Report unavailable", 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(report)
}

func (s *Server) desktopUpload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	live, ok := s.provider.(*snapshotCache).source.(*LiveProvider)
	uploader, available := s.settingsManager.(interface {
		VaultUpload(context.Context, string, string, []byte) (string, error)
	})
	if !ok || !available || r.PostForm.Get("confirmed") != "upload" || r.MultipartForm == nil || len(r.MultipartForm.File["file"]) != 1 {
		http.Error(w, "Upload unavailable", 400)
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "File required", 400)
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (8<<20)+1))
	if err != nil || len(data) > 8<<20 {
		http.Error(w, "File too large", 413)
		return
	}
	if r.PostForm.Get("provider") == "hindsight" {
		if s.site.Model == "" {
			http.Error(w, "Hindsight unavailable", 503)
			return
		}
		id, err := mem.Upload(r.Context(), header.Filename, data)
		if err != nil {
			http.Error(w, "Check Hindsight operations before retrying", 502)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"source": id})
		return
	}
	if provider := r.PostForm.Get("provider"); provider != "" && provider != "vault" {
		http.Error(w, "Unknown provider", 400)
		return
	}
	discovery, ok := live.client.(interface {
		DeviceJSON(context.Context) (*device.DeviceIdentity, error)
	})
	if !ok {
		http.Error(w, "Device identity unavailable", 503)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 52*time.Second)
	defer cancel()
	identity, err := discovery.DeviceJSON(ctx)
	if err != nil || identity == nil || identity.DeviceID == "" {
		http.Error(w, "Device identity unavailable", 503)
		return
	}
	id, err := uploader.VaultUpload(ctx, identity.DeviceID, header.Filename, data)
	if err != nil {
		http.Error(w, "Upload unconfirmed. Inspect Vault before retrying.", 502)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"source": id})
}
