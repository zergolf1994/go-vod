package media

import (
	"slices"
	"testing"
)

func TestOrderedDecodeWindowMatchesLinearScan(t *testing.T) {
	tr := &Track{Type: "video", Index: 4, Timescale: 1000, LegacyTiming: true}
	for i := int64(-2); i < 20; i++ {
		tr.Samples = append(tr.Samples, Sample{DTS: i / 2, PTS: i, Duration: 1})
	}
	for _, seg := range []Segment{
		{StartMS: -2, EndMS: 0},
		{StartMS: 0, EndMS: 4},
		{StartMS: 3, EndMS: 3},
		{StartMS: 5, EndMS: 4},
		{StartMS: 8, EndMS: 9, ReadEndMS: 10},
		{StartMS: 10, EndMS: 11},
		{Timescale: 100, Start: 0, Duration: 1, VideoTrackIndex: 4, VideoStartDTS: 0, VideoEndDTS: 1},
		{Timescale: 100, Start: 0, Duration: 1, VideoTrackIndex: 3, VideoStartDTS: 0, VideoEndDTS: 1},
	} {
		tr.SortedDTS = false
		want := SamplesInSegment(tr, seg)
		tr.SortedDTS = true
		got := SamplesInSegment(tr, seg)
		if !slices.EqualFunc(got, want, func(a, b Sample) bool { return a.DTS == b.DTS && a.PTS == b.PTS }) {
			t.Fatalf("incorrect window %+v", seg)
		}
		m := &Movie{Tracks: []*Track{tr}}
		if err := ValidateSegment(m, seg, len(want)); err != nil {
			t.Fatalf("unexpected limit on %+v: %v", seg, err)
		}
		if len(want) > 1 && ValidateSegment(m, seg, len(want)-1) == nil {
			t.Fatalf("limit ignored on %+v", seg)
		}
		if len(got) > 0 {
			got[0].PTS = 1000
			if SamplesInSegment(tr, seg)[0].PTS != want[0].PTS {
				t.Fatal("caller can mutate metadata through the window")
			}
		}
	}
}

func TestConcatDisablesOrderedLookupOnDecodeOverlap(t *testing.T) {
	movie := func(first int64) *Movie {
		v := &Track{Type: "video", Timescale: 1000, LegacyTiming: true, SortedDTS: true, Duration: 1000, Samples: []Sample{{DTS: first, Duration: 100}}}
		return &Movie{Timescale: 1000, Duration: 1000, Tracks: []*Track{v}}
	}
	m, err := Concat([]*Movie{movie(950), movie(-120)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	v := m.Tracks[0]
	if v.SortedDTS {
		t.Fatal("unsafe binary search on overlapping decode intervals")
	}
	got := SamplesInSegment(v, Segment{StartMS: 850, EndMS: 900})
	if len(got) != 1 || got[0].DTS != 880 {
		t.Fatalf("missing sample in fallback scan %+v", got)
	}
}
