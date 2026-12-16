package segmenter

import (
	"go-vod/internal/media"
	"math"
	"testing"
	"time"
)

func TestTimelineResourceLimits(t *testing.T) {
	m := &media.Movie{Timescale: 1000, Duration: 200000, Tracks: []*media.Track{{Type: "video", Timescale: 1000, Samples: []media.Sample{{PTS: 199999, Keyframe: true}}}}}
	if _, err := Build(m, Options{DurationMS: 1, AlignToKeyframes: true, MaxSegments: 100}); err == nil {
		t.Fatal("nominal alignment work limit ignored")
	}
	if _, err := Build(m, Options{DurationMS: 1000, StartIndex: math.MaxInt}); err == nil {
		t.Fatal("segment index overflow accepted")
	}
	if _, err := Build(m, Options{DurationMS: 1000, FirstClipTimeMS: math.MaxInt64, SegmentBaseTimeMS: 1}); err == nil {
		t.Fatal("absolute timeline overflow accepted")
	}
}

func TestPoliciesAndBootstrap(t *testing.T) {
	m := &media.Movie{Timescale: 1000, Duration: 25000}
	tests := []struct {
		policy string
		ends   []int64
	}{{"last_short", []int64{10000, 20000, 25000}}, {"last_long", []int64{10000, 25000}}, {"last_rounded", []int64{10000, 20000, 25000}}}
	for _, tt := range tests {
		s, e := Build(m, Options{DurationMS: 10000, LastSegmentPolicy: tt.policy})
		if e != nil {
			t.Fatal(e)
		}
		if len(s) != len(tt.ends) {
			t.Fatalf("%s segments %+v", tt.policy, s)
		}
		for i := range s {
			if s[i].EndMS != tt.ends[i] {
				t.Fatalf("%s end %d", tt.policy, s[i].EndMS)
			}
		}
	}
	s, e := Build(m, Options{DurationMS: 10000, BootstrapMS: []int64{1000, 3000, 5000}})
	if e != nil || len(s) != 5 || s[0].EndMS != 1000 || s[1].EndMS != 4000 || s[2].EndMS != 9000 {
		t.Fatalf("bootstrap %+v %v", s, e)
	}
}
func TestGOPAlignmentNoEmptySegments(t *testing.T) {
	m := &media.Movie{Timescale: 1000, Duration: 25000, Tracks: []*media.Track{{Type: "video", Timescale: 1000, Samples: []media.Sample{{DTS: -80, PTS: 0, Keyframe: true}, {DTS: 9920, PTS: 10000, Keyframe: true}, {DTS: 19920, PTS: 20000, Keyframe: true}}}}}
	s, e := Build(m, Options{DurationMS: 3000, AlignToKeyframes: true})
	if e != nil || len(s) != 3 {
		t.Fatalf("segments %+v %v", s, e)
	}
	if s[0].EndMS != 10000 || s[1].EndMS != 20000 || s[2].EndMS != 25000 {
		t.Fatalf("alignment %+v", s)
	}
}

func TestAlignedSegmentNumbersMatchLegacyOracle(t *testing.T) {
	m := &media.Movie{Timescale: 1000, Duration: 8000, Tracks: []*media.Track{{Type: "video", Timescale: 1000, Samples: []media.Sample{{PTS: 0, DTS: -80, Keyframe: true}, {PTS: 2000, DTS: 1920, Keyframe: true}, {PTS: 4000, DTS: 3920, Keyframe: true}, {PTS: 6000, DTS: 5920, Keyframe: true}}}}}
	segments, e := Build(m, Options{DurationMS: 1000, AlignToKeyframes: true})
	if e != nil {
		t.Fatal(e)
	}
	if len(segments) != 4 {
		t.Fatalf("%+v", segments)
	}
	for i, s := range segments {
		if s.Index != i*2+1 || s.StartMS != int64(i*2000) || s.EndMS != int64((i+1)*2000) {
			t.Fatalf("legacy sparse indices: %+v", segments)
		}
	}
}

func TestSparsePartsAndAbsoluteBase(t *testing.T) {
	clip := func(codec string) *media.Movie {
		return &media.Movie{Timescale: 1000, Duration: 15000, Tracks: []*media.Track{{Type: "video", Codec: codec, Timescale: 1000, Samples: []media.Sample{{Duration: 15000, Keyframe: true}}}}}
	}
	m, e := media.ConcatAt([]*media.Movie{clip("avc1"), clip("hvc1")}, []int64{15000, 15000}, []int64{0, 20000})
	if e != nil {
		t.Fatal(e)
	}
	s, e := Build(m, Options{DurationMS: 10000, Discontinuities: []int64{20000}, FirstClipTimeMS: 100000, SegmentBaseTimeMS: 95000})
	if e != nil {
		t.Fatal(e)
	}
	if len(s) != 4 || s[0].EndMS != 5000 || s[2].StartMS != 20000 || !s[2].Discontinuity {
		t.Fatalf("sparse segments %+v", s)
	}
	for _, seg := range s {
		if seg.StartMS >= 15000 && seg.StartMS < 20000 {
			t.Fatal("generated a gap segment")
		}
	}
}
func TestLiveStableIndicesAndDiscontinuity(t *testing.T) {
	m := &media.Movie{Timescale: 1000, Duration: 40000}
	s, e := Build(m, Options{DurationMS: 10000, StartIndex: 7, Live: true, FirstClipTimeMS: 100000, LiveWindowMS: 15000, Now: time.UnixMilli(125000), Discontinuities: []int64{20000}})
	if e != nil || len(s) != 1 || s[0].Index != 8 || s[0].StartMS != 10000 {
		t.Fatalf("live %+v %v", s, e)
	}
	s, e = Build(m, Options{DurationMS: 10000, Discontinuities: []int64{15000}})
	if e != nil || !s[2].Discontinuity {
		t.Fatalf("discontinuity %+v %v", s, e)
	}
}
