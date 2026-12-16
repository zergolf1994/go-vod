package mapping

import (
	"strings"
	"testing"
)

func TestLegacySelectors(t *testing.T) {
	r, e := ParseRequest("/hls/clipFrom/1000/tracks/v0-a1/video.json/seg-2-f1-v1-f2-a1.ts")
	if e != nil {
		t.Fatal(e)
	}
	if r.ClipFrom != 1000 || r.Source != "video.json" || r.Segment != 2 || r.FileSelections[1].Video[0] != 1 || r.FileSelections[2].Audio[0] != 1 {
		t.Fatalf("%+v", r)
	}
	r, e = ParseRequest("/dash/video_,low,high,.mp4.urlset/manifest.mpd")
	if e != nil || len(r.Sources) != 2 || r.Sources[1] != "video_high.mp4" {
		t.Fatalf("%+v %v", r, e)
	}
}
func TestInvalidRequests(t *testing.T) {
	for _, s := range []string{"/hls/a/seg-0.ts", "/hls/../a/index.m3u8", "/hls/a/seg-x.ts", "/hls/clipFrom/bad/a/index.m3u8", "/hls/a/index-v-1.m3u8"} {
		if _, e := ParseRequest(s); e == nil {
			t.Fatal(s)
		}
	}
}
func TestAllSequencesAndClipValidation(t *testing.T) {
	s, e := Decode(strings.NewReader(`{"durations":[1000,1000],"sequences":[{"clips":[{"type":"source","path":"one"},{"type":"silence"}]},{"clips":[{"type":"source","path":"two"},{"type":"source","path":"three"}]}]}`))
	if e != nil || len(s.Sequences) != 2 {
		t.Fatalf("%v %v", s, e)
	}
	if _, e = Decode(strings.NewReader(`{"sequences":[{"clips":[{"type":"unknown"}]}]}`)); e == nil {
		t.Fatal("unknown clip accepted")
	}
}
func FuzzRequest(f *testing.F) {
	f.Add("/hls/a/index-v1-a1.m3u8")
	f.Fuzz(func(t *testing.T, s string) { _, _ = ParseRequest(s) })
}
