package main

import (
	"context"
	"encoding/json"
	"errors"
	"pocket-console/internal/webui"
)

// Import admission and download queue admission share the managed-model mutex.
// Python owns the device flock and durable control marker after admission.
type managedImportService struct {
	backend webui.ImportService
	models  *managedModels
}

func (s *managedImportService) Snapshot(ctx context.Context) (json.RawMessage, error) {
	return s.backend.Snapshot(ctx)
}
func (s *managedImportService) Call(ctx context.Context, action string, payload map[string]any) (json.RawMessage, error) {
	switch action {
	case "convert", "register", "unregister", "native-import":
		s.models.mu.Lock()
		defer s.models.mu.Unlock()
		if len(s.models.active) > 0 || len(s.models.queue) > 0 {
			return nil, errors.New("Finish or cancel queued downloads and resolve current model operations before importing")
		}
	}
	return s.backend.Call(ctx, action, payload)
}
