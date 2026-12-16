package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type probeRoundTrip func(*http.Request) (*http.Response, error)

func (fn probeRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestProbeTTLAndEviction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls int
		client := &http.Client{Transport: probeRoundTrip(func(r *http.Request) (*http.Response, error) {
			calls++
			h := http.Header{}
			h.Set("ETag", `"v1"`)
			h.Set("Content-Range", "bytes 0-3/8")
			if r.URL.Path == "/short" {
				h.Set("Cache-Control", "max-age=5")
				h.Set("Age", "2")
			}
			return &http.Response{StatusCode: 206, Header: h, ContentLength: 4, Body: io.NopCloser(strings.NewReader("abcd")), Request: r}, nil
		})}
		p := NewProbeCache(time.Minute, 800)
		open := func(path string) Reader {
			t.Helper()
			r, err := p.Open(t.Context(), client, "https://example.org/"+path, 4, 4)
			if err != nil {
				t.Fatal(err)
			}
			if !r.(*Remote).AllowsStorage() {
				t.Fatal("cacheable origin rejected")
			}
			return r
		}
		old := open("one")
		defer old.Close()
		time.Sleep(59 * time.Second)
		open("one").Close()
		if calls != 1 {
			t.Fatal("interval cut short", calls)
		}
		time.Sleep(time.Second)
		open("one").Close()
		if calls != 2 {
			t.Fatal("read extended TTL", calls)
		}
		// Failure on the old generation must leave its replacement intact.
		old.(*Remote).vetoStorage()
		open("one").Close()
		open("two").Close()
		open("one").Close()
		open("three").Close()
		open("one").Close()
		if calls != 4 {
			t.Fatal("incorrect generation or LRU", calls)
		}
		open("two").Close()
		if calls != 5 {
			t.Fatal("did not evict least recently used", calls)
		}
		if s := p.Stats(); s.DataSize > 800 || s.Entries != 2 || s.FetchHit != 4 {
			t.Fatal(s)
		}
		p.ResetStats()
		if s := p.Stats(); s.FetchHit != 0 || s.Reset != 1 || s.Entries != 2 {
			t.Fatal(s)
		}
		open("short").Close()
		time.Sleep(2 * time.Second)
		open("short").Close()
		if calls != 6 {
			t.Fatal("short-lived entry missing before deadline", calls)
		}
		time.Sleep(time.Second)
		open("short").Close()
		if calls != 7 {
			t.Fatal("missed max-age minus Age", calls)
		}
	})
}

func TestProbeCacheLaterStorageVeto(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=0-3" {
			w.Header().Set("Set-Cookie", "private=1")
		}
		w.Header().Set("ETag", `"v1"`)
		http.ServeContent(w, r, "test.mp4", time.Time{}, strings.NewReader("abcdefgh"))
	}))
	defer s.Close()
	p := NewProbeCache(time.Minute, 1024)
	rd, err := p.Open(t.Context(), s.Client(), s.URL, 4, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	if p.Stats().Entries != 1 || !rd.(*Remote).AllowsStorage() {
		t.Fatal("expected initial cache admission")
	}
	if _, err := rd.ReadAt(make([]byte, 4), 4); err != nil {
		t.Fatal(err)
	}
	if p.Stats().Entries != 0 || rd.(*Remote).AllowsStorage() {
		t.Fatal("private payload reused")
	}
}

func TestProbeCacheOpen(t *testing.T) {
	var probes, payloads atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Range") {
		case "bytes=0-3", "bytes=0-4":
			probes.Add(1)
		default:
			payloads.Add(1)
			if r.Header.Get("If-Match") != `"v1"` {
				t.Error("missing validator")
			}
		}
		w.Header().Set("ETag", `"v1"`)
		http.ServeContent(w, r, "test.mp4", time.Time{}, strings.NewReader("abcdefghijklmnop"))
	}))
	defer s.Close()
	p := NewProbeCache(time.Minute, 1<<20)
	open := func(c *http.Client, url string, prefix int64) Reader {
		t.Helper()
		r, err := p.Open(t.Context(), c, url, prefix, 4)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r1 := open(s.Client(), s.URL, 4)
	r2 := open(s.Client(), s.URL, 4)
	if r1 == r2 || r1.Identity() != r2.Identity() || r1.Size() != 16 {
		t.Fatal("reader state or identity")
	}
	r1.Close()
	var buf [8]byte
	if n, err := r2.ReadAt(buf[:], 0); n != 8 || err != nil || string(buf[:]) != "abcdefgh" {
		t.Fatal(n, err, string(buf[:]))
	}
	r2.Close()
	if probes.Load() != 1 || payloads.Load() != 1 {
		t.Fatal("probe not reused", probes.Load(), payloads.Load())
	}
	open(s.Client(), s.URL+"?x=one", 4).Close()
	open(s.Client(), s.URL+"?x=two", 4).Close()
	open(s.Client(), s.URL, 5).Close()
	open(&http.Client{Transport: s.Client().Transport}, s.URL, 4).Close()
	if probes.Load() != 5 {
		t.Fatal("cache crossed key boundaries", probes.Load())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.Open(ctx, s.Client(), s.URL, 4, 4); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled hit", err)
	}
	if _, err := p.Open(t.Context(), s.Client(), s.URL, 4, 0); err == nil {
		t.Fatal("invalid block on cache hit")
	}
}

