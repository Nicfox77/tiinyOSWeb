package webui

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type cacheSource struct {
	calls atomic.Int32
	fail  atomic.Bool
}

func (*cacheSource) Describe() string { return "fixture" }
func (p *cacheSource) Snapshot(context.Context) (Snapshot, error) {
	p.calls.Add(1)
	time.Sleep(5 * time.Millisecond)
	if p.fail.Load() {
		return Snapshot{}, errors.New("offline")
	}
	return Snapshot{Source: "live"}, nil
}
func TestSnapshotCoalescesAndNeverHidesFailureAfterInvalidation(t *testing.T) {
	source := &cacheSource{}
	cache := &snapshotCache{source: source, ttl: time.Hour}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, e := cache.Snapshot(context.Background()); e != nil {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	if source.calls.Load() != 1 {
		t.Fatal("concurrent navigation duplicated reads")
	}
	cache.invalidate()
	source.fail.Store(true)
	if _, e := cache.Snapshot(context.Background()); e == nil {
		t.Fatal("cached healthy state hid a current failure")
	}
	if _, e := cache.Snapshot(context.Background()); e == nil || source.calls.Load() != 3 {
		t.Fatal("failure was cached")
	}
}
