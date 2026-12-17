package main

import (
	"context"
	"encoding/json"
	"testing"
)

type admissionFixture struct{ calls int }

func (f *admissionFixture) Snapshot(context.Context) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func (f *admissionFixture) Call(context.Context, string, map[string]any) (json.RawMessage, error) {
	f.calls++
	return json.RawMessage(`{}`), nil
}
func TestImportsRefuseQueuedOrUnresolvedModelWorkBeforeBackendWrite(t *testing.T) {
	backend := &admissionFixture{}
	m := &managedModels{active: map[string]*modelJob{"download": {ID: "fixture"}}}
	s := &managedImportService{backend: backend, models: m}
	for _, action := range []string{"convert", "register", "unregister", "native-import"} {
		if _, e := s.Call(context.Background(), action, nil); e == nil {
			t.Fatal("admitted active work", action)
		}
	}
	if backend.calls != 0 {
		t.Fatal("backend called before admission")
	}
	delete(m.active, "download")
	m.queue = []modelJob{{ID: "queued"}}
	if _, e := s.Call(context.Background(), "register", nil); e == nil {
		t.Fatal("admitted queue")
	}
	if _, e := s.Call(context.Background(), "verify", nil); e != nil {
		t.Fatal("upload verification blocked", e)
	}
	m.queue = nil
	if _, e := s.Call(context.Background(), "register", nil); e != nil {
		t.Fatal(e)
	}
	if backend.calls != 2 {
		t.Fatal(backend.calls)
	}
}
