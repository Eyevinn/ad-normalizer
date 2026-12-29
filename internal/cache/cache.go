// Package cache keeps the results of lookups in memory for a limited time.
package cache

import (
	"errors"
	"maps"
	"strings"
	"sync"
	"time"
)

// maxEntries bounds the memory of a cache. Keys can come from outside, such as
// the media URLs in an ad response. Lookups that do not fit are not kept.
const maxEntries = 10_000

// sweepInterval is the least time between two searches for expired entries.
const sweepInterval = time.Second

var errAborted = errors.New("lookup did not finish")

// Cache keeps lookup results for a fixed time. Simultaneous lookups of the
// same key share one load.
type Cache[V any] struct {
	ttl        time.Duration
	maxEntries int

	mu        sync.Mutex
	entries   map[string]entry[V]
	loading   map[string]*lookup[V]
	nextSweep time.Time
}

type entry[V any] struct {
	value   V
	expires time.Time
}

type lookup[V any] struct {
	done  chan struct{}
	value V
	err   error
}

// New returns a cache that keeps results for ttl.
func New[V any](ttl time.Duration) *Cache[V] {
	return &Cache[V]{
		ttl:        ttl,
		maxEntries: maxEntries,
		entries:    make(map[string]entry[V]),
		loading:    make(map[string]*lookup[V]),
	}
}

// Get returns the kept result for key, or the result of load. The result is
// kept if load reports keep and no error. Its age counts from the start of the
// load, so a kept result is never more than the ttl behind its source.
func (c *Cache[V]) Get(key string, load func() (value V, keep bool, err error)) (V, error) {
	start := time.Now()
	c.mu.Lock()
	if e, ok := c.entries[key]; ok && start.Before(e.expires) {
		c.mu.Unlock()
		return e.value, nil
	}
	if l, ok := c.loading[key]; ok {
		c.mu.Unlock()
		<-l.done
		return l.value, l.err
	}
	// If load panics, the callers that wait get errAborted.
	l := &lookup[V]{done: make(chan struct{}), err: errAborted}
	c.loading[key] = l
	c.mu.Unlock()

	keep := false
	defer func() {
		c.mu.Lock()
		// After a Forget, this load may be older than what was written.
		if c.loading[key] == l {
			delete(c.loading, key)
			if keep && l.err == nil {
				c.keep(key, l.value, start.Add(c.ttl))
			}
		}
		c.mu.Unlock()
		close(l.done)
	}()
	l.value, keep, l.err = load()
	return l.value, l.err
}

// Forget drops the result for key, and keeps a load that is under way from
// being kept or shared with later callers. Call it after writing to the source.
func (c *Cache[V]) Forget(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, key)
	delete(c.loading, key)
}

// keep stores a result if there is room. Expired entries are only removed when
// their room is needed. The key is copied, because it can be a part of a whole
// ad response that would otherwise stay in memory with it. c.mu must be held.
func (c *Cache[V]) keep(key string, value V, expires time.Time) {
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.maxEntries {
		now := time.Now()
		if now.Before(c.nextSweep) {
			return
		}
		c.nextSweep = now.Add(sweepInterval)
		maps.DeleteFunc(c.entries, func(_ string, e entry[V]) bool { return !now.Before(e.expires) })
		if len(c.entries) >= c.maxEntries {
			return
		}
	}
	c.entries[strings.Clone(key)] = entry[V]{value: value, expires: expires}
}
