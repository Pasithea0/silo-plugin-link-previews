package tmdb

import (
	"sync"
	"time"
)

// cache is a size-bounded TTL map. Previews are read by chat clients that
// refetch whenever a message is re-rendered, so the same handful of titles is
// asked for repeatedly; answering from memory keeps both the provider's rate
// limit and this server's egress out of the picture. It also bounds what a
// public route can cost: a stranger enumerating IDs pays for one upstream
// lookup per distinct ID, not per request.
type cache struct {
	mu      sync.Mutex
	entries map[string]cacheEntry
	max     int
	ttl     time.Duration
	now     func() time.Time
}

type cacheEntry struct {
	value   any
	expires time.Time
}

func newCache(max int, ttl time.Duration, now func() time.Time) *cache {
	if max <= 0 {
		max = 1024
	}
	return &cache{
		entries: make(map[string]cacheEntry),
		max:     max,
		ttl:     ttl,
		now:     now,
	}
}

func (c *cache) get(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !entry.expires.IsZero() && c.now().After(entry.expires) {
		delete(c.entries, key)
		return nil, false
	}
	return entry.value, true
}

func (c *cache) set(key string, value any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= c.max {
		c.evictLocked()
	}
	entry := cacheEntry{value: value}
	if c.ttl > 0 {
		entry.expires = c.now().Add(c.ttl)
	}
	c.entries[key] = entry
}

// evictLocked drops expired entries first and, when the map is still full,
// the soonest to expire. Anything left is bounded by the caller's use of set.
func (c *cache) evictLocked() {
	now := c.now()
	var soonestKey string
	var soonest time.Time
	for key, entry := range c.entries {
		if !entry.expires.IsZero() && now.After(entry.expires) {
			delete(c.entries, key)
			continue
		}
		if soonestKey == "" || entry.expires.Before(soonest) {
			soonestKey, soonest = key, entry.expires
		}
	}
	if len(c.entries) >= c.max && soonestKey != "" {
		delete(c.entries, soonestKey)
	}
}

func (c *cache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = make(map[string]cacheEntry)
}

func (c *cache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}
