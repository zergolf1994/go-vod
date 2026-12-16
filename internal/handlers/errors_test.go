package handlers

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"go-vod/internal/config"
)

func TestLegacyMalformedStatusAndSubtitleSniffing(t *testing.T) {
	dir := t.TempDir()
	for file, data := range map[string]string{"broken.mp4": "not an mp4", "captions.data": "WEBVTT\n\n00:00:00.000 --> 00:00:01.000\ncaption\n", "broken.json": "{not-json"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	c := config.Defaults()
	c.MediaRoot = dir
	s := serverFor(t, c)
	res, err := s.Client().Get(s.URL + "/hls/broken.mp4/master.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("bad data: %d", res.StatusCode)
	}
	get(t, s, "/hls/captions.data/index.m3u8")
	get(t, s, "/hls/captions.data/seg-1.vtt")
	c.DASHSubtitleFormat = "smpte-tt"
	subserver := serverFor(t, c)
	for _, p := range []string{"/dash/captions.data/init.mp4", "/dash/captions.data/fragment-1.m4s"} {
		_, response := get(t, subserver, p)
		if response.Header.Get("Content-Type") != "application/mp4" {
			t.Fatalf("subtitle MIME %s", response.Header.Get("Content-Type"))
		}
	}
	c.Mode = "mapped"
	c.MappingURL = dir
	s = serverFor(t, c)
	res, err = s.Client().Get(s.URL + "/hls/broken.json/master.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("bad mapping: %d", res.StatusCode)
	}
}
