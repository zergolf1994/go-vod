package services

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"go-vod/internal/config"
	"go-vod/internal/mapping"
	"go-vod/internal/media"
	"go-vod/internal/packager/mp4"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func fixtureMP4(t *testing.T, videos int, marker byte) []byte {
	t.Helper()
	m := &media.Movie{Timescale: 1000, Duration: 4000}
	for n := 0; n < videos; n++ {
		tr := &media.Track{ID: uint32(n + 1), Index: uint32(n + 1), Type: "video", Codec: "avc1", Timescale: 1000, Duration: 4000, Width: 320, Height: 180, CodecConfig: mp4.Box("avcC", []byte{1, 66, 0, 30, 255, 224, 0})}
		for i := 0; i < 4; i++ {
			tr.Samples = append(tr.Samples, media.Sample{DTS: int64(i * 1000), PTS: int64(i * 1000), Duration: 1000, Keyframe: true, Size: 6, Payload: &media.SamplePayload{Data: []byte{0, 0, 0, 2, 0x65, marker + byte(n)}}})
		}
		m.Tracks = append(m.Tracks, tr)
	}
	data, err := mp4.Progressive(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
func writeTestFile(t *testing.T, dir, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
		t.Fatal(err)
	}
}
func writeMapping(t *testing.T, dir string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, dir, "list.json", data)
}
func engineFor(t *testing.T, dir string, modify func(*config.Config)) *Engine {
	t.Helper()
	c := config.Defaults()
	c.Mode = "mapped"
	c.MappingURL = dir
	c.MediaRoot = dir
	c.MappingTTLSeconds = 0
	c.SegmentDurationMS = 1000
	if modify != nil {
		modify(&c)
	}
	e, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return e
}
func requestFor(t *testing.T, path string) mapping.Request {
	t.Helper()
	r, e := mapping.ParseRequest(path)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func sourceClip(path string) mapping.Clip { return mapping.Clip{Type: "source", Path: path} }

func TestMappedClipSelectionBoundsAndIdentity(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.mp4", fixtureMP4(t, 2, 0x31))
	writeTestFile(t, dir, "b.mp4", fixtureMP4(t, 2, 0x41))
	f := false
	a, b := sourceClip("a.mp4"), sourceClip("b.mp4")
	a.Tracks = "v2"
	b.Tracks = "v2"
	set := mapping.Set{Durations: []int64{2000, 2000}, ClipFrom: 1000, ClipTo: 3500, Cache: &f, Sequences: []mapping.Sequence{{ID: "one", Clips: []mapping.Clip{a, b}}, {ID: "two", Clips: []mapping.Clip{a, b}}}}
	writeMapping(t, dir, set)
	e := engineFor(t, dir, nil)
	req := requestFor(t, "/hls/clipFrom/500/clipTo/4000/tracks/v2/list.json/index-f2-v2.m3u8")
	result, err := e.Resolve(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer result.Close()
	if result.Cacheable || len(result.Set.Sequences) != 1 || result.Set.Sequences[0].Index != 2 {
		t.Fatalf("selection/cache %+v", result)
	}
	m := result.Set.Sequences[0].Movie
	if m.DurationMS() != 2500 || len(m.Tracks) != 1 || m.Tracks[0].Index != 2 {
		t.Fatalf("original selection/clip duration %+v", m)
	}
	before := result.Identity
	set.Sequences[1].Bitrate = map[string]uint64{"v": 123456}
	writeMapping(t, dir, set)
	next, err := e.Resolve(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if before == next.Identity {
		t.Fatal("mapping metadata change reused response identity")
	}
	if _, err = m.Tracks[0].ReadSample(m.Tracks[0].Samples[0]); err != nil {
		t.Fatal(err)
	}
}

func TestLiveGapsIndexesEventAndExpiration(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.mp4", fixtureMP4(t, 1, 0x31))
	e := engineFor(t, dir, func(c *config.Config) { c.LiveWindowMS = 1000 })
	now := time.Now().UnixMilli()
	f := false
	set := mapping.Set{Cache: &f, PlaylistType: "event", Durations: []int64{2000, 2000}, ClipTimes: []int64{now - 10000, now - 5000}, InitialSegmentIndex: 7, Sequences: []mapping.Sequence{{Clips: []mapping.Clip{sourceClip("a.mp4"), sourceClip("a.mp4")}}}}
	writeMapping(t, dir, set)
	r, err := e.Resolve(context.Background(), requestFor(t, "/hls/list.json/index.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if len(r.Segments[0]) != 4 || r.Segments[0][0].Index != 7 || r.Segments[0][2].StartMS != 5000 {
		t.Fatalf("event gaps/indexes: %+v", r.Segments)
	}
	set.ExpirationTime = now - 1000
	writeMapping(t, dir, set)
	if _, err = e.Resolve(context.Background(), requestFor(t, "/dash/list.json/manifest.mpd")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expiration: %v", err)
	}
	segment, err := e.Resolve(context.Background(), requestFor(t, "/hls/list.json/seg-7-v1.ts"))
	if err != nil {
		t.Fatal(err)
	}
	segment.Close()
	set.PresentationEndTime = now - 2000
	writeMapping(t, dir, set)
	ended, err := e.Resolve(context.Background(), requestFor(t, "/hls/list.json/index.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	defer ended.Close()
	if !ended.Set.PresentationEnd {
		t.Fatal("end time must override expiration")
	}
}

func TestTimeOffsetUsesSeconds(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.mp4", fixtureMP4(t, 1, 0x31))
	set := mapping.Set{PlaylistType: "live", FirstClipTime: time.Now().UnixMilli() - 100, TimeOffset: 2, InitialSegmentIndex: 1, Sequences: []mapping.Sequence{{Clips: []mapping.Clip{sourceClip("a.mp4")}}}}
	writeMapping(t, dir, set)
	e := engineFor(t, dir, nil)
	r, err := e.Resolve(context.Background(), requestFor(t, "/hls/list.json/index.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if len(r.Segments[0]) < 2 {
		t.Fatalf("timeOffset was not seconds: %+v", r.Segments)
	}
}

func TestRemoteMetadataRebindAndVersion(t *testing.T) {
	first, second := fixtureMP4(t, 1, 0x31), fixtureMP4(t, 1, 0x51)
	var mu sync.Mutex
	body := first
	etag := "\"one\""
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		data := body
		version := etag
		mu.Unlock()
		if version != "" {
			w.Header().Set("ETag", version)
		}
		http.ServeContent(w, r, "a.mp4", time.Time{}, bytes.NewReader(data))
	}))
	defer upstream.Close()
	dir := t.TempDir()
	set := mapping.Set{Sequences: []mapping.Sequence{{Clips: []mapping.Clip{sourceClip(upstream.URL + "/a.mp4")}}}}
	writeMapping(t, dir, set)
	e := engineFor(t, dir, nil)
	req := requestFor(t, "/hls/list.json/index.m3u8")
	ctx, cancel := context.WithCancel(context.Background())
	r, err := e.Resolve(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	id := r.Identity
	r.Close()
	cancel()
	fresh, err := e.Resolve(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	tr := fresh.Set.Sequences[0].Movie.Tracks[0]
	if _, err = tr.ReadSample(tr.Samples[0]); err != nil {
		t.Fatalf("cached reader retained canceled context: %v", err)
	}
	fresh.Close()
	if e.Metadata.Stats().FetchHit == 0 {
		t.Fatal("expected metadata cache hit")
	}
	mu.Lock()
	body = second
	etag = "\"two\""
	mu.Unlock()
	updated, err := e.Resolve(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer updated.Close()
	if updated.Identity == id {
		t.Fatal("source version missing from response identity")
	}
	tr = updated.Set.Sequences[0].Movie.Tracks[0]
	sample, err := tr.ReadSample(tr.Samples[0])
	if err != nil || sample[len(sample)-1] != 0x51 {
		t.Fatalf("stale sample: %x %v", sample, err)
	}
	mu.Lock()
	etag = ""
	mu.Unlock()
	unversioned, err := e.Resolve(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer unversioned.Close()
	if unversioned.Cacheable {
		t.Fatal("unversioned HTTP source is cacheable")
	}
}

func TestEncryptedHTTPSubtitles(t *testing.T) {
	clear := []byte("WEBVTT\n\n00:00:00.000 --> 00:00:02.000\nhello\n")
	key := bytes.Repeat([]byte{7}, 32)
	iv := bytes.Repeat([]byte{9}, 16)
	block, _ := aes.NewCipher(key)
	n := aes.BlockSize - len(clear)%aes.BlockSize
	padded := append(append([]byte(nil), clear...), bytes.Repeat([]byte{byte(n)}, n)...)
	encrypted := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(encrypted, padded)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", "\"subtitle\"")
		http.ServeContent(w, r, "sub.vtt", time.Time{}, bytes.NewReader(encrypted))
	}))
	defer upstream.Close()
	dir := t.TempDir()
	clip := sourceClip(upstream.URL + "/sub.vtt")
	clip.EncryptionScheme = "aes-cbc"
	clip.EncryptionKey = base64.StdEncoding.EncodeToString(key)
	clip.EncryptionIV = base64.StdEncoding.EncodeToString(iv)
	writeMapping(t, dir, mapping.Set{Sequences: []mapping.Sequence{{Clips: []mapping.Clip{clip}}}})
	e := engineFor(t, dir, nil)
	r, err := e.Resolve(context.Background(), requestFor(t, "/hls/list.json/index.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	m := r.Set.Sequences[0].Movie
	if len(m.Tracks) != 1 || m.Tracks[0].Type != "subtitle" || m.DurationMS() != 2000 {
		t.Fatalf("subtitle %+v", m)
	}
}

func TestDynamicSourceHooksNotificationsAndOffset(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.mp4", fixtureMP4(t, 1, 0x31))
	var notified []string
	var mu sync.Mutex
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dynamic":
			if r.URL.Query().Get("id") != "ad /?" {
				t.Error("dynamic id escaping", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(mapping.Clip{Type: "concat", ClipIDs: []string{"clip ?/"}, Durations: []int64{2000}, Offset: 500, Notifications: []mapping.Notification{{Offset: 700, ID: "clip hit /?"}}})
		case "/source":
			if r.URL.Query().Get("id") != "clip ?/" {
				t.Error("source id escaping", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(sourceClip("a.mp4"))
		case "/notify":
			mu.Lock()
			notified = append(notified, r.URL.Query().Get("id"))
			mu.Unlock()
			w.WriteHeader(503)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	writeMapping(t, dir, mapping.Set{Notifications: []mapping.Notification{{Offset: 0, ID: "begin"}, {Offset: 1000, ID: "outside"}}, Sequences: []mapping.Sequence{{Clips: []mapping.Clip{{Type: "dynamic", ID: "ad /?"}}}}})
	e := engineFor(t, dir, func(c *config.Config) {
		c.DynamicMappingURL = upstream.URL + "/dynamic?id=$vod_clip_id"
		c.SourceMappingURL = upstream.URL + "/source?id=$vod_clip_id"
		c.NotificationURL = upstream.URL + "/notify?id=$vod_notification_id"
	})
	r, err := e.Resolve(context.Background(), requestFor(t, "/hls/list.json/seg-1-v1.ts"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.Set.Sequences[0].Movie.DurationMS() != 2500 || r.Segments[0][0].StartMS != 500 {
		t.Fatalf("concat offset %+v", r.Segments)
	}
	if err = e.Notify(context.Background(), r, media.Segment{StartMS: 0, EndMS: 1000}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(notified, ",") != "begin,clip hit /?" {
		t.Fatalf("notification boundary/order: %v", notified)
	}
}

func TestMetadataGateCancellation(t *testing.T) {
	e := engineFor(t, t.TempDir(), nil)
	release, err := e.metadataLock(context.Background(), "same")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = e.metadataLock(ctx, "same"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	release()
	if len(e.gates) != 0 {
		t.Fatal("gate leaked")
	}
}

func TestNestedMappedAudioFilters(t *testing.T) {
	exe, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg unavailable")
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", "4", "-c:a", "aac", "-b:a", "128k", "-y", filepath.Join(dir, "tone.mp4"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, out)
	}
	gain := 0.5
	clip := mapping.Clip{Type: "gainFilter", Gain: &gain, Source: &mapping.Clip{Type: "rateFilter", Rate: 2, Source: &mapping.Clip{Type: "source", Path: "tone.mp4"}}}
	writeMapping(t, dir, mapping.Set{Sequences: []mapping.Sequence{{Clips: []mapping.Clip{clip}}}})
	e := engineFor(t, dir, func(c *config.Config) { c.Transforms = true; c.TempDir = dir })
	r, err := e.Resolve(ctx, requestFor(t, "/hls/list.json/index-a1.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	m := r.Set.Sequences[0].Movie
	if len(m.Tracks) != 1 || m.Tracks[0].Type != "audio" || m.DurationMS() < 1800 || m.DurationMS() > 2200 {
		t.Fatalf("nested filter result %+v", m)
	}
	if _, err = m.Tracks[0].ReadSample(m.Tracks[0].Samples[0]); err != nil {
		t.Fatal(err)
	}
}

func TestManifestEstimatesRemainSeparateFromRequestBoundaries(t *testing.T) {
	dir := t.TempDir()
	data := fixtureMP4(t, 1, 0x31)
	m, err := media.Parse(bytes.NewReader(data), int64(len(data)), media.ParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range m.Tracks[0].Samples {
		m.Tracks[0].Samples[i].Keyframe = i%2 == 0
	}
	data, err = mp4.Progressive(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, dir, "gop.mp4", data)
	writeMapping(t, dir, mapping.Set{Sequences: []mapping.Sequence{{Clips: []mapping.Clip{sourceClip("gop.mp4")}}}})
	e := engineFor(t, dir, func(c *config.Config) { c.AlignKeyframes = true; c.ManifestDurations = "estimate" })
	r, err := e.Resolve(context.Background(), requestFor(t, "/hls/list.json/index-v1.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if len(r.Segments[0]) != 2 || len(r.ManifestSegments[0]) != 4 || r.Segments[0][1].Index != 3 || r.SegmentOptions[0].Accurate {
		t.Fatalf("actual=%+v manifest=%+v", r.Segments, r.ManifestSegments)
	}
	if !r.Set.Sequences[0].Movie.Tracks[0].LegacyTiming {
		t.Fatal("legacy source timing disabled")
	}
	e.Config.ManifestDurations = "accurate"
	accurate, err := e.Resolve(context.Background(), requestFor(t, "/hls/list.json/index-v1.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	defer accurate.Close()
	if len(accurate.ManifestSegments[0]) != 2 || !accurate.SegmentOptions[0].Accurate || accurate.Identity == r.Identity {
		t.Fatalf("accurate manifest %+v", accurate.ManifestSegments)
	}
}

func TestNamedSequenceAndImageTrackSelection(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.mp4", fixtureMP4(t, 2, 0x31))
	writeMapping(t, dir, mapping.Set{Sequences: []mapping.Sequence{{ID: "first", Clips: []mapping.Clip{sourceClip("a.mp4")}}, {ID: "alternate", Clips: []mapping.Clip{sourceClip("a.mp4")}}}})
	e := engineFor(t, dir, nil)
	r, err := e.Resolve(context.Background(), requestFor(t, "/thumb/list.json/thumb-0-salternate-v2.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if len(r.Set.Sequences) != 1 || r.Set.Sequences[0].Index != 2 || len(r.Set.Sequences[0].Movie.Tracks) != 1 || r.Set.Sequences[0].Movie.Tracks[0].Index != 2 {
		t.Fatalf("named sequence selection: %+v", r.Set)
	}
}

func TestSubtitleClipToIntersectsMappingDuration(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "sub.vtt", []byte("WEBVTT\n\n00:00:00.000 --> 00:00:10.000\nhello\n"))
	clip := sourceClip("sub.vtt")
	clip.ClipFrom, clip.ClipTo = 1000, 3000
	writeMapping(t, dir, mapping.Set{Durations: []int64{5000}, Sequences: []mapping.Sequence{{Clips: []mapping.Clip{clip}}}})
	e := engineFor(t, dir, nil)
	r, err := e.Resolve(context.Background(), requestFor(t, "/hls/list.json/index.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	track := r.Set.Sequences[0].Movie.Tracks[0]
	if len(track.Samples) != 1 || track.Samples[0].Duration != 2000 {
		t.Fatalf("subtitle clipTo was overwritten by duration: %+v", track.Samples)
	}
}

func TestManifestDefaultsKeepAllSourceTracks(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.mp4", fixtureMP4(t, 2, 0x31))
	writeMapping(t, dir, mapping.Set{Sequences: []mapping.Sequence{{Clips: []mapping.Clip{sourceClip("a.mp4")}}}})
	e := engineFor(t, dir, nil)
	for _, tt := range []struct {
		path   string
		tracks int
	}{
		{"/hls/list.json/master.m3u8", 2},
		{"/hls/list.json/index.m3u8", 1},
		{"/hls/list.json/master-v2.m3u8", 1},
		{"/dash/list.json/manifest.mpd", 2},
		{"/dash/list.json/fragment-1.m4s", 1},
		{"/hds/list.json/manifest.f4m", 2},
	} {
		r, err := e.Resolve(context.Background(), requestFor(t, tt.path))
		if err != nil {
			t.Fatal(tt.path, err)
		}
		if n := len(r.Set.Sequences[0].Movie.Tracks); n != tt.tracks {
			t.Errorf("%s: got %d tracks, want %d", tt.path, n, tt.tracks)
		}
		r.Close()
	}
}

func TestForceContinuousAndVODPolicies(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.mp4", fixtureMP4(t, 1, 0x31))
	first := time.Now().Add(-2 * time.Second).UnixMilli()
	set := mapping.Set{PlaylistType: "event", FirstClipTime: first, ClipTimes: []int64{first, first + 5000}, Durations: []int64{2000, 2000}, Sequences: []mapping.Sequence{{Clips: []mapping.Clip{sourceClip("a.mp4"), sourceClip("a.mp4")}}}}
	writeMapping(t, dir, set)
	e := engineFor(t, dir, func(c *config.Config) { c.ContinuousTimestamps = true; c.ForcePlaylistTypeVOD = true })
	r, err := e.Resolve(context.Background(), requestFor(t, "/hls/list.json/index.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	m := r.Set.Sequences[0].Movie
	if r.Set.Live || !r.Set.PresentationEnd || r.Mapping.PlaylistType != "vod" || len(m.Parts) != 0 || m.DurationMS() != 4000 || len(r.Segments[0]) != 4 {
		t.Fatalf("forced policies: live=%v end=%v type=%s movie=%+v segments=%+v", r.Set.Live, r.Set.PresentationEnd, r.Mapping.PlaylistType, m, r.Segments)
	}
	for _, segment := range r.Segments[0] {
		if segment.Discontinuity {
			t.Fatal("continuous policy emitted discontinuity")
		}
	}
}
