package segmenter

import (
	"testing"

	"go-vod/internal/media"
)

func alignedPlan(t *testing.T, track *media.Track, extra ...*media.Track) []media.Segment {
	t.Helper()
	m := &media.Movie{Timescale: track.Timescale, Duration: track.Duration, Tracks: append([]*media.Track{track}, extra...)}
	plan, err := Build(m, Options{DurationMS: 4000, AlignToKeyframes: true, Accurate: true})
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, seg := range plan {
		packets := media.SamplesInSegment(track, seg)
		if len(packets) == 0 || (track.Type == "video" && !packets[0].Keyframe) {
			t.Fatalf("segment %d does not begin with a random access sample", seg.Index)
		}
		for _, s := range packets {
			if seen >= len(track.Samples) || s.PTS != track.Samples[seen].PTS || s.DTS != track.Samples[seen].DTS {
				t.Fatalf("segment %d dropped or duplicated sample %d", seg.Index, seen)
			}
			seen++
		}
	}
	if seen != len(track.Samples) {
		t.Fatalf("got %d of %d frames", seen, len(track.Samples))
	}
	return plan
}

func TestVFREarlyGapCutOnPresentationClock(t *testing.T) {
	// B-frame reordering repeats the first long interval on the decode
	// clock. The visible gap is only 2 s. After it, the GOP delay drops
	// from 61 to 2 ticks. An audio frame starts at each exact second.
	v := &media.Track{ID: 1, Type: "video", Codec: "avc1", Timescale: 30, LegacyTiming: true, SortedDTS: true, Duration: 391}
	for i := int64(0); i < 331; i++ {
		dts, pts, dur := i+118, i+120, uint32(1)
		switch i {
		case 0:
			dts, pts, dur = 0, 61, 60
		case 1:
			dts, pts = 60, 123
		case 2:
			dts, pts, dur = 61, 121, 60
		case 3:
			pts = 122
		}
		v.Samples = append(v.Samples, media.Sample{DTS: dts, PTS: pts, Duration: dur, Keyframe: i%60 == 0})
	}
	a := &media.Track{ID: 2, Type: "audio", Timescale: 1000, Duration: 13000, SortedDTS: true}
	for i := int64(0); i < 13000; i += 1000 {
		a.Samples = append(a.Samples, media.Sample{DTS: i, PTS: i, Duration: 1000})
	}
	plan := alignedPlan(t, v, a)
	if len(plan) != 3 || plan[0].EndMS != 5967 || plan[1].EndMS != 9967 || plan[2].EndMS != 13000 {
		t.Fatalf("gap counted twice or keyframe at wrong time: %+v", plan)
	}
	for i, seg := range plan {
		if got := len(media.SamplesInSegment(a, seg)); got != []int{6, 4, 3}[i] {
			t.Errorf("audio packets in %d = %d", i, got)
		}
	}
}

func TestDuplicateDTSDoesNotMoveCutsEarlier(t *testing.T) {
	v := &media.Track{Type: "video", Timescale: 25, LegacyTiming: true, SortedDTS: true, Duration: 249}
	for i := int64(0); i < 250; i++ {
		dur := uint32(1)
		if i == 0 {
			dur = 0
		}
		v.Samples = append(v.Samples, media.Sample{DTS: max(i-1, 0), PTS: i, Duration: dur, Keyframe: i%125 == 0})
	}
	plan := alignedPlan(t, v)
	if len(plan) != 2 || plan[0].EndMS != 5000 || plan[1].EndMS != 9960 {
		t.Fatalf("presentation cut or decode tail incorrect: %+v", plan)
	}
}

func TestAlignedOpenGOPPrefersNearbyClosedKey(t *testing.T) {
	for _, fixture := range []struct {
		name              string
		seconds, firstEnd int64
		size              uint32
	}{
		{"nearby closed key", 15, 7960, 100},
		{"short open tail", 7, 7000, 100},
		{"too many bytes", 15, 4000, 400000},
		{"long all-open input", 55, 16000, 100},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			v := &media.Track{Type: "video", Codec: "avc1", Timescale: 25, LegacyTiming: true, Duration: fixture.seconds * 25}
			for i := int64(0); i < v.Duration; i++ {
				pts := i + 2
				if i >= 99 && (i < 199 || fixture.seconds == 55) {
					switch i % 100 {
					case 99:
						pts++
					case 0:
						pts--
					}
				}
				v.Samples = append(v.Samples, media.Sample{DTS: i, PTS: pts, Duration: 1, Size: fixture.size, Keyframe: i == 0 || i%100 == 99})
			}
			plan := alignedPlan(t, v)
			if plan[0].EndMS != fixture.firstEnd {
				t.Fatalf("unexpected open GOP policy: %+v", plan)
			}
			for _, s := range plan {
				if s.DurationMS() > 16000 {
					t.Errorf("unbounded segment %+v", s)
				}
			}
		})
	}
}

func TestDelayedAudioOnlyHasNoDroppedTail(t *testing.T) {
	a := &media.Track{Type: "audio", Timescale: 1000, LegacyTiming: true, Duration: 13400}
	for d := int64(400); d < 13400; d += 20 {
		a.Samples = append(a.Samples, media.Sample{DTS: d, PTS: d, Duration: 20})
	}
	plan := alignedPlan(t, a)
	if plan[len(plan)-1].EndMS != 13400 || plan[0].EndMS != 4000 {
		t.Fatalf("delayed audio timeline: %+v", plan)
	}
}
