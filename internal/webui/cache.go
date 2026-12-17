package webui

import (
	"context"
	"sync"
	"time"
)

// snapshotCache coalesces concurrent page reads. Cached data expires quickly;
// failures never fall back to an old healthy snapshot.
type snapshotCache struct {
	source     Provider
	ttl        time.Duration
	mu         sync.Mutex
	value      Snapshot
	expires    time.Time
	loading    chan struct{}
	generation uint64
}

func (c *snapshotCache) Describe() string { return c.source.Describe() }
func (c *snapshotCache) Snapshot(ctx context.Context) (Snapshot, error) {
	for {
		c.mu.Lock()
		if time.Now().Before(c.expires) {
			value := c.value
			c.mu.Unlock()
			return value, nil
		}
		if wait := c.loading; wait != nil {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return Snapshot{}, ctx.Err()
			case <-wait:
				continue
			}
		}
		generation := c.generation
		wait := make(chan struct{})
		c.loading = wait
		c.mu.Unlock()
		value, err := c.source.Snapshot(ctx)
		c.mu.Lock()
		if err == nil && generation == c.generation {
			c.value = value
			c.expires = time.Now().Add(c.ttl)
		}
		c.loading = nil
		close(wait)
		c.mu.Unlock()
		return value, err
	}
}
func (c *snapshotCache) invalidate() {
	c.mu.Lock()
	c.expires = time.Time{}
	c.generation++
	c.mu.Unlock()
}
