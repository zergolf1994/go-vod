package segmenter

import (
	"testing"

	"go-vod/internal/media"
)

func TestAlignedLegacyVideoPositiveDTS(t *testing.T) {
	for _, tc := range []struct {
		name     string
		offsetMS int64
	}{
		{"three-frame delay", 120},
		{"delay longer than a segment", 4120},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A positive edit or /shift/v120 changes timestamps, not frame durations.
			video := &media.Track{Type: "video", Timescale: 90000, LegacyTiming: true, Duration: 13 * 90000}
			for i := 0; i < 325; i++ {
				dts := tc.offsetMS*90 + int64(i)*3600
				video.Samples = append(video.Samples, media.Sample{
					DTS: dts, PTS: dts + 7200, Duration: 3600, Keyframe: i%25 == 0,
				})
			}
			movie := &media.Movie{Timescale: 1000, Duration: 13000, Tracks: []*media.Track{video}}
			plan, err := Build(movie, Options{DurationMS: 4000, StartIndex: 7, Accurate: true, AlignToKeyframes: true})
			if err != nil {
				t.Fatal(err)
			}
			if len(plan) == 0 || plan[0].Start != 0 || plan[0].Index != 7 {
				t.Fatalf("unexpected first segment: %+v", plan)
			}
			if tc.offsetMS == 120 {
				if len(plan) != 4 {
					t.Fatalf("expected four segments: %+v", plan)
				}
				for i, end := range []int64{4120, 8120, 12120, 13120} {
					if plan[i].Index != 7+i || plan[i].EndMS != end {
						t.Errorf("segment %d: got index %d end %d ms, want index %d end %d ms", i, plan[i].Index, plan[i].EndMS, 7+i, end)
					}
				}
			}
			count := 0
			for _, seg := range plan {
				frames := media.SamplesInSegment(video, seg)
				if len(frames) == 0 {
					t.Errorf("segment %d has no video frames", seg.Index)
					continue
				}
				if !frames[0].Keyframe {
					t.Errorf("segment %d starts on a non-keyframe at DTS %d", seg.Index, frames[0].DTS)
				}
				for _, frame := range frames {
					if count >= len(video.Samples) || frame.DTS != video.Samples[count].DTS {
						t.Fatalf("missing or repeated sample at frame %d", count)
					}
					count++
				}
			}
			if count != 325 {
				t.Errorf("extracted %d of 325 frames", count)
			}
		})
	}
}
