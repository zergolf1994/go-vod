package segmenter

import (
	"errors"
	"go-vod/internal/media"
	"math"
)

// buildAccurate follows segmenter_get_segment_durations_accurate: accumulate
// frame durations in the main track's timescale, skip empty aligned slots, and
// preserve each original nominal segment number.
func buildAccurate(m *media.Movie, o Options) ([]media.Segment, bool, error) {
	var main *media.Track
	for _, t := range m.Tracks {
		if t.Type == "video" {
			main = t
			break
		}
		if main == nil && t.Type == "audio" {
			main = t
		}
	}
	if main == nil || main.Timescale == 0 || len(main.Samples) == 0 {
		return nil, false, nil
	}
	estimate := o
	estimate.Accurate = false
	estimate.AlignToKeyframes = false
	estimate.KeyframeTimesMS = nil
	estimate.Live = false
	nominal, err := buildFlat(m, estimate)
	if err != nil {
		return nil, true, err
	}
	if len(nominal) == 0 {
		return []media.Segment{}, true, nil
	}
	count := len(nominal)
	aligned := o.AlignToKeyframes && main.Type == "video"
	if aligned && main.LegacyTiming {
		segments, err := alignedVideo(m, main, o, nominal)
		return segments, true, err
	}
	out := make([]media.Segment, 0, count)
	var accum, start int64
	// A positive edit or track shift moves the keyframes and the video tail
	// on the same DTS clock that SamplesInSegment uses for extraction.
	if main.LegacyTiming && main.Samples[0].DTS > 0 {
		accum = main.Samples[0].DTS
	}
	index := 0
	// The next cut changes only when a nominal slot is consumed. Long
	// sources have far more frames than slots.
	target := media.RescaleRound(nominal[0].EndMS, 1000, main.Timescale)
	emit := func(end int64) {
		if end > start {
			out = append(out, media.Segment{Index: nominal[index].Index, Timescale: main.Timescale, Start: start, Duration: end - start, StartMS: media.RescaleRound(start, main.Timescale, 1000), EndMS: media.RescaleRound(end, main.Timescale, 1000)})
		}
		start = end
		index++
		if index < count {
			target = media.RescaleRound(nominal[index].EndMS, 1000, main.Timescale)
		}
	}
	for i := range main.Samples {
		s := &main.Samples[i]
		// Never split before the first frame, even after a long initial delay.
		for i > 0 && index+1 < count && accum >= target && (!aligned || s.Keyframe) {
			emit(accum)
		}
		if accum > math.MaxInt64-int64(s.Duration) {
			return nil, true, errors.New("frame timeline overflow")
		}
		accum += int64(s.Duration)
	}
	// A longer audio track may require a tail after the main video track.
	// With keyframe alignment C keeps the video's actual tail instead.
	total := media.RescaleRound(m.Duration, m.Timescale, main.Timescale)
	if accum < total && !aligned {
		for index+1 < count && accum < total {
			end := target
			if end > total {
				end = total
			}
			if end < accum {
				end = accum
			}
			accum = end
			emit(end)
		}
		accum = total
	}
	if index < count {
		emit(accum)
	}
	if len(out) > 0 && out[len(out)-1].EndMS < m.DurationMS() {
		out[len(out)-1].ReadEndMS = m.DurationMS()
	}
	return out, true, nil
}
