package segmenter

import (
	"go-vod/internal/media"
	"testing"
)

func TestAccurateAACFrameBoundaries(t *testing.T) {
	track := &media.Track{Type: "audio", Timescale: 48000, Duration: 376 * 1024, LegacyTiming: true}
	for i := 0; i < 376; i++ {
		track.Samples = append(track.Samples, media.Sample{DTS: int64(i * 1024), PTS: int64(i * 1024), Duration: 1024})
	}
	m := &media.Movie{Timescale: 48000, Duration: track.Duration, Tracks: []*media.Track{track}}
	segments, err := Build(m, Options{DurationMS: 1000, Accurate: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(segments) != 9 {
		t.Fatalf("segments=%+v", segments)
	}
	count := 0
	for i, s := range segments {
		want := int64(1003)
		if i == 7 {
			want = 981
		}
		if i == 8 {
			want = 21
		}
		if s.DurationMS() != want {
			t.Fatalf("segment%d duration=%d want%d", i, s.DurationMS(), want)
		}
		count += len(media.SamplesInSegment(track, s))
	}
	if count != 376 {
		t.Fatalf("rounded boundary lost/duplicated samples: %d", count)
	}
	if segments[1].Start != 48128 || segments[1].StartMS != 1003 {
		t.Fatalf("native timeline=%+v", segments[1])
	}
}

func TestAccurateVideoAndEstimateAreDistinct(t *testing.T) {
	track := &media.Track{Type: "video", Timescale: 30000, Duration: 300 * 1001, LegacyTiming: true}
	for i := 0; i < 300; i++ {
		track.Samples = append(track.Samples, media.Sample{DTS: int64(i * 1001), PTS: int64(i*1001 + 2002), Duration: 1001, Keyframe: i%60 == 0})
	}
	m := &media.Movie{Timescale: 30000, Duration: track.Duration, Tracks: []*media.Track{track}}
	accurate, err := Build(m, Options{DurationMS: 1000, Accurate: true})
	if err != nil {
		t.Fatal(err)
	}
	if accurate[0].DurationMS() != 1001 {
		t.Fatalf("frame rounding=%+v", accurate[0])
	}
	aligned, err := Build(m, Options{DurationMS: 1000, Accurate: true, AlignToKeyframes: true})
	if err != nil {
		t.Fatal(err)
	}
	if aligned[0].DurationMS() != 2002 || aligned[1].Index != 3 {
		t.Fatalf("aligned native timing=%+v", aligned)
	}
	estimated, err := BuildManifest(m, Options{DurationMS: 1000, AlignToKeyframes: true})
	if err != nil {
		t.Fatal(err)
	}
	if estimated[0].DurationMS() != 1000 || estimated[1].Index != 2 {
		t.Fatalf("estimate read actual frames: %+v", estimated)
	}
}

func TestManifestDurationPolicy(t *testing.T) {
	m := &media.Movie{Timescale: 1000, Duration: 3000, Tracks: []*media.Track{{Type: "video", Timescale: 1000, Duration: 2000}, {Type: "audio", Timescale: 48000, Duration: 144000}}}
	for _, tc := range []struct {
		policy string
		count  int
	}{{"max", 3}, {"min", 2}} {
		s, err := BuildManifest(m, Options{DurationMS: 1000, DurationPolicy: tc.policy})
		if err != nil || len(s) != tc.count {
			t.Fatalf("policy%s plan=%+v %v", tc.policy, s, err)
		}
	}
	m.DurationExplicit = true
	s, err := BuildManifest(m, Options{DurationMS: 1000, DurationPolicy: "min"})
	if err != nil || len(s) != 3 {
		t.Fatalf("mapped duration replaced: %+v %v", s, err)
	}
	if _, err := BuildManifest(m, Options{DurationMS: 1000, DurationPolicy: "invalid"}); err == nil {
		t.Fatal("unknown policy accepted")
	}
}
