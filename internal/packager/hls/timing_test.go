package hls

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"go-vod/internal/drm"
	"go-vod/internal/media"
	"go-vod/internal/segmenter"
)

func TestHLSTargetRounding(t *testing.T) {
	short, err := Playlist(&media.Movie{}, []media.Segment{{Index: 1, EndMS: 950}}, Options{NominalMaxMS: 4000})
	if err != nil || !strings.Contains(string(short), "#EXT-X-TARGETDURATION:4\n") {
		t.Error("missing nominal floor")
	}
	for _, tt := range []struct{ ms, want int64 }{{4004, 4}, {10010, 10}, {4500, 5}, {30, 1}} {
		data, err := Playlist(&media.Movie{}, []media.Segment{{Index: 1, EndMS: tt.ms}}, Options{})
		if err != nil || !strings.Contains(string(data), fmt.Sprintf("#EXT-X-TARGETDURATION:%d\n", tt.want)) {
			t.Error(tt, string(data), err)
		}
	}
}
func TestAccurateHLSTiming(t *testing.T) {
	for _, tc := range []struct {
		kind, codec     string
		scale, duration uint32
		samples, gop    int
	}{
		{"video", "avc1", 30000, 1001, 25000, 250},
		{"audio", "mp4a", 44100, 1024, 36000, 0},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			track := &media.Track{Type: tc.kind, Codec: tc.codec, Timescale: tc.scale, LegacyTiming: true, Samples: make([]media.Sample, tc.samples)}
			for i := range track.Samples {
				dts := int64(i) * int64(tc.duration)
				track.Samples[i] = media.Sample{Duration: tc.duration, DTS: dts, PTS: dts, Keyframe: tc.gop == 0 || i%tc.gop == 0}
			}
			track.Duration = int64(tc.samples) * int64(tc.duration)
			m := &media.Movie{Timescale: tc.scale, Duration: track.Duration, Tracks: []*media.Track{track}}
			segs, err := segmenter.BuildManifest(m, segmenter.Options{DurationMS: 4000, Accurate: true, AlignToKeyframes: true})
			if err != nil {
				t.Fatal(err)
			}
			data, err := Playlist(m, segs, Options{Container: "mpegts"})
			if err != nil {
				t.Fatal(err)
			}
			var elapsedUS int64
			i := 0
			for _, line := range strings.Split(string(data), "\n") {
				if !strings.HasPrefix(line, "#EXTINF:") {
					continue
				}
				seconds, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimPrefix(line, "#EXTINF:"), ","), 64)
				if err != nil {
					t.Fatal(err)
				}
				elapsedUS += int64(seconds*1e6 + 0.5)
				seg := segs[i]
				end := seg.Start + seg.Duration
				want := media.RescaleRound(end, seg.Timescale, 1000) * 1000
				if tc.kind == "video" && i+1 < len(segs) {
					decodeUS := media.Rescale(media.Rescale(end, seg.Timescale, 90000), 90000, 1_000_000)
					want = min(want, decodeUS)
				}
				if elapsedUS != want {
					t.Fatalf("EXTINF through segment %d = %d us, want %d us", seg.Index, elapsedUS, want)
				}
				i++
			}
			if i != len(segs) || elapsedUS != media.RescaleRound(track.Duration, track.Timescale, 1000)*1000 {
				t.Fatalf("missing segment or incomplete timeline: %d entries, %d us", i, elapsedUS)
			}
		})
	}
}

func TestAlignedVariableFrameRateExtraction(t *testing.T) {
	track := &media.Track{Type: "video", Codec: "avc1", Timescale: 90000, LegacyTiming: true}
	for i := 0; i < 555; i++ {
		duration := uint32(3003)
		if i%3 == 0 {
			duration = 3750
		}
		track.Samples = append(track.Samples, media.Sample{
			DTS: track.Duration, PTS: track.Duration + 6006, Duration: duration, Keyframe: i%75 == 0,
		})
		track.Duration += int64(duration)
	}
	m := &media.Movie{Timescale: track.Timescale, Duration: track.Duration, Tracks: []*media.Track{track}}
	plan, err := segmenter.BuildManifest(m, segmenter.Options{DurationMS: 4000, Accurate: true, AlignToKeyframes: true})
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, seg := range plan {
		samples := media.SamplesInSegment(track, seg)
		if len(samples) == 0 || !samples[0].Keyframe || samples[0].DTS != seg.Start {
			t.Fatalf("segment %d does not start at the selected keyframe", seg.Index)
		}
		for _, s := range samples {
			if seen >= len(track.Samples) || s.DTS != track.Samples[seen].DTS {
				t.Fatalf("sample %d lost or duplicated in segment %d", seen, seg.Index)
			}
			seen++
		}
	}
	if seen != len(track.Samples) || len(plan) < 2 || plan[0].DurationMS() == plan[1].DurationMS() {
		t.Fatalf("unexpected VFR plan: %+v", plan)
	}
}

