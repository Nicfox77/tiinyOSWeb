package webui

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"pocket-console/internal/adminauth"
)

type pairedReads struct{ snapshot, details chan struct{} }

func (*pairedReads) Describe() string { return "paired fixture reads" }
func (p *pairedReads) Snapshot(ctx context.Context) (Snapshot, error) {
	close(p.snapshot)
	select {
	case <-p.details:
		return NewSampleProvider().Snapshot(ctx)
	case <-ctx.Done():
		return Snapshot{}, ctx.Err()
	}
}
func (p *pairedReads) detail(ctx context.Context) {
	close(p.details)
	select {
	case <-p.snapshot:
	case <-ctx.Done():
	}
}
func (p *pairedReads) Models(ctx context.Context) ModelCatalog         { p.detail(ctx); return ModelCatalog{} }
func (*pairedReads) ModelAction(context.Context, string, string) error { return nil }
func (p *pairedReads) Settings(ctx context.Context) DeviceSettings {
	p.detail(ctx)
	return DeviceSettings{}
}
func (*pairedReads) CheckUpdates(context.Context) error { return nil }

func TestNavigationReadsSnapshotAndPageDetailsConcurrently(t *testing.T) {
	for _, path := range []string{"/models", "/settings"} {
		t.Run(path, func(t *testing.T) {
			pair := &pairedReads{snapshot: make(chan struct{}), details: make(chan struct{})}
			ui, err := New(Options{Auth: &adminauth.Auth{}, Provider: pair, ModelManager: pair, SettingsManager: pair})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			r := httptest.NewRequest("GET", path, nil).WithContext(ctx)
			w := httptest.NewRecorder()
			// Direct view invocation isolates the read concurrency. Session and
			// CSRF middleware are exercised by the authenticated route tests.
			if path == "/models" {
				ui.handleModels(w, r)
			} else {
				ui.handleSettings(w, r)
			}
			if w.Code != 200 || ctx.Err() != nil {
				t.Fatal("independent page reads ran sequentially", w.Code)
			}
		})
	}
}
