package mapping

import (
	"strings"
	"testing"
)

func TestVersionClipAndHDSPrefixSelectors(t *testing.T) {
	r, e := ParseRequest("/dash/a.json/init-c4-f3-v2-x3.mp4")
	if e != nil || r.ClipIndex != 4 || r.Version != 3 || len(r.Files) != 1 || r.Files[0] != 3 || r.FileSelections[3].Video[0] != 2 {
		t.Fatalf("%+v %v", r, e)
	}
	r, e = ParseRequest("/hds/a.json/frag-f2-v1-a1-Seg1-Frag9")
	if e != nil || r.Base != "frag" || r.Segment != 9 || r.Files[0] != 2 || len(r.FileSelections[2].Audio) != 1 {
		t.Fatalf("%+v %v", r, e)
	}
	r, e = ParseRequest("/hds/a.json/frag-sad-v1-a1-Seg1-Frag2")
	if e != nil || r.SequenceIDs[0] != "ad" {
		t.Fatalf("%+v %v", r, e)
	}
	for _, p := range []string{"/dash/a/init-x0.mp4", "/dash/a/init-c0.mp4", "/hds/a/frag-v1-Seg2-Frag1", "/hls/speed/NaN/a/index.m3u8", "/hls/clipFrom/9/clipTo/8/a/index.m3u8"} {
		if _, e := ParseRequest(p); e == nil {
			t.Fatal("accepted invalid URL", p)
		}
	}
	r, e = ParseRequest("/hls/shift/v-100-a250/a/index.m3u8")
	if e != nil || r.Shift["v"] != -100 || r.Shift["a"] != 250 {
		t.Fatalf("negative shift %+v %v", r, e)
	}
}

func TestMappingLiveValidation(t *testing.T) {
	for _, raw := range []string{
		`{"playlistType":"live","sequences":[{"clips":[{"type":"source","path":"x"}]}]}`,
		`{"playlistType":"live","firstClipTime":1000,"discontinuity":false,"sequences":[{"clips":[{"type":"source","path":"x"}]}]}`,
		`{"initialSegmentIndex":0,"playlistType":"live","firstClipTime":1000,"sequences":[{"clips":[{"type":"source","path":"x"}]}]}`,
		`{"notifications":[{"offset":10,"id":"later"},{"offset":0,"id":"earlier"}],"sequences":[{"clips":[{"type":"source","path":"x"}]}]}`,
		`{"closedCaptions":[{"id":"SERVICE64"}],"sequences":[{"clips":[{"type":"source","path":"x"}]}]}`,
	} {
		if _, e := Decode(strings.NewReader(raw)); e == nil {
			t.Fatal("accepted bad mapping", raw)
		}
	}
}

func TestImageAndVolumeSelectors(t *testing.T) {
	for _, tt := range []struct{ path, canonical string }{
		{"/thumb/a/thumb--500-w320-h180-f2-v2.jpg", "thumb--500-w320-h180.jpg"},
		{"/thumb/a/thumb-+250-salternate-v3.jpeg", "thumb-+250.jpeg"},
		{"/sprite/a/sprite-2-h100-f1-v1.jpg", "sprite-2-h100.jpg"},
		{"/volume_map/a/volume_map-f1-a2.csv", "volume_map.csv"},
		{"/sprite/a/sprite.vtt", "sprite.vtt"},
	} {
		r, err := ParseRequest(tt.path)
		if err != nil || r.TransformFile != tt.canonical {
			t.Fatalf("%s: %+v %v", tt.path, r, err)
		}
		if r.File == "thumb--500-w320-h180-f2-v2.jpg" && r.FileSelections[2].Video[0] != 2 {
			t.Fatal("thumbnail selectors lost")
		}
	}
	for _, invalid := range []string{"/thumb/a/thumb-1-w2junk.jpg", "/sprite/a/sprite-f1.vtt", "/volume_map/a/volume_mapjunk.csv"} {
		if _, err := ParseRequest(invalid); err == nil {
			t.Fatal("invalid transform filename accepted", invalid)
		}
	}
}

func TestMixedSequenceGroupsAndTimingSelectors(t *testing.T) {
	r, err := ParseRequest("/hls/a/seg-2-i3-f1-f2-v2-salternate-a2-p90000-x3.ts")
	if err != nil || r.Segment != 5 || r.PTSDelay != 90000 || r.Version != 3 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, ok := r.FileSelections[1]; ok {
		t.Fatal("default first file inherited later file selection")
	}
	if r.FileSelections[2].Video[0] != 2 || r.SequenceSelections["alternate"].Audio[0] != 2 || !r.IncludesSequence(1, "other") || !r.IncludesSequence(3, "alternate") || r.IncludesSequence(3, "other") {
		t.Fatalf("sequence groups: %+v", r)
	}
}