func TestProbeCacheExclusions(t *testing.T) {
	for _, name := range []string{"no-store", "NO-CACHE", "private", "max-age=0", "unversioned", "weak", "disabled", "underbudget", "failed"} {
		t.Run(name, func(t *testing.T) {
			var count atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := count.Add(1)
				if name == "failed" && n == 1 {
					http.Error(w, "offline", 503)
					return
				}
				if name != "unversioned" {
					w.Header().Set("ETag", `"v1"`)
				}
				if name == "weak" {
					w.Header().Set("ETag", `W/"v1"`)
				}
				if name == "no-store" || name == "NO-CACHE" || name == "private" || name == "max-age=0" {
					w.Header().Add("Cache-Control", "public")
					w.Header().Add("Cache-Control", "must-revalidate, "+name)
				}
				http.ServeContent(w, r, "test.mp4", time.Time{}, strings.NewReader("abcdefgh"))
			}))
			defer s.Close()
			p := NewProbeCache(time.Minute, 1<<20)
			if name == "disabled" {
				p = NewProbeCache(0, 1<<20)
			}
			if name == "underbudget" {
				p = NewProbeCache(time.Minute, 2)
			}
			for i := 0; i < 2; i++ {
				rd, err := p.Open(t.Context(), s.Client(), s.URL, 4, 4)
				if name == "failed" && i == 0 && err != nil {
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				rd.Close()
			}
			if count.Load() != 2 {
				t.Fatal("unexpected reuse", count.Load())
			}
		})
	}
}

func TestProbeCacheChange(t *testing.T) {
	const stamp = "Tue, 15 Dec 2026 15:39:50 GMT"
	for _, mode := range []string{"etag", "removed", "size", "modified", "modified-missing", "precondition"} {
		t.Run(mode, func(t *testing.T) {
			var probes atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				a, b, _ := ParseRange(r.Header.Get("Range"), 12)
				size := 12
				tag, modified := `"v1"`, ""
				if strings.HasPrefix(mode, "modified") {
					tag, modified = "", stamp
				}
				if a == 0 {
					probes.Add(1)
				} else {
					if modified != "" && r.Header.Get("If-Unmodified-Since") != stamp {
						t.Error("missing Last-Modified condition")
					}
					if tag != "" && r.Header.Get("If-Match") != tag {
						t.Error("missing If-Match")
					}
					switch mode {
					case "etag":
						tag = `"changed"`
					case "removed":
						tag = ""
					case "size":
						size++
					case "modified":
						modified = "Tue, 15 Dec 2026 15:40:00 GMT"
					case "modified-missing":
						modified = ""
					case "precondition":
						http.Error(w, "changed", 412)
						return
					}
				}
				if tag != "" {
					w.Header().Set("ETag", tag)
				}
				if modified != "" {
					w.Header().Set("Last-Modified", modified)
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, size))
				w.WriteHeader(206)
				io.WriteString(w, "abcdefghijkl"[a:b+1])
			}))
			defer s.Close()
			p := NewProbeCache(time.Minute, 1<<20)
			open := func() Reader {
				t.Helper()
				rd, err := p.Open(t.Context(), s.Client(), s.URL, 4, 4)
				if err != nil {
					t.Fatal(err)
				}
				return rd
			}
			open().Close()
			rd := open()
			if probes.Load() != 1 {
				t.Fatal("probe not shared")
			}
			if n, err := rd.ReadAt(make([]byte, 3), 5); err == nil || n != 0 {
				t.Fatal("accepted changed source", err, n)
			}
			rd.Close()
			open().Close()
			if probes.Load() != 2 {
				t.Fatal("failed to invalidate stale probe")
			}
		})
	}
}

func TestProbeCacheConcurrent(t *testing.T) {
	var count atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if count.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-r.Context().Done():
			return
		case <-release:
		}
		w.Header().Set("ETag", `"v1"`)
		http.ServeContent(w, r, "test.mp4", time.Time{}, strings.NewReader("abcdefgh"))
	}))
	defer s.Close()
	p := NewProbeCache(time.Minute, 1<<20)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Go(func() {
			r, err := p.Open(t.Context(), s.Client(), s.URL, 4, 4)
			if err != nil {
				t.Error(err)
				return
			}
			defer r.Close()
			var b [4]byte
			if _, err := r.ReadAt(b[:], 0); err != nil || string(b[:]) != "abcd" {
				t.Error(err, string(b[:]))
			}
		})
	}
	<-entered
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	if _, err := p.Open(ctx, s.Client(), s.URL, 4, 4); !errors.Is(err, context.DeadlineExceeded) {
		t.Error("waiter couldn't cancel independently", err)
	}
	close(release)
	wg.Wait()
	if count.Load() != 1 {
		t.Error("concurrent requests repeated probes", count.Load())
	}
}
