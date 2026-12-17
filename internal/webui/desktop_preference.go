package webui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"pocket-console/internal/appadmin"
	"pocket-console/internal/benchmark"
)

func (s *Server) preferredPath() string {
	return filepath.Join(filepath.Dir(s.modelStoreDir), "desktop-chat-model.json")
}

// Reorder only the chat view. The existing gateway remains authoritative for
// readiness. A preference never initiates a load or changes benchmark order.
func (s *Server) desktopModels(ctx context.Context, client *benchmark.Client) ([]benchmark.Model, string, error) {
	models, err := client.Models(ctx)
	if err != nil {
		return nil, "", err
	}
	preferred := ""
	raw, err := os.ReadFile(s.preferredPath())
	if errors.Is(err, os.ErrNotExist) {
		return models, "", nil
	}
	if err != nil || json.Unmarshal(raw, &preferred) != nil {
		return nil, "", errors.New("chat preference unavailable")
	}
	if i := slices.IndexFunc(models, func(m benchmark.Model) bool { return m.ID == preferred }); i > 0 {
		first := models[i]
		copy(models[1:i+1], models[:i])
		models[0] = first
	}
	return models, preferred, nil
}
func (s *Server) saveChatModel(id string) error {
	path := s.preferredPath()
	tmp, err := os.CreateTemp(filepath.Dir(path), ".chat-model-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = json.NewEncoder(tmp).Encode(id); err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	return os.Rename(tmp.Name(), path)
}
func (s *Server) desktopPreference(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PostForm.Get("model")
	if !r.PostForm.Has("model") || s.administration == nil {
		http.Error(w, "Model selection unavailable", 400)
		return
	}
	if id != "" {
		client, err := benchmark.NewClient(appadmin.DefaultGatewayBaseURL, s.administration.GatewayKey)
		if err != nil {
			http.Error(w, "Gateway unavailable", 503)
			return
		}
		models, err := client.Models(r.Context())
		if err != nil || !slices.ContainsFunc(models, func(m benchmark.Model) bool { return m.ID == id }) {
			http.Error(w, "Choose a ready chat model", 400)
			return
		}
	}
	if s.saveChatModel(id) != nil {
		http.Error(w, "Preference unavailable", 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"preferred": id})
}
