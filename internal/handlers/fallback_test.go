package handlers

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go-vod/internal/config"
)

func TestLocalFallbackProxiesOriginalRequest(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.EscapedPath() != "/backup/hls/missing.mp4/seg-1-v1-a1.ts" || r.URL.RawQuery != "base=1&token=x%2Fy&extra=2" {
			t.Errorf("wrong original URI: %s", r.URL)
		}
		if r.Header.Get("X-Kaltura-Proxy") != "dumpApiRequest" || r.Header.Get("Authorization") != "Bearer client" || r.Header.Get("X-Configured") != "allowed" || r.Header.Get("X-Hop") != "" {
			t.Errorf("forwarded headers: %v", r.Header)
		}
		w.Header().Set("X-Fallback", "yes")
		http.ServeContent(w, r, "segment.ts", time.Time{}, bytes.NewReader([]byte("0123456789")))
	}))
	defer upstream.Close()
	c := config.Defaults()
	c.MediaRoot = t.TempDir()
	c.FallbackURL = upstream.URL + "/backup?base=1"
	c.UpstreamExtraArgs = "extra=2"
	c.UpstreamHeaders = map[string]string{"X-Configured": "allowed"}
	s := serverFor(t, c)
	for _, method := range []string{"GET", "HEAD"} {
		req, _ := http.NewRequest(method, s.URL+"/hls/missing.mp4/seg-1-v1-a1.ts?token=x%2Fy", nil)
		req.Header.Set("Range", "bytes=2-5")
		req.Header.Set("Authorization", "Bearer client")
		req.Header.Set("Connection", "X-Hop")
		req.Header.Set("X-Hop", "remove")
		res, err := s.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 206 || res.Header.Get("Content-Range") != "bytes 2-5/10" || res.Header.Get("X-Fallback") != "yes" || (method == "GET" && string(body) != "2345") || (method == "HEAD" && len(body) != 0) {
			t.Fatalf("%s status%d headers%v body%q", method, res.StatusCode, res.Header, body)
		}
	}
	req, _ := http.NewRequest("GET", s.URL+"/hls/missing.mp4/seg-1-v1-a1.ts", nil)
	req.Header.Set("X-Kaltura-Proxy", "already-proxied")
	res, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 || calls.Load() != 2 {
		t.Fatalf("fallback loop: status%d calls%d", res.StatusCode, calls.Load())
	}
	if err = os.WriteFile(filepath.Join(c.MediaRoot, "broken.mp4"), []byte("not media"), 0600); err != nil {
		t.Fatal(err)
	}
	res, err = s.Client().Get(s.URL + "/hls/broken.mp4/index.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 || calls.Load() != 2 {
		t.Fatal("malformed input incorrectly triggered fallback")
	}
}

func TestMappedFallbackPreservesRedirectAndStatus(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !strings.Contains(r.URL.Path, "list.json") {
			t.Error("mapping request path was replaced", r.URL.Path)
		}
		w.Header().Set("Location", "/redirected")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer upstream.Close()
	c := config.Defaults()
	c.Mode = "mapped"
	c.MappingURL = t.TempDir()
	c.MediaRoot = c.MappingURL
	c.FallbackURL = upstream.URL
	s := serverFor(t, c)
	client := *s.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Get(s.URL + "/hls/list.json/index.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 307 || res.Header.Get("Location") != "/redirected" || calls.Load() != 1 {
		t.Fatalf("redirect status%d calls%d", res.StatusCode, calls.Load())
	}
}
