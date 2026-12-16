package handlers

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMappedIFrameStandaloneTS(t *testing.T) {
	dir := fixture(t)
	if err := os.WriteFile(filepath.Join(dir, "film.json"), []byte(`{"sequences":[{"clips":[{"type":"source","path":"av.mp4"}]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := configuredRouter(t, fmt.Sprintf(`{"media_root":%q,"locations":[{"location":"/mapped/","vod_mode":"mapped","mapping_url":%q}]}`, dir, dir))
	const prefix = "/mapped/hls/film.json/"
	playlist, _ := get(t, s, prefix+"iframes-v1-a1.m3u8")
	if !strings.Contains(string(playlist), "iframe-1-v1-a1.ts") || strings.Contains(string(playlist), "#EXT-X-BYTERANGE") {
		t.Fatalf("unexpected iframe playlist %s", playlist)
	}
	for _, line := range strings.Split(string(playlist), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		b, r := get(t, s, prefix+line)
		if len(b) == 0 || b[0] != 0x47 || len(b)%188 != 0 || r.Header.Get("Content-Type") != "video/mp2t" {
			t.Fatalf("%s bytes=%d type=%s", line, len(b), r.Header.Get("Content-Type"))
		}
	}
}

func TestKeyframeAlignedEstimateOnlyListsPlayableSegments(t *testing.T) {
	dir := fixture(t)
	s := configuredRouter(t, fmt.Sprintf(`{"media_root":%q,"vod_mode":"local","vod_segment_duration":500,"vod_manifest_segment_durations_mode":"estimate","vod_align_segments_to_key_frames":true}`, dir))
	const prefix = "/hls/av.mp4/"
	playlist, _ := get(t, s, prefix+"index-v1.m3u8")
	n := 0
	for _, line := range strings.Split(string(playlist), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, s.URL)
		if !strings.HasPrefix(line, "/") {
			line = prefix + line
		}
		b, _ := get(t, s, line)
		if len(b) == 0 || b[0] != 0x47 {
			t.Fatalf("invalid TS %s", line)
		}
		n++
	}
	if n != 4 {
		t.Fatalf("expected 4 GOPs, got %d: %s", n, playlist)
	}
}
