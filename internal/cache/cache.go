// Package cache implements a byte-bounded LRU with expiration and counters.
package cache

import (
	"container/list"
	"sync"
	"time"
)

type Stats struct{ StoreOK, StoreBytes, StoreErr, StoreExists, FetchHit, FetchBytes, FetchMiss, Evicted, EvictedBytes, Reset, Entries, DataSize uint64 }
type entry[V any] struct {
	key     string
	value   V
	bytes   int64
	expires time.Time
}
type Cache[V any] struct {
	mu        sync.Mutex
	max, used int64
	items     map[string]*list.Element
	lru       *list.List
	stats     Stats
}

func New[V any](bytes int64) *Cache[V] {
	return &Cache[V]{max: bytes, items: make(map[string]*list.Element), lru: list.New()}
}
func (c *Cache[V]) Get(key string) (V, bool) {
	return c.GetSliding(key, 0)
}

// GetSliding resets an expiring entry's idle timer on a hit. A nonpositive
// idleTTL leaves the original expiration unchanged.
func (c *Cache[V]) GetSliding(key string, idleTTL time.Duration) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.items[key]; e != nil {
		v := e.Value.(entry[V])
		now := time.Now()
		if v.expires.IsZero() || now.Before(v.expires) {
			if idleTTL > 0 && !v.expires.IsZero() {
				v.expires = now.Add(idleTTL)
				e.Value = v
			}
			c.lru.MoveToFront(e)
			c.stats.FetchHit++
			c.stats.FetchBytes += uint64(v.bytes)
			return v.value, true
		}
		c.remove(e)
	}
	c.stats.FetchMiss++
	var z V
	return z, false
}
func (c *Cache[V]) Put(key string, value V, size int64, ttl time.Duration) {
	c.PutLazy(key, size, ttl, func() V { return value })
}

// PutLazy constructs an expensive snapshot only if it fits. The byte limit is
// immutable, so preparation can run outside the lock without blocking readers.
func (c *Cache[V]) PutLazy(key string, size int64, ttl time.Duration, create func() V) {
	if size < 0 || size > c.max {
		c.mu.Lock()
		c.stats.StoreErr++
		c.mu.Unlock()
		return
	}
	value := create()
	c.mu.Lock()
	defer c.mu.Unlock()
	if old := c.items[key]; old != nil {
		c.remove(old)
		c.stats.StoreExists++
	}
	for c.used > c.max-size && c.lru.Len() > 0 {
		c.remove(c.lru.Back())
	}
	v := entry[V]{key: key, value: value, bytes: size}
	if ttl > 0 {
		v.expires = time.Now().Add(ttl)
	}
	c.items[key] = c.lru.PushFront(v)
	c.used += size
	c.stats.StoreOK++
	c.stats.StoreBytes += uint64(size)
}
func (c *Cache[V]) remove(e *list.Element) {
	v := e.Value.(entry[V])
	delete(c.items, v.key)
	c.used -= v.bytes
	c.lru.Remove(e)
	c.stats.Evicted++
	c.stats.EvictedBytes += uint64(v.bytes)
}
func (c *Cache[V]) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.stats
	s.Entries = uint64(len(c.items))
	s.DataSize = uint64(c.used)
	return s
}
func (c *Cache[V]) ResetStats() {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.stats.Reset + 1
	c.stats = Stats{Reset: n}
}

// Flight coalesces concurrent loads without retaining failed results.
type Flight[V any] struct {
	mu   sync.Mutex
	jobs map[string]*call[V]
}
type call[V any] struct {
	done chan struct{}
	v    V
	err  error
}

func (f *Flight[V]) Do(key string, fn func() (V, error)) (V, error) {
	f.mu.Lock()
	if f.jobs == nil {
		f.jobs = map[string]*call[V]{}
	}
	if c := f.jobs[key]; c != nil {
		f.mu.Unlock()
		<-c.done
		return c.v, c.err
	}
	c := &call[V]{done: make(chan struct{})}
	f.jobs[key] = c
	f.mu.Unlock()
	func() {
		defer func() { f.mu.Lock(); delete(f.jobs, key); close(c.done); f.mu.Unlock() }()
		c.v, c.err = fn()
	}()
	return c.v, c.err
}
