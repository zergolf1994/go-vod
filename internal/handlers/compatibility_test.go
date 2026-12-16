package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go-vod/internal/config"
	"go-vod/internal/mapping"
	"go-vod/internal/media"
	"go-vod/internal/packager/mp4"
	"go-vod/internal/packager/mss"
	"go-vod/internal/services"
	"image/jpeg"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHTTPPresentationDelayAndIFrameIndex(t *testing.T) {
	root := fixture(t)
	c := config.Defaults()
	c.MediaRoot, c.HLSContainer, c.IFrames = root, "fmp4", true
	c.SegmentDurationMS = 4000
	s := serverFor(t, c)
	init, _ := get(t, s, "/dash/av.mp4/init-v1.mp4")
	plain, _ := get(t, s, "/dash/av.mp4/fragment-1-v1.m4s")
	delayed, _ := get(t, s, "/dash/av.mp4/fragment-1-v1-p90000.m4s")
	parse := func(fragment []byte) *media.Movie {
		data := append(append([]byte(nil), init...), fragment...)
		m, err := media.Parse(bytes.NewReader(data), int64(len(data)), media.ParseOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	a, b := parse(plain).Tracks[0], parse(delayed).Tracks[0]
	if len(a.Samples) != len(b.Samples) {
		t.Fatal("PTS delay changed extracted sample count")
	}
	for i := range a.Samples {
		// The historical C DASH packager includes the requested composition
		// delay in both tfdt and trun: p90000 advances raw DTS by one second
		// and final PTS by two. The sample-transform helper alone shifts PTS.
		if b.Samples[i].DTS-a.Samples[i].DTS != int64(a.Timescale) || b.Samples[i].PTS-a.Samples[i].PTS != 2*int64(a.Timescale) {
			t.Fatalf("sample %d changed wrong timing: %+v %+v", i, a.Samples[i], b.Samples[i])
		}
	}
	// Four I frames exist inside one four-second segment. I-frame number 4
	// must not be looked up as ordinary media segment 4.
	iframe, _ := get(t, s, "/hls/av.mp4/iframe-4-v1.m4s")
	if len(parse(iframe).Tracks[0].Samples) != 1 {
		t.Fatal("I-frame endpoint did not emit exactly one sample")
	}
}

func TestTransformFilenameSelectorsHTTP(t *testing.T) {
	root := fixture(t)
	c := config.Defaults()
	c.MediaRoot, c.Transforms = root, true
	s := serverFor(t, c)
	for _, name := range []string{"thumb-1000-w80-f1-v1.jpg", "thumb--1000-w80-f1-v1.jpg", "thumb-+1000-w80-f1-v1.jpeg"} {
		data, _ := get(t, s, "/thumb/av.mp4/"+name)
		if len(data) < 2 || data[0] != 0xff || data[1] != 0xd8 {
			t.Fatal("invalid JPEG", name)
		}
	}
	get(t, s, "/sprite/av.mp4/sprite-1-h80-f1-v1.jpg")
	get(t, s, "/volume_map/av.mp4/volume_map-f1-a1.csv")
}

func TestPTSDelayClockAndCopyIsolation(t *testing.T) {
	track := &media.Track{Timescale: 48000, Samples: []media.Sample{{DTS: 1, PTS: 2, Duration: 1024}}, SourcePreroll: []media.Sample{{PTS: -1024}}}
	m := &media.Movie{Tracks: []*media.Track{track}, Parts: []media.Part{{Movie: &media.Movie{Tracks: []*media.Track{track}}}}}
	for _, tt := range []struct {
		protocol string
		delay    uint32
	}{{"hls", 90000}, {"dash", 90000}, {"hds", 1000}, {"mss", 10000000}, {"thumb", 1000}, {"volume_map", 1000}} {
		copy := delayedMovie(m, tt.delay, outputTimescale(mapping.Request{Protocol: tt.protocol}))
		if copy.Tracks[0].Samples[0].PTS != 48002 || copy.Parts[0].Movie.Tracks[0].Samples[0].PTS != 48002 || copy.Tracks[0].Samples[0].DTS != 1 || track.Samples[0].PTS != 2 || track.SourcePreroll[0].PTS != -1024 {
			t.Fatal(tt.protocol, "delay mutated source or used wrong clock")
		}
	}
}

func TestMSSOriginalSequenceAndTrackIndex(t *testing.T) {
	root := fixture(t)
	data, err := os.ReadFile(filepath.Join(root, "av.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := media.Parse(bytes.NewReader(data), int64(len(data)), media.ParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var video *media.Track
	for _, track := range m.Tracks {
		if track.Type == "video" {
			video = track
			break
		}
	}
	second := *video
	second.ID, second.Index = 4, 2
	m.Tracks = []*media.Track{video, &second}
	data, err = mp4.Progressive(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "two.mp4"), data, 0600); err != nil {
		t.Fatal(err)
	}
	clip := mapping.Clip{Type: "source", Path: "two.mp4", Tracks: "v2"}
	set := mapping.Set{Sequences: []mapping.Sequence{{Clips: []mapping.Clip{clip}}, {Clips: []mapping.Clip{clip}}}}
	data, _ = json.Marshal(set)
	if err = os.WriteFile(filepath.Join(root, "list.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	c := config.Defaults()
	c.Mode, c.MappingURL, c.MediaRoot, c.SegmentDurationMS = "mapped", root, root, 1000
	e, err := services.New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	req, err := mapping.ParseRequest("/mss/list.json/manifest-f2")
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.Resolve(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Close()
	if len(res.Set.Sequences) != 1 || res.Set.Sequences[0].Index != 2 {
		t.Fatal("sequence selector lost")
	}
	req.File = fmt.Sprintf("QualityLevels(%d)/Fragments(video=0)", mss.EncodeBitrate(100000, 1, 1))
	req.Base = "QualityLevels"
	out, _, err := New(e, nil, "test").mss(context.Background(), req, res, res.Set.Sequences[0].Movie)
	if err != nil || len(out) == 0 {
		t.Fatalf("original sequence and track: %v", err)
	}
}

func TestDASHClippedLiveOrigin(t *testing.T) {
	root := fixture(t)
	first := time.Now().Add(-10 * time.Second).Truncate(time.Second).UnixMilli()
	set := mapping.Set{PlaylistType: "live", FirstClipTime: first, ClipFrom: first + 1000, Sequences: []mapping.Sequence{{Clips: []mapping.Clip{{Type: "source", Path: "av.mp4"}}}}}
	data, _ := json.Marshal(set)
	if err := os.WriteFile(filepath.Join(root, "list.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	c := config.Defaults()
	c.Mode, c.MappingURL, c.MediaRoot, c.SegmentDurationMS = "mapped", root, root, 1000
	e, err := services.New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	req, _ := mapping.ParseRequest("/dash/list.json/manifest.mpd")
	res, err := e.Resolve(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Close()
	response, err := New(e, nil, "test").render(context.Background(), httptest.NewRequest("GET", "http://example.test/dash/list.json/manifest.mpd", nil), req, res)
	if err != nil {
		t.Fatal(err)
	}
	want := `availabilityStartTime="` + time.UnixMilli(res.SegmentOptions[0].FirstClipTimeMS).UTC().Format(time.RFC3339) + `"`
	if !strings.Contains(string(response.Body), want) || res.SegmentOptions[0].FirstClipTimeMS <= first {
		t.Fatalf("clipped origin: want %s: %s", want, response.Body)
	}
}

func TestConfiguredTransformGeometryAndStatusMetrics(t *testing.T) {
	root := fixture(t)
	c := config.Defaults()
	c.MediaRoot, c.Transforms, c.HLSForceUnmuxed = root, true, true
	c.SpriteColumns, c.SpriteRows, c.SpriteTileWidth, c.SpriteTileHeight = 2, 2, 40, 30
	c.SpriteIntervalMS, c.VolumeIntervalMS = 500, 500
	s := serverFor(t, c)
	vtt, _ := get(t, s, "/sprite/av.mp4/sprite.vtt")
	if !strings.Contains(string(vtt), "00:00:00.000 --> 00:00:00.500") || !strings.Contains(string(vtt), "sprite-2.jpg#xywh=0,0,40,30") {
		t.Fatal("configured sprite layout ignored", string(vtt))
	}
	jpg, _ := get(t, s, "/sprite/av.mp4/sprite-1.jpg")
	im, err := jpeg.DecodeConfig(bytes.NewReader(jpg))
	if err != nil || im.Width != 80 || im.Height != 60 {
		t.Fatalf("sprite size %+v %v", im, err)
	}
	volume, _ := get(t, s, "/volume_map/av.mp4/volume_map.csv")
	if len(strings.Split(strings.TrimSpace(string(volume)), "\n")) < 7 {
		t.Fatal("volume interval ignored", string(volume))
	}
	master, _ := get(t, s, "/hls/av.mp4/master.m3u8")
	if !strings.Contains(string(master), "TYPE=AUDIO") || strings.Contains(string(master), "index-v1-a1.m3u8") {
		t.Fatal("force unmuxed ignored", string(master))
	}
	status, response := get(t, s, "/vod_status")
	if response.Header.Get("Content-Type") != "text/xml" || !strings.Contains(string(status), "<performance_counters>") {
		t.Fatal("status XML contract", response.Header)
	}
	prom, _ := get(t, s, "/vod_status?format=prom")
	for _, metric := range []string{"store_ok", "store_bytes", "store_err", "store_exists", "fetch_hit", "fetch_bytes", "fetch_miss", "evicted", "evicted_bytes", "reset", "entries", "data_size"} {
		if !strings.Contains(string(prom), "vod_cache_"+metric+`{cache="metadata_cache"}`) {
			t.Fatal("missing metric", metric)
		}
	}
	for _, metric := range []string{"sum", "count", "max", "max_time", "max_pid"} {
		if !strings.Contains(string(prom), "vod_perf_counter_"+metric+`{action="request"}`) {
			t.Fatal("missing metric", metric)
		}
	}
	if !strings.Contains(string(prom), "nginx_vod_build_info") {
		t.Fatal("missing build info")
	}
}

func TestHLSExplicitSequenceIVAndRequiredFMP4IV(t *testing.T) {
	root := fixture(t)
	c := config.Defaults()
	c.MediaRoot = root
	c.SegmentDurationMS = 1000
	c.AlignKeyframes = true
	c.EncryptionMethod = "aes-128"
	c.SecretKey = "public-test-key"
	c.HLSEncryptionOutputIV = true
	s := serverFor(t, c)
	playlist, _ := get(t, s, "/hls/av.mp4/index-v1-a1.m3u8")
	if !strings.Contains(string(playlist), "IV=0x00000000000000000000000000000001") || !strings.Contains(string(playlist), "IV=0x00000000000000000000000000000002") {
		t.Fatal("per-segment explicit IV missing", string(playlist))
	}
	decode(t, s.URL+"/hls/av.mp4/index-v1-a1.m3u8")
	c.HLSEncryptionOutputIV = false
	c.HLSContainer = "fmp4"
	fmp4 := serverFor(t, c)
	playlist, _ = get(t, fmp4, "/hls/av.mp4/index-v1-a1.m3u8")
	if !strings.Contains(string(playlist), "IV=0x") {
		t.Fatal("required fMP4 IV missing")
	}
	decode(t, fmp4.URL+"/hls/av.mp4/index-v1-a1.m3u8")
}
