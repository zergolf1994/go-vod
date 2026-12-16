package source

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestLargeRemoteReadAt(t *testing.T) {
	data := make([]byte, (7<<20)+127)
	for i := range data {
		data[i] = byte(i*7 + i/391)
	}
	var calls, inflight, peak atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		start, end, err := ParseRange(r.Header.Get("Range"), int64(len(data)))
		if err != nil || end-start+1 > 1<<20 {
			t.Error("invalid request", r.Header.Get("Range"))
			http.Error(w, "bad", 416)
			return
		}
		if start != 0 && r.Header.Get("If-Match") != `"v1"` {
			t.Error("validator missing")
		}
		curr := inflight.Add(1)
		defer inflight.Add(-1)
		for old := peak.Load(); curr > old && !peak.CompareAndSwap(old, curr); old = peak.Load() {
		}
		if end-start+1 >= 1<<20 {
			time.Sleep(20 * time.Millisecond)
		}
		w.Header().Set("ETag", `"v1"`)
		http.ServeContent(w, r, "test.mp4", time.Time{}, bytes.NewReader(data))
	}))
	defer s.Close()
	rd, err := OpenHTTPBuffered(t.Context(), s.Client(), s.URL, nil, 4096, 256<<10)
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	const pos = 15013
	if _, err := rd.ReadAt(make([]byte, 8), pos); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(data)-pos-8)
	if n, err := rd.ReadAt(buf, pos+8); err != nil || n != len(buf) || !bytes.Equal(buf, data[pos+8:]) {
		t.Fatal("bad large read", n, err)
	}
	if calls.Load() > 10 || peak.Load() < 2 || peak.Load() > 4 {
		t.Fatal("range count/peak", calls.Load(), peak.Load())
	}
	rd.Close()
	if _, err := rd.ReadAt(buf, 4096); !errors.Is(err, os.ErrClosed) {
		t.Fatal(err)
	}
}

func TestLargeRemoteReadRejectsVersionChange(t *testing.T) {
	const size = 5 << 20
	for _, version := range []string{`"changed"`, ""} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start, end, _ := ParseRange(r.Header.Get("Range"), size)
			if start == 0 {
				w.Header().Set("ETag", `"v1"`)
			} else if version != "" {
				w.Header().Set("ETag", version)
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
			w.WriteHeader(206)
			w.Write(make([]byte, end-start+1))
		}))
		rd, err := OpenHTTPBuffered(t.Context(), s.Client(), s.URL, nil, 4096, 256<<10)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := rd.ReadAt(make([]byte, 3<<20), 4096); n != 0 || err == nil {
			t.Error("accepted changed version", version, n, err)
		}
		rd.Close()
		s.Close()
	}
}

func TestLargeRemoteLastModified(t *testing.T) {
	const modified = "Tue, 15 Dec 2026 15:39:50 GMT"
	data := bytes.Repeat([]byte("range"), 660000)
	for _, mode := range []string{"normal", "limited", "changed", "missing"} {
		t.Run(mode, func(t *testing.T) {
			var large, small atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				a, b, err := ParseRange(r.Header.Get("Range"), int64(len(data)))
				if err != nil {
					t.Error(err)
					http.Error(w, "bad", 416)
					return
				}
				stamp := modified
				if a != 0 {
					if r.Header.Get("If-Unmodified-Since") != modified {
						t.Error("missing modification check")
					}
					if b-a+1 > 256<<10 {
						large.Add(1)
						if mode == "limited" {
							http.Error(w, "limit", 416)
							return
						}
					} else {
						small.Add(1)
					}
					if mode == "changed" {
						stamp = "Tue, 15 Dec 2026 15:39:51 GMT"
					}
					if mode == "missing" {
						stamp = ""
					}
				}
				if stamp != "" {
					w.Header().Set("Last-Modified", stamp)
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, len(data)))
				w.WriteHeader(206)
				w.Write(data[a : b+1])
			}))
			defer s.Close()
			rd, err := OpenHTTPBuffered(t.Context(), s.Client(), s.URL, nil, 4096, 256<<10)
			if err != nil {
				t.Fatal(err)
			}
			defer rd.Close()
			buf := make([]byte, 3<<20)
			n, err := rd.ReadAt(buf, 4096)
			if large.Load() == 0 {
				t.Fatal("large ranges not used")
			}
			if mode == "missing" || mode == "changed" {
				if err == nil || n != 0 || small.Load() != 0 {
					t.Error("invalid Last-Modified accepted or retried", n, err)
				}
				return
			}
			if n != len(buf) || err != nil || !bytes.Equal(buf, data[4096:4096+len(buf)]) {
				t.Fatal(n, err)
			}
			if (small.Load() > 0) != (mode == "limited") {
				t.Fatal("unexpected serial fallback", small.Load())
			}
		})
	}
}

func TestLargeReadCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var started atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=0-4095" {
			w.Header().Set("ETag", `"v1"`)
			w.Header().Set("Content-Range", "bytes 0-4095/9999999")
			w.WriteHeader(206)
			w.Write(make([]byte, 4096))
			return
		}
		if started.Add(1) == 3 {
			cancel()
		}
		<-r.Context().Done()
	}))
	defer s.Close()
	rd, err := OpenHTTPBuffered(ctx, s.Client(), s.URL, nil, 4096, 256<<10)
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	if n, err := rd.ReadAt(make([]byte, 4<<20), 4096); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatal(n, err)
	}
}
