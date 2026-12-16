package source

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestSegmentSpan(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789"), 100000)
	var hits atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		idx := hits.Add(1)
		if idx == 2 && r.Header.Get("Range") != "bytes=123456-623455" {
			t.Error(r.Header.Get("Range"))
		}
		w.Header().Set("ETag", `"test"`)
		http.ServeContent(w, r, "f.mp4", time.Time{}, bytes.NewReader(data))
	}))
	defer s.Close()
	rd, err := OpenHTTPBuffered(t.Context(), s.Client(), s.URL, nil, 4096, 256<<10)
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	if err := rd.(*Remote).Prefetch(123456, 500000); err != nil {
		t.Fatal(err)
	}
	for off := 123456; off < 623456; off += 4000 {
		buf := make([]byte, 4000)
		if _, err := rd.ReadAt(buf, int64(off)); err != nil || !bytes.Equal(buf, data[off:off+4000]) {
			t.Fatal(off, err)
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("requests %d", hits.Load())
	}
}
