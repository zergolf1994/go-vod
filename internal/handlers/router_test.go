package handlers

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"go-vod/internal/config"
)

func configuredRouter(t *testing.T, raw string) *httptest.Server {
	t.Helper()
	file := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	h, err := NewRouter(c, slog.New(slog.NewTextHandler(io.Discard, nil)), "routing-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

func expectCode(t *testing.T, s *httptest.Server, p string, code int) {
	t.Helper()
	r, err := s.Client().Get(s.URL + p)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode != code {
		t.Fatalf("%s status %d, want %d", p, r.StatusCode, code)
	}
}

func TestStandaloneLocationPlayback(t *testing.T) {
	dir := fixture(t)
	origin := httptest.NewServer(http.StripPrefix("/files/", http.FileServer(http.Dir(dir))))
	defer origin.Close()
	if err := os.WriteFile(filepath.Join(dir, "sample.json"), []byte(`{"sequences":[{"clips":[{"type":"source","path":"av.mp4"}]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := configuredRouter(t, fmt.Sprintf(`{
        "media_root":%q, "vod_status":"/stats","vod_performance_counters":"main", "vod_segment_duration":1000,
        "locations":[
           {"location":"/local/"},
           {"location":"/local/hls/content/","vod":"hls","vod_segment_duration":2000,"vod_hls_segment_file_name_prefix":"chunk"},
           {"location":"/pd2/","vod":"none"},
           {"location":"/edge/","vod":"dash"},
           {"location":"/remote/","vod_mode":"remote","vod_upstream_location":%q,"vod_hls_container_format":"fmp4"},
           {"location":"/mapped/","vod_mode":"mapped","mapping_url":%q},
           {"location":"/legacy/","vod_mode":"mapped","mapping_url":%q,"friendly_urls":true}
        ]}`, dir, origin.URL+"/files", dir, dir))
	for _, p := range []string{
		"/local/hls/content/av.mp4/master.m3u8", "/local/hls/content/av.mp4/chunk-1-v1-a1.ts",
		"/local/hls/av.mp4/index.m3u8", "/hls/av.mp4/master.m3u8", "/hls/av.mp4/index-v1-a1.m3u8",
		"/pd/av.mp4", "/mp4/av.mp4", "/pd2/av.mp4", "/local/pd/av.mp4", "/remote/mp4/av.mp4",
		"/local/hls/,av,av,.mp4.urlset/master.m3u8", "/local/hls/clipFrom/1000/av.mp4/tracks/v1-a1/index.m3u8",
		"/edge/av.mp4/manifest.mpd", "/local/mss/av.mp4/Manifest", "/local/hds/av.mp4/manifest.f4m",
		"/mapped/hls/sample.json/master.m3u8", "/mapped/dash/sample.json/manifest.mpd", "/mapped/mp4/sample.json",
		"/remote/hls/av.mp4/master.m3u8", "/remote/hls/av.mp4/init-v1-a1.mp4",
		"/legacy/sample.json/playlist.m3u8", "/healthz",
	} {
		get(t, s, p)
	}
	manifest, _ := get(t, s, "/local/hls/content/av.mp4/index-v1-a1.m3u8")
	if !strings.Contains(string(manifest), s.URL+"/local/hls/content/av.mp4/chunk-1-v1-a1.ts") || !strings.Contains(string(manifest), "#EXTINF:2.000,") || strings.Contains(string(manifest), "#EXTINF:1.000,") {
		t.Fatal(string(manifest))
	}
	master, _ := get(t, s, "/legacy/sample/master.m3u8")
	index, _ := get(t, s, "/legacy/sample/video.m3u8")
	ts, h := get(t, s, "/legacy/sample/v-1.jpeg")
	if !bytes.Contains(master, []byte("\nvideo.m3u8\n")) || !bytes.Contains(index, []byte("\nv-1.jpeg\n")) || h.Header.Get("Content-Type") != "video/mp2t" || len(ts) == 0 || ts[0] != 0x47 {
		t.Fatal(string(master), string(index), h.Header)
	}
	for _, p := range []string{"/local/hls/content/av.mp4/master.m3u8", "/remote/hls/av.mp4/master.m3u8", "/mapped/hls/sample.json/master.m3u8", "/edge/av.mp4/manifest.mpd"} {
		decode(t, s.URL+p)
	}
	stats, _ := get(t, s, "/stats?format=prom")
	if !bytes.Contains(stats, []byte(`vod_cache_entries{cache="mapping_cache"} 2`)) {
		t.Fatal(string(stats))
	}
	if !bytes.Contains(stats, []byte(`vod_perf_counter_count{action="resolve",zone="main"}`)) {
		t.Fatal(string(stats))
	}
	raw, _ := get(t, s, "/stats")
	var report struct {
		Count int `xml:"performance_counters>zone>render>count"`
	}
	if err := xml.Unmarshal(raw, &report); err != nil || report.Count == 0 {
		t.Fatal(string(raw), err)
	}
	get(t, s, "/stats?reset=1")
	stats, _ = get(t, s, "/stats?format=prom")
	if !bytes.Contains(stats, []byte("vod_perf_counter_count{action=\"render\",zone=\"main\"} 0\n")) {
		t.Fatal(string(stats))
	}
	expectCode(t, s, "/vod_status", 400)
	expectCode(t, s, "/hls/master.m3u8?url=https://public.example.test/clip", 403)
	expectCode(t, s, "/local/../remote/hls/av.mp4/master.m3u8", 400)
	expectCode(t, s, "/local%2fhls/av.mp4/master.m3u8", 400)
	expectCode(t, s, "/local/hls/,..,/av.mp4.urlset/master.m3u8", 400)
	expectCode(t, s, "/sample/video.m3u8", 400)
}

func TestDirectURLPlayback(t *testing.T) {
	dir := fixture(t)
	var calls atomic.Int32
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/files/abc/stream" || r.URL.RawQuery != "signature=a%2Bb&tenant=2" || r.Header.Get("Range") == "" || r.Header.Get("Authorization") != "" {
			t.Error("invalid source request", r.URL.Path, r.Header)
			http.Error(w, "bad request", 400)
			return
		}
		calls.Add(1)
		http.ServeFile(w, r, filepath.Join(dir, "av.mp4"))
	}))
	defer storage.Close()
	media := url.QueryEscape(storage.URL + "/files/abc/stream?signature=a%2Bb&tenant=2")
	s := configuredRouter(t, fmt.Sprintf(`{"locations_only":true,"locations":[
     {"location":"/remote/","vod_mode":"remote","allow_direct_url":true,"remote_url":%q,
      "upstream_headers":{"Authorization":"do not relay"},"vod_hls_container_format":"fmp4","vod_segment_duration":1000,
      "vod_base_url":"https://unused.example.test/","vod_segments_base_url":"https://unused.example.test/"}
    ]}`, storage.URL+"/files"))
	expectCode(t, s, "/hls/movie.mp4/master.m3u8", 404)
	expectCode(t, s, "/remote/hls/master.m3u8?url="+url.QueryEscape(storage.URL+"/admin"), 400)
	if calls.Load() != 0 {
		t.Fatal("untrusted request reached storage")
	}
	for _, p := range []string{"/remote/hls/master.m3u8", "/remote/dash/manifest.mpd", "/remote/mss/Manifest", "/remote/hds/manifest.f4m"} {
		b, r := get(t, s, p+"?url="+media)
		if !strings.Contains(r.Request.URL.Path, "/~url-") || bytes.Contains(b, []byte("signature")) || bytes.Contains(b, []byte("unused.example.test")) || bytes.Contains(b, []byte(storage.URL)) {
			t.Fatal("origin leak or missing token", string(b))
		}
		if strings.HasSuffix(p, "m3u8") || strings.HasSuffix(p, "mpd") {
			decode(t, s.URL+p+"?url="+media)
		}
	}
	q, _ := http.NewRequest("GET", s.URL+"/remote/pd?url="+media, nil)
	q.Header.Set("Range", "bytes=16-63")
	r, err := s.Client().Do(q)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode != 206 || r.ContentLength != 48 || calls.Load() == 0 {
		t.Fatal(r.StatusCode, r.Header)
	}
}

func TestStandaloneRoutingConcurrent(t *testing.T) {
	dir := fixture(t)
	s := configuredRouter(t, fmt.Sprintf(`{"media_root":%q,"locations":[
      {"location":"/a/","vod":"hls","vod_hls_container_format":"fmp4"},
      {"location":"/b/","vod":"hls","vod_hls_container_format":"mpegts"}
    ]}`, dir))
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dir, ext := "a", ".m4s"
			if i%2 == 0 {
				dir, ext = "b", ".ts"
			}
			resp, e := s.Client().Get(s.URL + "/" + dir + "/av.mp4/index-v1-a1.m3u8")
			if e != nil {
				t.Error(e)
				return
			}
			defer resp.Body.Close()
			data, e := io.ReadAll(resp.Body)
			if e != nil || resp.StatusCode != 200 || !bytes.Contains(data, []byte("/"+dir+"/av.mp4/seg-1-v1-a1"+ext)) {
				t.Error("mixed location", dir, string(data))
			}
		}()
	}
	wg.Wait()
	get(t, s, "/vod_status?reset=1")
	stats, _ := get(t, s, "/vod_status?format=prom")
	if !strings.Contains(string(stats), "go_vod_requests_total 0\n") || !strings.Contains(string(stats), `vod_cache_entries{cache="response_cache"} 2`) {
		t.Fatal(string(stats))
	}
}
