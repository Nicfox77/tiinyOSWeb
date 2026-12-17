package main

import (
	"context"
	"os"
	"path/filepath"
	"pocket-console/internal/modellane"
	"strings"
	"testing"
	"time"
)

func waitPost(t *testing.T, f *jobsFixture, key string) {
	t.Helper()
	until := time.Now().Add(8 * time.Second)
	for time.Now().Before(until) {
		if countPost(f, key) > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", key)
}
func TestDownloadQueueIsFIFOAndQueuedCancellationSendsNoDelete(t *testing.T) {
	f, m, _ := fixtureJobs(t)
	f.mu.Lock()
	delete(f.installed, modelA)
	delete(f.installed, modelB)
	f.mu.Unlock()
	for _, id := range []string{modelC, modelA, modelB} {
		if e := m.ModelAction(context.Background(), id, "download"); e != nil {
			t.Fatal(e)
		}
	}
	waitPost(t, f, "download:"+modelC)
	if countPost(f, "download") != 1 {
		t.Fatal("queued items started concurrently")
	}
	if e := m.ModelAction(context.Background(), modelA, "download"); e == nil {
		t.Fatal("duplicate model queued")
	}
	if e := m.ModelAction(context.Background(), modelB, "cancel-download"); e != nil {
		t.Fatal(e)
	}
	if countPost(f, "delete") != 0 {
		t.Fatal("queued cancellation deleted native files")
	}
	f.mu.Lock()
	f.installed[modelC] = true
	f.mu.Unlock()
	waitPost(t, f, "download:"+modelA)
	if countPost(f, "download:"+modelC) != 1 || countPost(f, "download:"+modelB) != 0 {
		t.Fatal("FIFO or cancellation failed")
	}
	f.mu.Lock()
	f.installed[modelA] = true
	f.mu.Unlock()
	awaitJob(t, m, "download")
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.queue) != 0 {
		t.Fatal("finished queue retained entries")
	}
}
func TestDownloadQueueSurvivesRestartWithoutResendingCurrentTransfer(t *testing.T) {
	f, m, cfg := fixtureJobs(t)
	f.mu.Lock()
	f.installed[modelC] = false
	delete(f.installed, modelA)
	f.mu.Unlock()
	active := modelJob{ID: strings.Repeat("c", 32), ModelID: modelC, Action: "download", Phase: "sent", State: "downloading", Sent: true, Started: time.Now()}
	queued := modelJob{ID: strings.Repeat("a", 32), ModelID: modelA, Action: "download", Phase: "queued", State: "queued", Started: time.Now()}
	if e := modellane.Save(m.path("download"), active); e != nil {
		t.Fatal(e)
	}
	if e := modellane.Save(filepath.Join(m.dir, "download-queue.json"), []modelJob{queued}); e != nil {
		t.Fatal(e)
	}
	restored, e := newManagedModels(cfg, m.lane, m.dir, m.free)
	if e != nil {
		t.Fatal(e)
	}
	time.Sleep(100 * time.Millisecond)
	if countPost(f, "download") != 0 {
		t.Fatal("restart replayed or overlapped a sent transfer")
	}
	f.mu.Lock()
	f.installed[modelC] = true
	f.mu.Unlock()
	waitPost(t, f, "download:"+modelA)
	if countPost(f, "download:"+modelC) != 0 {
		t.Fatal("sent transfer was replayed")
	}
	f.mu.Lock()
	f.installed[modelA] = true
	f.mu.Unlock()
	awaitJob(t, restored, "download")
}

func TestPromotedNeverSentDownloadResumesOnlyAfterMaintenanceReleases(t *testing.T) {
	f, m, cfg := fixtureJobs(t)
	job := modelJob{ID: strings.Repeat("d", 32), Action: "download", ModelID: modelC, Phase: "queued", State: "queued", Started: time.Now()}
	if e := modellane.Save(m.path("download"), job); e != nil {
		t.Fatal(e)
	}
	marker := filepath.Join(m.lane.Dir, "maintenance.json")
	if e := modellane.Save(marker, map[string]string{"owner": "fixture-maintenance"}); e != nil {
		t.Fatal(e)
	}
	restored, e := newManagedModels(cfg, m.lane, m.dir, m.free)
	if e != nil {
		t.Fatal(e)
	}
	time.Sleep(100 * time.Millisecond)
	if countPost(f, "download") != 0 {
		t.Fatal("unsent queue entry bypassed maintenance")
	}
	if e = os.Remove(marker); e != nil {
		t.Fatal(e)
	}
	waitPost(t, f, "download:"+modelC)
	f.mu.Lock()
	f.installed[modelC] = true
	f.mu.Unlock()
	awaitJob(t, restored, "download")
	if countPost(f, "download") != 1 {
		t.Fatal("promoted entry was not sent exactly once")
	}
}
