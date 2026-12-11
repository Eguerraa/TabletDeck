package hub

import (
	"context"
	"strings"
	"sync"
	"time"
)

// bgCache holds strings that are slow to get (app icons, cover pictures) and fetches them in
// the background. get never waits: it returns what's there, or "" and starts one fetch for the
// key if none is running, so the tablet's next poll picks up the result. A failed fetch is
// remembered for failFor, so a failing lookup isn't retried on every poll (#26).
type bgCache struct {
	timeout time.Duration // how long one fetch may take
	failFor time.Duration // how long a failure is remembered
	max     int           // entries kept; the oldest goes first

	mu      sync.Mutex
	entries map[string]*bgEntry
	wg      sync.WaitGroup // running fetches, for tests
}

type bgEntry struct {
	val     string // "" after a failure
	at      time.Time
	pending bool
}

// get returns the cached value for key, starting fetch in the background when there is no
// value and no fetch is running (or the last one failed more than failFor ago).
func (c *bgCache) get(key string, fetch func(ctx context.Context) string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.timeout == 0 {
		c.timeout, c.failFor, c.max = 5*time.Second, 5*time.Minute, 64
	}
	if e, ok := c.entries[key]; ok && (e.pending || e.val != "" || time.Since(e.at) < c.failFor) {
		return e.val
	}
	if c.entries == nil {
		c.entries = map[string]*bgEntry{}
	}
	if len(c.entries) >= c.max {
		c.dropOldest()
	}
	e := &bgEntry{pending: true, at: time.Now()}
	c.entries[key] = e
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
		v := fetch(ctx)
		cancel()
		c.mu.Lock()
		e.val, e.at, e.pending = v, time.Now(), false
		c.mu.Unlock()
	}()
	return ""
}

// dropOldest removes the oldest finished entry. Call with c.mu held.
func (c *bgCache) dropOldest() {
	oldest := ""
	for k, e := range c.entries {
		if !e.pending && (oldest == "" || e.at.Before(c.entries[oldest].at)) {
			oldest = k
		}
	}
	if oldest != "" {
		delete(c.entries, oldest)
	}
}

// removePrefix forgets every key that starts with prefix. A fetch still running keeps its
// entry object, but the entry is no longer in the map, so its result is dropped.
func (c *bgCache) removePrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if strings.HasPrefix(k, prefix) {
			delete(c.entries, k)
		}
	}
}

// wait blocks until the fetches running now have finished. Tests use it.
func (c *bgCache) wait() { c.wg.Wait() }
