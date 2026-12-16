package handlers

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"go-vod/internal/config"
	"go-vod/internal/services"
)

func TestOutputPoolServeContent(t *testing.T) {
	c := config.Defaults()
	w := httptest.NewRecorder()
	if p := newOutputPool(c); p != nil || p.wrap(w) != w {
		t.Fatal("disabled pool changed writer")
	}
	c.OutputBufferPool = config.OutputBufferPool{Size: 3, Count: 1}
	p := newOutputPool(c)
	if p == nil || p.allocated != 0 {
		t.Fatal("pool must allocate lazily")
	}
	for _, method := range []string{"HEAD", "GET", "GET"} {
		rec := httptest.NewRecorder()
		counter := &countedResponse{ResponseWriter: rec}
		req := httptest.NewRequest(method, "/mp4/movie.mp4", nil)
		req.Header.Set("Range", "bytes=2-9")
		http.ServeContent(p.wrap(counter), req, "movie.mp4", time.Time{}, strings.NewReader("abcdefghijklmn"))
		if rec.Code != 206 || rec.Header().Get("Content-Range") != "bytes 2-9/14" {
			t.Fatal(rec.Code, rec.Header())
		}
		if method == "HEAD" {
			if p.allocated != 0 || counter.n != 0 {
				t.Fatal("HEAD allocated a response buffer")
			}
			continue
		}
		if rec.Body.String() != "cdefghij" || counter.n != 8 || p.allocated != 1 || len(p.idle) != 1 {
			t.Fatal(rec.Body, counter.n, p.allocated, len(p.idle))
		}
	}
}

type stoppedOutputWriter struct{ http.ResponseWriter }

func (stoppedOutputWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestOutputPoolSaturatedAndWriteFailure(t *testing.T) {
	c := config.Defaults()
	c.OutputBufferPool = config.OutputBufferPool{Size: 7, Count: 1}
	p := newOutputPool(c)
	b := p.take()
	if len(b) != 7 || p.take() != nil {
		t.Fatal("more buffers than limit")
	}
	rec := httptest.NewRecorder()
	if n, err := p.wrap(rec).(io.ReaderFrom).ReadFrom(strings.NewReader("saturated")); err != nil || n != 9 || rec.Body.String() != "saturated" || p.allocated != 1 {
		t.Fatal("expected unpooled fallback", n, err, rec.Body)
	}
	p.put(b)
	writer := p.wrap(stoppedOutputWriter{rec}).(io.ReaderFrom)
	if n, err := writer.ReadFrom(strings.NewReader("write fails")); n != 0 || !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(n, err)
	}
	if len(p.idle) != 1 || &p.idle[0][0] != &b[0] {
		t.Fatal("buffer not returned after failed write")
	}
}

func TestOutputPoolConcurrent(t *testing.T) {
	c := config.Defaults()
	c.OutputBufferPool = config.OutputBufferPool{Size: 256, Count: 3}
	pool := newOutputPool(c)
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			data := strings.Repeat(string(rune('a'+i)), 10000+i)
			w := httptest.NewRecorder()
			if n, err := pool.wrap(w).(io.ReaderFrom).ReadFrom(strings.NewReader(data)); err != nil || n != int64(len(data)) || data != w.Body.String() {
				t.Errorf("corrupt transfer %d: %d, %v", i, n, err)
			}
		})
	}
	wg.Wait()
	if pool.allocated > 3 || len(pool.idle) != pool.allocated {
		t.Fatal(pool.allocated, len(pool.idle))
	}
}

func TestOutputPoolLocalMedia(t *testing.T) {
	c := config.Defaults()
	c.MediaRoot = fixture(t)
	c.OpenFileWorkers = 1
	c.OutputBufferPool = config.OutputBufferPool{Size: 1024, Count: 1}
	e, err := services.New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, nil, "test")
	for _, path := range []string{"/mp4/av.mp4", "/hls/av.mp4/seg-1-v1-a1.ts"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Range", "bytes=7-3025")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != 206 || w.Body.Len() != 3019 || s.outputPool == nil || s.outputPool.allocated != 1 || len(s.outputPool.idle) != 1 {
			t.Fatalf("%s returned status=%d length=%d, expected a pooled partial response", path, w.Code, w.Body.Len())
		}
	}
}
