package handlers

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMappedSegmentsReadOriginOnEachRequest(t *testing.T) {
	dir := fixture(t)
	var probes, reads atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Range"), "bytes=0-") {
			probes.Add(1)
		} else {
			reads.Add(1)
		}
		w.Header().Set("ETag", `"version1"`)
		http.ServeFile(w, r, filepath.Join(dir, "av.mp4"))
	}))
	defer origin.Close()
	raw := fmt.Sprintf(`{"sequences":[{"clips":[{"type":"source","path":"%s/av.mp4"}]}]}`, origin.URL)
	if err := os.WriteFile(filepath.Join(dir, "a.json"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	s := configuredRouter(t, fmt.Sprintf(`{"mode":"mapped","mapping_url":%q,"mapping":{"allow_any_url":true},
		"segment_duration_ms":1000,"manifest_durations":"accurate","align_keyframes":true,
		"metadata_cache_ttl_seconds":31536000,"source_revalidate_seconds":60}`, dir))
	get(t, s, "/hls/a.json/index-v1-a1.m3u8")
	before := reads.Load()
	first, _ := get(t, s, "/hls/a.json/seg-1-v1-a1.ts")
	after := reads.Load()
	second, _ := get(t, s, "/hls/a.json/seg-1-v1-a1.ts")
	if after <= before || reads.Load() <= after || len(first) == 0 || !bytes.Equal(first, second) {
		t.Fatalf("expected a new range read per segment request, reads %d -> %d -> %d", before, after, reads.Load())
	}
	if probes.Load() != 1 {
		t.Fatalf("expected one version probe, got %d", probes.Load())
	}
}

func TestSegmentsBypassCacheWhilePlaylistAndMetadataStayWarm(t *testing.T) {
	dir := fixture(t)
	if err := os.WriteFile(filepath.Join(dir, "film.json"), []byte(`{"sequences":[{"clips":[{"type":"source","path":"av.mp4"}]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := configuredRouter(t, fmt.Sprintf(`{
		"media_root":%q, "vod_segment_duration":1000,
		"locations":[{"location":"/mapped/","vod_mode":"mapped","mapping_url":%q}]
	}`, dir, dir))
	for range 2 {
		get(t, s, "/mapped/hls/film.json/index-v1-a1.m3u8")
	}
	for _, path := range []string{
		"/mapped/hls/film.json/seg-1-v1-a1.ts",
		"/mapped/hls/film.json/seg-1-v1-a1.m4s",
		"/mapped/hls/film.json/iframe-1-v1.m4s",
		"/mapped/hls/film.json/init-v1-a1.mp4",
		"/dash/av.mp4/init-v1.mp4",
		"/dash/av.mp4/fragment-1-v1.m4s",
		"/hds/av.mp4/frag-f1-v1-a1-Seg1-Frag1",
		"/mss/av.mp4/QualityLevels(1024)/Fragments(video=0)",
	} {
		first, r := get(t, s, path)
		second, _ := get(t, s, path)
		if len(first) == 0 || !bytes.Equal(first, second) || r.Header.Get("Cache-Control") != "public, max-age=60" {
			t.Fatalf("unexpected segment payload or HTTP policy for %s", path)
		}
	}
	status, _ := get(t, s, "/vod_status?format=prom")
	for _, metric := range []string{
		`vod_cache_entries{cache="response_cache"} 1`,
		`vod_cache_fetch_hit{cache="response_cache"} 1`,
		`vod_cache_store_ok{cache="response_cache"} 1`,
	} {
		if !bytes.Contains(status, []byte(metric+"\n")) {
			t.Errorf("expected only the playlist to be cached, missing %q\n%s", metric, status)
			break
		}
	}
	if bytes.Contains(status, []byte(`vod_cache_fetch_hit{cache="metadata_cache"} 0`)) || !bytes.Contains(status, []byte(`vod_cache_fetch_hit{cache="metadata_cache"}`)) {
		t.Error("metadata was not reused")
	}
}
