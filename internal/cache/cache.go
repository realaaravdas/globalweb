// Package cache implements a size-bounded LRU cache with per-entry TTL and
// request coalescing (single-flight), so concurrent misses for the same key
// trigger at most one upstream fetch.
package cache

import (
	"container/list"
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// ErrNotFound is returned by Do when the fetch function fails with a
// non-cacheable error (the failure is not memoised).
var ErrNotFound = errors.New("cache: not found")

// ErrCanceled is returned when the fetcher's context was cancelled; the
// cancellation is not shared with other waiters.
var ErrCanceled = errors.New("cache: fetch canceled")

type entry struct {
	key       string
	value     []byte
	size      int64
	expiresAt time.Time
}

type flight struct {
	done  chan struct{}
	value []byte
	err   error
}

// Cache is a concurrent LRU+TTL cache of byte slices.
type Cache struct {
	mu       sync.Mutex
	maxBytes int64
	used     int64
	order    *list.List // front = most recent
	items    map[string]*list.Element
	flights  map[string]*flight
	hits     atomic.Int64
	misses   atomic.Int64
	loads    atomic.Int64
	now      func() time.Time
	dirty    atomic.Bool
}

// New creates a Cache holding at most maxBytes of payload.
func New(maxBytes int64) *Cache {
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	return &Cache{
		maxBytes: maxBytes,
		order:    list.New(),
		items:    make(map[string]*list.Element),
		flights:  make(map[string]*flight),
		now:      time.Now,
	}
}

// Stats is a snapshot of cache counters.
type Stats struct {
	Entries int64 `json:"entries"`
	Bytes   int64 `json:"bytes"`
	MaxMB   int64 `json:"maxMb"`
	Hits    int64 `json:"hits"`
	Misses  int64 `json:"misses"`
	Loads   int64 `json:"loads"`
}

// Stats returns the current counters.
func (c *Cache) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Stats{
		Entries: int64(len(c.items)),
		Bytes:   c.used,
		MaxMB:   c.maxBytes >> 20,
		Hits:    c.hits.Load(),
		Misses:  c.misses.Load(),
		Loads:   c.loads.Load(),
	}
}

// Get returns the value for key if present and fresh.
func (c *Cache) Get(key string) ([]byte, bool) {
	c.mu.Lock()
	el, ok := c.items[key]
	if !ok {
		c.mu.Unlock()
		c.misses.Add(1)
		return nil, false
	}
	e := el.Value.(*entry)
	if !c.now().Before(e.expiresAt) {
		c.removeLocked(el)
		c.mu.Unlock()
		c.misses.Add(1)
		return nil, false
	}
	c.order.MoveToFront(el)
	val := e.value
	c.mu.Unlock()
	c.hits.Add(1)
	return val, true
}

// Set stores value under key with the default TTL.
func (c *Cache) Set(key string, value []byte, ttl time.Duration) {
	c.dirty.Store(true)
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.removeLocked(el)
	}
	size := int64(len(value)) + int64(len(key)) + 64
	if size > c.maxBytes {
		return // single value larger than the whole budget: do not cache
	}
	for c.used+size > c.maxBytes {
		if last := c.order.Back(); last != nil {
			c.removeLocked(last)
		} else {
			break
		}
	}
	e := &entry{key: key, value: value, size: size, expiresAt: c.now().Add(ttl)}
	c.items[key] = c.order.PushFront(e)
	c.used += size
}

// Delete removes key from the cache.
func (c *Cache) Delete(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.removeLocked(el)
	}
}

// Flush empties the cache.
func (c *Cache) Flush() {
	c.dirty.Store(true)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.order.Init()
	c.items = make(map[string]*list.Element)
	c.used = 0
}

func (c *Cache) removeLocked(el *list.Element) {
	e := el.Value.(*entry)
	c.order.Remove(el)
	delete(c.items, e.key)
	c.used -= e.size
}

// Do returns the cached value for key or calls fetch exactly once across all
// concurrent callers. The third return value reports whether the value came
// from the cache. Errors from fetch are never cached.
//
// If the owning fetch is cancelled, co-waiters whose own contexts are still
// alive transparently retry and become the new owner, so one client going
// away never fails unrelated requests.
func (c *Cache) Do(ctx context.Context, key string, ttl time.Duration, fetch func() ([]byte, error)) ([]byte, error, bool) {
	if v, ok := c.Get(key); ok {
		return v, nil, true
	}
	c.mu.Lock()
	if f, ok := c.flights[key]; ok {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err(), false
		case <-f.done:
		}
		if f.err != nil && errors.Is(f.err, ErrCanceled) && ctx.Err() == nil {
			return c.Do(ctx, key, ttl, fetch)
		}
		return f.value, f.err, false
	}
	f := &flight{done: make(chan struct{})}
	c.flights[key] = f
	c.loads.Add(1)
	c.mu.Unlock()

	v, err := fetch()
	if err != nil && ctx.Err() != nil {
		err = ErrCanceled
	}
	if err == nil {
		c.Set(key, v, ttl)
	}
	f.value, f.err = v, err
	close(f.done)

	c.mu.Lock()
	delete(c.flights, key)
	c.mu.Unlock()
	return v, err, false
}
