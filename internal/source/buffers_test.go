package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHTTPBufferRanges(t *testing.T) {
	const data = "0123456789abcde"
	var mu sync.Mutex
	var requests []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, r.Header.Get("Range"))
		if r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("X-Test") != "yes" {
			t.Error("missing request headers")
		}
		if len(requests) > 1 && r.Header.Get("If-Match") != `"v1"` {
			t.Error("missing source validator")
		}
		w.Header().Set("ETag", `"v1"`)
		http.ServeContent(w, r, "clip.mp4", time.Time{}, strings.NewReader(data))
	}))
	defer s.Close()
	r, err := OpenHTTPBuffered(context.Background(), s.Client(), s.URL, map[string]string{"X-Test": "yes"}, 4, 5)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.Size() != int64(len(data)) {
		t.Fatalf("size %d", r.Size())
	}
	read := func(off int64, length int, want string, wantErr error) {
		t.Helper()
		b := make([]byte, length)
		n, err := r.ReadAt(b, off)
		if !errors.Is(err, wantErr) || string(b[:n]) != want {
			t.Fatalf("offset %d: read %q, %v, want %q, %v", off, b[:n], err, want, wantErr)
		}
	}
	read(0, 4, "0123", nil)
	read(1, 2, "12", nil)
	read(14, 2, "e", io.EOF)
	read(2, 13, data[2:], nil)
	read(0, 15, data, nil)
	read(15, 1, "", io.EOF)
	mu.Lock()
	defer mu.Unlock()
	want := []string{"bytes=0-3", "bytes=14-14", "bytes=4-8", "bytes=9-13"}
	if !slices.Equal(requests, want) {
		t.Fatalf("requests %v, want %v", requests, want)
	}
}

func TestHTTPBufferSmallSourceAndClose(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=0-4095" {
			t.Errorf("unexpected range %s", r.Header.Get("Range"))
		}
		http.ServeContent(w, r, "clip.mp4", time.Time{}, strings.NewReader("abc"))
	}))
	defer s.Close()
	r, err := OpenHTTPBuffered(context.Background(), s.Client(), s.URL, nil, 4096, 1)
	if err != nil {
		t.Fatal(err)
	}
	var b [3]byte
	if n, err := r.ReadAt(b[:], 0); err != nil || n != 3 || string(b[:]) != "abc" {
		t.Fatalf("read %d %q %v", n, b, err)
	}
	r.Close()
	if _, err := r.ReadAt(b[:], 0); !errors.Is(err, os.ErrClosed) {
		t.Errorf("read after close = %v", err)
	}
}

func TestHTTPBufferValidation(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("invalid buffer size sent an HTTP request")
		w.WriteHeader(400)
	}))
	defer s.Close()
	for _, v := range []int64{-1, 0, MaxHTTPBufferSize + 1, math.MaxInt64} {
		for _, lengths := range [][2]int64{{v, 1}, {1, v}} {
			if _, err := OpenHTTPBuffered(context.Background(), s.Client(), s.URL, nil, lengths[0], lengths[1]); err == nil {
				t.Errorf("accepted initial/block %v", lengths)
			}
		}
	}
}

func TestHTTPBufferSourceChange(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=0-3" {
			w.Header().Set("Content-Range", "bytes 0-3/8")
			w.Header().Set("ETag", `"v1"`)
			w.WriteHeader(206)
			io.WriteString(w, "abcd")
			return
		}
		w.Header().Set("Content-Range", "bytes 4-7/8")
		w.Header().Set("ETag", `"v2"`)
		w.WriteHeader(206)
		io.WriteString(w, "WXYZ")
	}))
	defer s.Close()
	r, err := OpenHTTPBuffered(context.Background(), s.Client(), s.URL, nil, 4, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	buf := make([]byte, 8)
	if n, err := r.ReadAt(buf, 0); n != 4 || string(buf[:n]) != "abcd" || err == nil {
		t.Fatalf("mixed source versions %q %v", buf[:n], err)
	}
}

func TestHTTPBufferInitialValidation(t *testing.T) {
	for _, v := range []struct{ cr, body, encoding string }{
		{"bytes 0-3/10", "abc", ""},
		{"bytes 0-3/10", "abcde", ""},
		{"bytes 0-3/10", "abcd", "gzip"},
		{"bytes 0-3/2", "abcd", ""},
		{"bytes 0-1/10", "ab", ""},
		{"bytes 1-4/10", "abcd", ""},
		{"bytes 0-3/10x", "abcd", ""},
		{"bytes 0-3/*", "abcd", ""},
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Range", v.cr)
			if v.encoding != "" {
				w.Header().Set("Content-Encoding", v.encoding)
			}
			w.WriteHeader(206)
			io.WriteString(w, v.body)
		}))
		r, err := OpenHTTPBuffered(context.Background(), s.Client(), s.URL, nil, 4, 4)
		if err == nil {
			r.Close()
			t.Errorf("accepted malformed prefix %+v", v)
		}
		s.Close()
	}
}

func TestHTTPBufferLargeOffsetAndEviction(t *testing.T) {
	const size = int64(math.MaxInt64)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end, err := ParseRange(r.Header.Get("Range"), size)
		if err != nil {
			t.Error(err)
			w.WriteHeader(416)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
		w.WriteHeader(206)
		io.WriteString(w, strings.Repeat("x", int(end-start+1)))
	}))
	defer s.Close()
	r, err := OpenHTTPBuffered(context.Background(), s.Client(), s.URL, nil, 4, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b := make([]byte, 2)
	if n, err := r.ReadAt(b, size-1); err != io.EOF || n != 1 || b[0] != 'x' {
		t.Fatalf("tail %d %v", n, err)
	}
	for i := range 20 {
		if _, err := r.ReadAt(b, 4+int64(i)*8); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.(*Remote).blocks) > 17 {
		t.Error("block cache exceeded prefix plus 16 blocks")
	}
}

func TestHTTPBufferCancellation(t *testing.T) {
	started := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=0-3" {
			w.Header().Set("Content-Range", "bytes 0-3/20")
			w.WriteHeader(206)
			io.WriteString(w, "abcd")
			return
		}
		close(started)
		<-r.Context().Done()
	}))
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, err := OpenHTTPBuffered(ctx, s.Client(), s.URL, nil, 4, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	done := make(chan error, 1)
	go func() {
		_, err := r.ReadAt(make([]byte, 2), 5)
		done <- err
	}()
	select {
	case <-started:
		cancel()
	case <-ctx.Done():
		t.Fatal("second range never started")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("expected cancellation, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled read did not return")
	}
	if _, err := r.ReadAt(make([]byte, 1), 0); !errors.Is(err, context.Canceled) {
		t.Errorf("cached prefix ignored cancellation: %v", err)
	}
}
