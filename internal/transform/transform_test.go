package transform

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-vod/internal/media"
)

func floatPCM(values ...float32) []byte {
	b := make([]byte, len(values)*4)
	for i, v := range values {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(v))
	}
	return b
}

func TestLegacyVolumeWindows(t *testing.T) {
	var out limitBuffer
	out.max = 4096
	v := volumeReducer{interval: 1000, out: &out}
	for _, f := range []struct {
		pts int64
		pcm []byte
	}{{0, floatPCM(.5, .5)}, {700, floatPCM(.5, .5)}, {1100, floatPCM(0, 0)}, {2000, floatPCM(.25, .25)}, {3100, floatPCM(1, 1)}} {
		if err := v.frame(f.pts, f.pcm); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := out.String(), "1100,-6.02\n3100,-12.04\n"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	// The last non-silent window remains pending rather than being emitted.
}

func TestSpriteVTTGeometry(t *testing.T) {
	m := &media.Movie{Tracks: []*media.Track{{Type: "video", Width: 1920, Height: 1080, Timescale: 1000, Duration: 37500, Samples: []media.Sample{{Duration: 37500}}}}}
	v, err := SpriteVTT(m, SpriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"00:00:00.000 --> 00:00:01.000\nsprite-1.jpg#xywh=0,0,284,160", "00:00:35.000 --> 00:00:36.000\nsprite-1.jpg#xywh=1420,800,284,160", "00:00:37.000 --> 00:00:37.500\nsprite-2.jpg#xywh=284,0,284,160"} {
		if !strings.Contains(string(v), want) {
			t.Fatalf("missing %q", want)
		}
	}
	if _, err := SpriteVTT(m, SpriteOptions{ImagePattern: "bad\n%d.jpg"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestThumbnailPixelAspectRatio(t *testing.T) {
	track := &media.Track{Width: 720, Height: 576, PixelAspectRatioNum: 16, PixelAspectRatioDen: 15}
	for _, tc := range []struct{ w, h, wantW, wantH int }{{0, 0, 768, 576}, {320, 0, 320, 240}, {0, 240, 320, 240}, {101, 57, 101, 57}, {321, 0, 321, 241}} {
		w, h, err := thumbnailDimensions(track, tc.w, tc.h)
		if err != nil || w != tc.wantW || h != tc.wantH {
			t.Fatalf("%+v got%dx%d %v", tc, w, h, err)
		}
	}
	track.PixelAspectRatioNum = ^uint32(0)
	track.PixelAspectRatioDen = 1
	if _, _, err := thumbnailDimensions(track, 0, 0); err == nil {
		t.Fatal("unbounded display width accepted")
	}
}

func TestThumbnailClosestKeyframe(t *testing.T) {
	tr := &media.Track{Timescale: 1000, Samples: []media.Sample{{DTS: 0, PTS: 0, Keyframe: true}, {DTS: 500, PTS: 500}, {DTS: 1000, PTS: 1000, Keyframe: true}}}
	s, e := nearestSample(tr, 700, false)
	if e != nil || s.PTS != 1000 {
		t.Fatalf("nearest keyframe: %+v %v", s, e)
	}
	s, e = nearestSample(tr, 500, false)
	if e != nil || s.PTS != 1000 {
		t.Fatalf("later keyframe must win tie")
	}
	s, e = nearestSample(tr, 700, true)
	if e != nil || s.PTS != 500 {
		t.Fatalf("nearest actual frame: %+v %v", s, e)
	}
}

func TestCancellationAndMissingExecutable(t *testing.T) {
	b, err := New(Config{FFmpegPath: "definitely-missing-go-vod-ffmpeg", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Check(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, done, err := b.begin(ctx)
	if done != nil {
		done()
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if _, err := New(Config{MaxConcurrent: -1}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func ffmpegFixture(t *testing.T) *media.Movie {
	t.Helper()
	path, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg not installed")
	}
	dir := t.TempDir()
	output := filepath.Join(dir, "source.mp4")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=96x64:rate=10", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", "3.7", "-c:v", "libx264", "-threads", "1", "-g", "10", "-bf", "2", "-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart", "-y", output)
	hideProcess(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate fixture: %v %s", err, out)
	}
	f, err := os.Open(output)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	s, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	m, err := media.Parse(f, s.Size(), media.ParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestFFmpegTransforms(t *testing.T) {
	m := ffmpegFixture(t)
	temp := t.TempDir()
	b, err := New(Config{TempDir: temp, Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := b.Check(ctx); err != nil {
		t.Fatal(err)
	}
	t.Run("thumbnail", func(t *testing.T) {
		data, err := b.Thumbnail(ctx, m, ThumbOptions{OffsetMS: 1500, Width: 60, Accurate: true})
		if err != nil {
			t.Fatal(err)
		}
		im, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if im.Bounds().Dx() != 60 || im.Bounds().Dy() != 40 {
			t.Fatal(im.Bounds())
		}
	})
	t.Run("sprite", func(t *testing.T) {
		data, err := b.Sprite(ctx, m, SpriteOptions{Columns: 3, Rows: 2, Width: 48, IntervalMS: 1000})
		if err != nil {
			t.Fatal(err)
		}
		im, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if im.Bounds().Dx() != 144 || im.Bounds().Dy() != 64 {
			t.Fatal(im.Bounds())
		}
		if _, err := b.Sprite(ctx, m, SpriteOptions{Page: 3}); !errors.Is(err, ErrNotFound) {
			t.Fatal(err)
		}
	})
	t.Run("volume", func(t *testing.T) {
		data, err := b.VolumeMap(ctx, m, VolumeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		if len(lines) < 3 {
			t.Fatalf("too few volume windows: %s", data)
		}
		for _, line := range lines[1:] {
			parts := strings.Split(line, ",")
			level, err := strconv.ParseFloat(parts[1], 64)
			if err != nil || level < -24 || level > -18 {
				t.Fatalf("unexpected tone RMS: %s", line)
			}
		}
	})
	t.Run("rate_gain", func(t *testing.T) {
		gain := 0.5
		out, close, err := b.Filter(ctx, []*media.Movie{m}, FilterOptions{Rate: 2, Gain: &gain})
		if err != nil {
			t.Fatal(err)
		}
		defer close()
		if out.DurationMS() < 1700 || out.DurationMS() > 2100 {
			t.Fatalf("rate duration %d", out.DurationMS())
		}
		v, err := b.VolumeMap(ctx, out, VolumeOptions{IntervalMS: 400})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(v), ",") {
			t.Fatalf("missing volume %s", v)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(v)), "\n")[1:] {
			parts := strings.Split(line, ",")
			level, e := strconv.ParseFloat(parts[1], 64)
			if e != nil || level < -29 || level > -25 {
				t.Fatalf("half-gain RMS: %s", line)
			}
		}
	})
	t.Run("silence_and_mix", func(t *testing.T) {
		silence, close, err := b.Filter(ctx, nil, FilterOptions{Silence: true, DurationMS: 3700})
		if err != nil {
			t.Fatal(err)
		}
		defer close()
		v, err := b.VolumeMap(ctx, silence, VolumeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if string(v) != "pts,rms_level\n" {
			t.Fatalf("silent intervals emitted: %s", v)
		}
		mixed, closeMix, err := b.Filter(ctx, []*media.Movie{m, silence}, FilterOptions{Mix: true})
		if err != nil {
			t.Fatal(err)
		}
		defer closeMix()
		if len(mixed.Tracks) != 2 {
			t.Fatalf("mix tracks %d", len(mixed.Tracks))
		}
		if _, err := b.VolumeMap(ctx, mixed, VolumeOptions{}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("shifted_gain", func(t *testing.T) {
		a, err := firstTrack(m, "audio")
		if err != nil {
			t.Fatal(err)
		}
		cp := *a
		cp.Samples = append([]media.Sample(nil), a.Samples...)
		for i := range cp.Samples {
			cp.Samples[i].DTS += 4800
			cp.Samples[i].PTS += 4800
		}
		cp.Duration += 4800
		gain := 0.5
		out, close, err := b.Filter(ctx, []*media.Movie{trackMovie(&cp)}, FilterOptions{Gain: &gain})
		if err != nil {
			t.Fatal(err)
		}
		defer close()
		// AAC contributes one priming packet before the retained input offset.
		if out.Tracks[0].Samples[0].PTS < 3000 {
			t.Fatalf("lost source timing offset: %+v", out.Tracks[0].Samples[0])
		}
	})
	t.Run("failure_cleanup", func(t *testing.T) {
		small, err := New(Config{TempDir: temp, MaxTempBytes: 1024})
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = small.Filter(ctx, []*media.Movie{m}, FilterOptions{})
		if err == nil {
			t.Fatal("expected encoded file limit error")
		}
		files, _ := os.ReadDir(temp)
		if len(files) != 0 {
			t.Fatalf("failed job left files: %v", files)
		}
	})
	t.Run("deadline", func(t *testing.T) {
		short, err := New(Config{Timeout: time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		_, err = short.Thumbnail(ctx, m, ThumbOptions{OffsetMS: 1500})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("deadline: %v", err)
		}
	})
	entries, err := os.ReadDir(temp)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("leaked transform directories: %v", entries)
	}
}

func TestSourceBridgeRangeAndLifetime(t *testing.T) {
	m := ffmpegFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b, err := newBridge(ctx, []*media.Movie{m}, 60000)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	client := &http.Client{Timeout: 5 * time.Second}
	req, _ := http.NewRequest(http.MethodGet, b.urls[0], nil)
	req.Header.Set("Range", "bytes=4-7")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 206 || string(data) != "ftyp" {
		t.Fatalf("range %d %q", resp.StatusCode, data)
	}
	unauthorized := strings.Split(b.base, "/")[0] + "//" + strings.Split(b.base, "/")[2] + "/0.mp4"
	resp, err = client.Get(unauthorized)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatal(resp.StatusCode)
	}
	b.Close()
	if _, err = client.Get(b.urls[0]); err == nil {
		t.Fatal("bridge survived job cleanup")
	}
}

func TestScalePreservesInput(t *testing.T) {
	tr := &media.Track{Timescale: 1000, Duration: 1000, InitialPTSDelay: 80, DecodeTimeShift: 80, Samples: []media.Sample{{DTS: 1, PTS: 2, Duration: 10}}}
	cp, e := scaleTrack(tr, 15, 10, 0)
	if e != nil {
		t.Fatal(e)
	}
	if tr.Timescale != 1000 || tr.Samples[0].DTS != 1 {
		t.Fatal("mutated input")
	}
	if cp.Timescale != 15000 || cp.Samples[0].DTS != 10 || cp.InitialPTSDelay != 800 || cp.DecodeTimeShift != 800 {
		t.Fatal(fmt.Sprint(cp))
	}
}

func TestBridgeClearsAppliedDecodeShift(t *testing.T) {
	tr := &media.Track{Timescale: 1000, Duration: 100, DecodeTimeShift: 80, InitialPTSDelay: 80, Samples: []media.Sample{{DTS: -80, PTS: 0, Duration: 40, Keyframe: true}, {DTS: -40, PTS: 120, Duration: 40}}}
	out := bridgeMovie(&media.Movie{Timescale: 1000, Duration: 100, Tracks: []*media.Track{tr}})
	if out.Tracks[0].DecodeTimeShift != 0 || out.Tracks[0].Samples[0].DTS != 0 || out.Tracks[0].Samples[0].PTS != 80 || tr.Samples[0].DTS != -80 || tr.DecodeTimeShift != 80 {
		t.Fatalf("bridge applied timestamp shift twice: %+v", out.Tracks[0])
	}
}
