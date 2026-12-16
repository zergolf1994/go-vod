package transform

import (
	"go-vod/internal/media"
	"math"
)

func thumbnailWindow(t *media.Track, offset, ahead, behind int64) (*media.Track, error) {
	if offset < 0 || ahead < 0 || behind < 0 || offset > math.MaxInt64-ahead || t.Timescale == 0 {
		return nil, ErrInvalid
	}
	start := offset - behind
	if start < 0 {
		start = 0
	}
	end := offset + ahead
	begin, last := -1, -1
	for i, s := range t.Samples {
		ts := s.DTS
		if !t.LegacyTiming {
			ts = s.PTS
		}
		ms := media.Rescale(ts, t.Timescale, 1000)
		if begin < 0 && s.Keyframe && ms >= start {
			begin = i
		}
		if begin >= 0 && s.DTS < media.Rescale(end, 1000, t.Timescale) {
			last = i + 1
		}
	}
	if begin < 0 || last <= begin {
		return nil, ErrNotFound
	}
	view := *t
	view.Samples = t.Samples[begin:last]
	return &view, nil
}
