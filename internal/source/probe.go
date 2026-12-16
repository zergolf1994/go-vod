package source

import (
	"context"
	"crypto/sha256"
	"fmt"
	"go-vod/internal/cache"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ProbeCache retains only the first validated HTTP range for a fixed time.
// Each caller owns its Remote, cancellation and subsequent payload blocks.
type ProbeCache struct {
	ttl     time.Duration
	entries *cache.Cache[*probe]
	mu      sync.Mutex
	loading map[string]chan struct{}
}

type probe struct {
	client         *http.Client
	prefix         []byte
	size           int64
	etag, modified string
}

func NewProbeCache(ttl time.Duration, maxBytes int64) *ProbeCache {
	if maxBytes <= 0 {
		ttl = 0
	}
	return &ProbeCache{ttl: ttl, entries: cache.New[*probe](maxBytes), loading: make(map[string]chan struct{})}
}

func (p *ProbeCache) Stats() cache.Stats { return p.entries.Stats() }
func (p *ProbeCache) ResetStats()        { p.entries.ResetStats() }

// Open is restricted to headerless static media. The key includes the exact
// URL (including query), the client identity and the requested prefix size.
// No cookie jar, redirect or origin requiring revalidation can seed a hit.
func (p *ProbeCache) Open(ctx context.Context, client *http.Client, raw string, initial, block int64) (Reader, error) {
	if p == nil || p.ttl <= 0 || client == nil || client.Jar != nil || ctx == nil || initial < 1 || initial > MaxHTTPBufferSize || block < 1 || block > MaxHTTPBufferSize {
		return OpenHTTPBuffered(ctx, client, raw, nil, initial, block)
	}
	key := fmt.Sprintf("%p:%d:%x", client, initial, sha256.Sum256([]byte(raw)))
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p.mu.Lock()
		if done := p.loading[key]; done != nil {
			p.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-done:
				continue
			}
		}
		if v, ok := p.entries.Get(key); ok {
			p.mu.Unlock()
			ctx, cancel := context.WithCancel(ctx)
			return &Remote{ctx: ctx, cancel: cancel, client: v.client, url: raw,
				size: v.size, etag: v.etag, modified: v.modified, blockSize: block,
				prefix: int64(len(v.prefix)), blocks: map[int64][]byte{0: v.prefix},
				invalidateProbe: func() { cache.DeleteIf(p.entries, key, v) },
			}, nil
		}
		done := make(chan struct{})
		p.loading[key] = done
		p.mu.Unlock()
		defer func() {
			p.mu.Lock()
			delete(p.loading, key)
			close(done)
			p.mu.Unlock()
		}()
		rd, err := OpenHTTPBuffered(ctx, client, raw, nil, initial, block)
		if err != nil {
			return nil, err
		}
		r := rd.(*Remote)
		ttl := p.ttl
		if !r.freshUntil.IsZero() {
			ttl = min(ttl, time.Until(r.freshUntil))
		}
		if ttl > 0 && r.AllowsStorage() {
			v := &probe{client: client, prefix: r.blocks[0], size: r.size, etag: r.etag, modified: r.modified}
			size := int64(256 + len(key) + len(v.prefix) + len(v.etag) + len(v.modified))
			p.entries.Put(key, v, size, ttl)
			r.invalidateProbe = func() { cache.DeleteIf(p.entries, key, v) }
		}
		return rd, nil
	}
}

// AllowsStorage additionally checks the origin's caching policy. It can
// change to false when any later range rejects reuse.
func (r *Remote) AllowsStorage() bool { return r.Cacheable() && !r.storageVeto.Load() }

func (r *Remote) vetoStorage() {
	if !r.storageVeto.Swap(true) && r.invalidateProbe != nil {
		r.invalidateProbe()
	}
}

// Honor origin freshness limits even when the configured probe TTL is longer.
func probePolicy(h http.Header) (time.Time, bool) {
	if len(h.Values("Set-Cookie")) != 0 || h.Get("Vary") == "*" || strings.EqualFold(h.Get("Pragma"), "no-cache") {
		return time.Time{}, false
	}
	var until time.Time
	for _, field := range h.Values("Cache-Control") {
		for directive := range strings.SplitSeq(field, ",") {
			name, value, _ := strings.Cut(directive, "=")
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "no-cache", "no-store", "private":
				return time.Time{}, false
			case "max-age", "s-maxage":
				n, err := strconv.ParseInt(strings.Trim(strings.TrimSpace(value), "\""), 10, 32)
				if err != nil || n <= 0 {
					return time.Time{}, false
				}
				if age := h.Get("Age"); age != "" {
					seconds, err := strconv.ParseInt(age, 10, 32)
					if err != nil || seconds < 0 || seconds >= n {
						return time.Time{}, false
					}
					n -= seconds
				}
				expires := time.Now().Add(time.Duration(n) * time.Second)
				if until.IsZero() || expires.Before(until) {
					until = expires
				}
			}
		}
	}
	if expires := h.Get("Expires"); expires != "" && until.IsZero() {
		stamp, err := http.ParseTime(expires)
		if err != nil || !stamp.After(time.Now()) {
			return time.Time{}, false
		}
		until = stamp
	}
	return until, true
}
