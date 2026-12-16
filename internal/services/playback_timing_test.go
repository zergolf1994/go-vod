package services

import (
	"errors"
	"math"
	"testing"

	"go-vod/internal/mapping"
	"go-vod/internal/media"
	"go-vod/internal/segmenter"
)

func timingFixture(audioMS, audioDelay int64) *media.Movie {
	v := &media.Track{Type: "video", ID: 1, Index: 1, Timescale: 90000, Duration: 13 * 90000, LegacyTiming: true, SortedDTS: true}
	for i := 0; i < 325; i++ {
		dts := int64(i) * 3600
		v.Samples = append(v.Samples, media.Sample{DTS: dts, PTS: dts + 7200, Duration: 3600, Keyframe: i%25 == 0})
	}
	a := &media.Track{Type: "audio", ID: 2, Index: 1, Timescale: 48000, Duration: audioMS * 48, LegacyTiming: true, SortedDTS: true}
	for dts := int64(0); dts < a.Duration; dts += 1024 {
		start := dts + audioDelay*48
		a.Samples = append(a.Samples, media.Sample{DTS: start, PTS: start, Duration: uint32(min(1024, a.Duration-dts)), Keyframe: true})
	}
	return &media.Movie{Timescale: 1000, Duration: max(audioMS, 13000), Tracks: []*media.Track{v, a}}
}

func TestPlaybackShifts(t *testing.T) {
	for _, tc := range []struct {
		name             string
		request          map[string]int64
		videoMS, audioMS int64
	}{
		{"negative video", map[string]int64{"v": -120}, 0, 120},
		{"negative audio", map[string]int64{"a": -120}, 120, 0},
		{"both", map[string]int64{"v": -120, "a": 180}, 0, 300},
		{"positive audio", map[string]int64{"a": 120}, 0, 120},
		{"positive video", map[string]int64{"v": 120}, 120, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shifts, err := playbackShifts(tc.request)
			if err != nil {
				t.Fatal(err)
			}
			source := timingFixture(13021, 0)
			for _, sel := range []mapping.Selection{
				{Video: []uint32{1}, Audio: []uint32{1}},
				{Video: []uint32{1}},
				{Audio: []uint32{1}},
			} {
				m := selectMovie(source, sel)
				if err := applySequence(m, mapping.Sequence{}, shifts); err != nil {
					t.Fatal(err)
				}
				alignHLSTails(m)
				plan, err := segmenter.Build(m, segmenter.Options{DurationMS: 4000, AlignToKeyframes: true, Accurate: true})
				if err != nil || len(plan) != 4 {
					t.Fatalf("plan %v: %v", plan, err)
				}
				for _, tr := range m.Tracks {
					want := tc.videoMS
					if tr.Type == "audio" {
						want = tc.audioMS
					}
					if got := media.RescaleRound(tr.Samples[0].DTS, tr.Timescale, 1000); got != want {
						t.Fatalf("%s starts %d, expected %d", tr.Type, got, want)
					}
					n := 0
					for _, seg := range plan {
						packets := media.SamplesInSegment(tr, seg)
						if len(packets) == 0 || !packets[0].Keyframe {
							t.Fatalf("%s segment %d needs keyframe", tr.Type, seg.Index)
						}
						for _, s := range packets {
							if n >= len(tr.Samples) || tr.Samples[n].DTS != s.DTS {
								t.Fatalf("%s gap or duplicate at sample %d", tr.Type, n)
							}
							n++
						}
					}
					if n != len(tr.Samples) || n != len(source.Tracks[tr.ID-1].Samples) {
						t.Fatalf("%s decoded %d of %d packets", tr.Type, n, len(tr.Samples))
					}
					if source.Tracks[tr.ID-1].Samples[0].DTS != 0 {
						t.Fatal("mutated original samples")
					}
					if tr.Type == "audio" && want > 0 && plan[len(plan)-1].EndMS < 13021+want {
						t.Fatal("playlist omits shifted audio tail")
					}
				}
			}
		})
	}
	for _, offset := range []int64{math.MinInt64, math.MaxInt64} {
		if _, err := playbackShifts(map[string]int64{"v": offset}); !errors.Is(err, ErrBadRequest) {
			t.Fatalf("unsafe shift %d accepted", offset)
		}
	}
}

func TestAudioEditTail(t *testing.T) {
	m := timingFixture(13021, 178)
	alignHLSTails(m)
	plan, err := segmenter.Build(m, segmenter.Options{DurationMS: 4000, AlignToKeyframes: true, Accurate: true})
	if err != nil {
		t.Fatal(err)
	}
	a := m.Tracks[1]
	var got int
	for _, seg := range plan {
		got += len(media.SamplesInSegment(a, seg))
	}
	if got != len(a.Samples) || plan[len(plan)-1].EndMS != 13199 {
		t.Fatalf("got %d/%d, end %d", got, len(a.Samples), plan[len(plan)-1].EndMS)
	}
}

func TestLongAudioTrimOnlyMuxed(t *testing.T) {
	m := timingFixture(16521, 0)
	n := len(m.Tracks[1].Samples)
	muxed := selectMovie(m, mapping.Selection{Audio: []uint32{1}, Video: []uint32{1}})
	alignHLSTails(muxed)
	a := muxed.Tracks[1]
	last := a.Samples[len(a.Samples)-1]
	if a.Duration != 13000*48 || last.DTS >= a.Duration || last.DTS+1024 < a.Duration {
		t.Fatalf("invalid last audio packet %v for duration %d", last, a.Duration)
	}
	if len(m.Tracks[1].Samples) != n {
		t.Fatal("changed source index")
	}
	audio := selectMovie(m, mapping.Selection{Audio: []uint32{1}})
	alignHLSTails(audio)
	if len(audio.Tracks[0].Samples) != n || audio.Tracks[0].Duration != 16521*48 {
		t.Fatal("standalone audio was truncated")
	}
	m.DurationExplicit = true
	alignHLSTails(m)
	if len(m.Tracks[1].Samples) != n {
		t.Fatal("explicit duration modified")
	}
	short := timingFixture(13166, 0)
	alignHLSTails(short)
	if short.Tracks[1].Duration != 13166*48 {
		t.Fatal("clipped a normal short tail")
	}
}

func TestShiftOverflowLeavesSourceUnchanged(t *testing.T) {
	for _, tc := range []struct{ pts, offset int64 }{{math.MaxInt64 - 2, 2}, {math.MinInt64 + 1, -2}} {
		samples := []media.Sample{{DTS: 0, PTS: 0}, {DTS: tc.pts, PTS: tc.pts, Duration: 1}}
		tr := &media.Track{Timescale: 1000, Samples: samples}
		if err := retimeSamples(tr, tc.offset); !errors.Is(err, ErrBadRequest) || samples[0].PTS != 0 || tr.Samples[0].PTS != 0 {
			t.Fatal("unexpected shift result", err)
		}
	}
}
