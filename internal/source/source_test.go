package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalChangeDuringRead(t *testing.T) {
	name := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(name, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := OpenLocal(name)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err = r.ReadAt(make([]byte, 2), 0); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(time.Minute)
	if err = os.Chtimes(name, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if _, err = r.ReadAt(make([]byte, 2), 0); !errors.Is(err, ErrChanged) {
		t.Fatalf("changed source: %v", err)
	}
}

func TestRemoteRangesAndValidator(t *testing.T) {
	data := strings.Repeat("0123456789", 100000)
	var requested int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested++
		a, b, e := ParseRange(r.Header.Get("Range"), int64(len(data)))
		if e != nil {
			http.Error(w, "bad range", 416)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, len(data)))
		w.Header().Set("ETag", `"v1"`)
		w.WriteHeader(206)
		io.WriteString(w, data[a:b+1])
	}))
	defer server.Close()
	r, e := OpenHTTP(context.Background(), server.Client(), server.URL, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	b := make([]byte, 30)
	if n, e := r.ReadAt(b, 262140); e != nil || n != len(b) || string(b) != data[262140:262170] {
		t.Fatalf("read %d %q %v", n, b, e)
	}
	if _, e = r.ReadAt(b, 262140); e != nil {
		t.Fatal(e)
	}
	if requested != 3 {
		t.Fatalf("expected probe plus two cached blocks, got %d", requested)
	}
}
func TestOriginIgnoresRange(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "all") }))
	defer s.Close()
	if _, e := OpenHTTP(context.Background(), s.Client(), s.URL, nil); e == nil {
		t.Fatal("accepted full download instead of range")
	}
}
func TestRootTraversal(t *testing.T) {
	root := t.TempDir()
	if e := os.WriteFile(filepath.Join(root, "a.mp4"), []byte("x"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := WithinRoot(root, "a.mp4"); e != nil {
		t.Fatal(e)
	}
	if _, e := WithinRoot(root, "../outside"); e == nil {
		t.Fatal("path escaped root")
	}
}
func TestRanges(t *testing.T) {
	for _, v := range []struct {
		s    string
		a, b int64
	}{{"bytes=0-9", 0, 9}, {"bytes=90-", 90, 99}, {"bytes=-10", 90, 99}, {"bytes=0-1000", 0, 99}} {
		a, b, e := ParseRange(v.s, 100)
		if e != nil || a != v.a || b != v.b {
			t.Fatalf("%s -> %d %d %v", v.s, a, b, e)
		}
	}
	for _, s := range []string{"bytes=100-", "bytes=-0", "bytes=0-1,3-4", "bytes=-1-5"} {
		if _, _, e := ParseRange(s, 100); e == nil {
			t.Fatal(s)
		}
	}
}
