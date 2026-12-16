package handlers

import (
	"bytes"
	"strings"
	"testing"

	"go-vod/internal/config"
)

func TestConfiguredURLGrammar(t *testing.T) {
	c := config.Defaults()
	c.MediaRoot = fixture(t)
	c.SegmentDurationMS = 1000
	c.URLs = config.URLConfig{
		Names:          map[string]string{"hls.master": "video", "hls.index": "playlist", "hls.seg": "chunk", "dash.init": "header", "dash.fragment": "piece", "dash.manifest": "stream", "hds.frag": "part"},
		Parameters:     map[string]string{"clipFrom": "from"},
		Absolute:       map[string]bool{"hls.master": false, "hls.index": false, "dash": false},
		MultiURISuffix: ".multi",
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	s := serverFor(t, c)
	master, _ := get(t, s, "/hls/av.mp4/video.m3u8")
	if !bytes.Contains(master, []byte("playlist-v1-a1.m3u8")) || bytes.Contains(master, []byte("http://")) {
		t.Fatalf("master URLs %s", master)
	}
	index, _ := get(t, s, "/hls/av.mp4/from/1000/playlist-v1-a1.m3u8")
	if !bytes.Contains(index, []byte("chunk-1-v1-a1.ts")) || bytes.Contains(index, []byte("http://")) {
		t.Fatalf("index URLs %s", index)
	}
	get(t, s, "/hls/av.mp4/from/1000/chunk-1-v1-a1.ts")
	mpd, _ := get(t, s, "/dash/av.mp4/stream.mpd")
	if !bytes.Contains(mpd, []byte("header-v1-x3.mp4")) || !bytes.Contains(mpd, []byte("piece-")) || bytes.Contains(mpd, []byte("http://")) {
		t.Fatalf("MPD URLs %s", mpd)
	}
	get(t, s, "/dash/av.mp4/header-v1-x3.mp4")
	get(t, s, "/dash/av.mp4/piece-1-v1-x3.m4s")
	f4m, _ := get(t, s, "/hds/av.mp4/manifest.f4m")
	if !strings.Contains(string(f4m), `url="part`) {
		t.Fatalf("HDS URL %s", f4m)
	}
	get(t, s, "/hds/av.mp4/part-f1-v1-a1-Seg1-Frag1")
	get(t, s, "/hls/,av,.mp4.multi/video.m3u8")
}