func TestSparseHLSSequenceIV(t *testing.T) {
	// A long GOP skips nominal URL slots, but a player's implicit IV advances
	// once per playlist entry. Segment encryption uses the actual URL number.
	segs := []media.Segment{
		{Index: 1, StartMS: 0, EndMS: 8100},
		{Index: 3, StartMS: 8100, EndMS: 12100},
		{Index: 4, StartMS: 12100, EndMS: 16000},
	}
	off := false
	for _, method := range []string{"aes-128", "sample-aes"} {
		opts := Options{Container: "mpegts", EncryptionMethod: method, KeyURI: "k.key", OutputIV: &off}
		playlist, err := Playlist(&media.Movie{}, segs, opts)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"", ",IV=0x00000000000000000000000000000003", ",IV=0x00000000000000000000000000000004"}
		i := 0
		for _, line := range strings.Split(string(playlist), "\n") {
			if strings.HasPrefix(line, "#EXT-X-KEY:") {
				if i >= len(want) || line != "#EXT-X-KEY:METHOD="+strings.ToUpper(method)+",URI=\"k.key\""+want[i] {
					t.Fatal(string(playlist))
				}
				i++
			}
		}
		if i != len(want) {
			t.Fatalf("%s skipped IV missing: %s", method, playlist)
		}
		if method == "aes-128" {
			// An independent player obtains the IV from the latest key tag.
			track := &media.Track{Type: "audio", Codec: "mp3 ", Timescale: 1000, Samples: []media.Sample{{DTS: 8100, PTS: 8100, Duration: 25, Payload: &media.SamplePayload{Data: []byte("frame")}}}}
			m := &media.Movie{Timescale: 1000, Duration: 16000, Tracks: []*media.Track{track}}
			opts.Key = []byte("0123456789abcdef")
			clear, err := Segment(t.Context(), m, segs[1], Options{Container: "mpegts"})
			if err != nil {
				t.Fatal(err)
			}
			encrypted, err := Segment(t.Context(), m, segs[1], opts)
			if err != nil {
				t.Fatal(err)
			}
			_, tag, _ := strings.Cut(string(playlist), "IV=0x")
			value, _, _ := strings.Cut(tag, "\n")
			iv, err := hex.DecodeString(value)
			if err != nil {
				t.Fatal(err)
			}
			got, err := drm.AES128Decrypt(encrypted, opts.Key, iv)
			if err != nil || !bytes.Equal(clear, got) {
				t.Fatalf("sparse IV did not recover clear segment: %v", err)
			}
		}
		// A normal contiguous playlist keeps the legacy single key tag.
		playlist, err = Playlist(&media.Movie{}, segs[1:], opts)
		if err != nil || strings.Count(string(playlist), "#EXT-X-KEY:") != 1 || strings.Contains(string(playlist), "IV=") {
			t.Fatal(string(playlist), err)
		}
	}
}

func TestFractionalFirstDecodeClockOnSeek(t *testing.T) {
	// The muxed first DTS is 9090 - 6006 = 3084 ticks (34266.666 us).
	// The reader rounds that origin to 34267 us but floors seek targets.
	// At the next keyframe the clock is 453534 ticks = 5039266.666 us.
	v := &media.Track{Type: "video", Codec: "avc1", Timescale: 90000, InitialPTSDelay: 6006, Samples: []media.Sample{{PTS: 6006, Keyframe: true}}}
	segs := []media.Segment{
		{Index: 1, Timescale: 90000, VideoEndDTS: 450450, EndMS: 5005},
		{Index: 2, Timescale: 90000, VideoStartDTS: 450450, VideoEndDTS: 900900, StartMS: 5005, EndMS: 10010},
		{Index: 3, Timescale: 90000, VideoStartDTS: 900900, VideoEndDTS: 1351350, StartMS: 10010, EndMS: 15015},
	}
	for _, tc := range []struct {
		container string
		align     bool
		first     int64
	}{{"mpegts", true, 5004999}, {"mpegts", false, 5005000}, {"fmp4", true, 5005000}} {
		b, err := Playlist(&media.Movie{Tracks: []*media.Track{v}}, segs, Options{Container: tc.container, AlignPTS: tc.align})
		if err != nil {
			t.Fatal(err)
		}
		var sum int64
		var n int
		for _, line := range strings.Split(string(b), "\n") {
			if !strings.HasPrefix(line, "#EXTINF:") {
				continue
			}
			d, err := strconv.ParseFloat(strings.TrimSuffix(line[8:], ","), 64)
			if err != nil {
				t.Fatal(err)
			}
			sum += int64(d*1e6 + 0.5)
			want := []int64{tc.first, tc.first + 5005000, 15015000}
			if sum != want[n] {
				t.Fatalf("segment %d elapsed %d want %d", n, sum, want[n])
			}
			n++
		}
		if n != 3 {
			t.Fatal(n)
		}
	}
}
