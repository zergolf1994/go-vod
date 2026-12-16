package segmenter

import (
	"errors"
	"math"

	"go-vod/internal/media"
)

// VideoEnd is the end of a legacy video's presentation in track ticks.
// B-frame reordering can repeat a long first VFR interval in STTS. Use
// the last displayed frame of the final GOP and the last packet duration,
// capped by the decode duration (a zero-duration first packet is legal).
func VideoEnd(v *media.Track) int64 {
	if len(v.Samples) == 0 {
		return v.Duration
	}
	first := &v.Samples[0]
	last := &v.Samples[len(v.Samples)-1]
	end := last.DTS + int64(last.Duration)
	if !v.LegacyTiming || first.PTS < first.DTS || first.DTS < 0 {
		return end
	}
	latest := last.PTS
	for i := len(v.Samples) - 1; i >= 0; i-- {
		s := &v.Samples[i]
		latest = max(latest, s.PTS)
		if s.Keyframe {
			break
		}
	}
	delay := first.PTS - first.DTS
	if latest >= delay && latest-delay < last.DTS {
		end = latest - delay + int64(last.Duration)
	}
	return end
}

// An open GOP recovery point can be followed in decode order by pictures
// displayed before it. These still depend on the preceding GOP on seek.
func hasLeadingPictures(samples []media.Sample) bool {
	for i := 1; i < len(samples) && !samples[i].Keyframe; i++ {
		if samples[i].PTS < samples[0].PTS {
			return true
		}
	}
	return false
}

func alignedVideo(m *media.Movie, v *media.Track, o Options, nominal []media.Segment) ([]media.Segment, error) {
	first, last := &v.Samples[0], &v.Samples[len(v.Samples)-1]
	if last.DTS > math.MaxInt64-max(1, int64(last.Duration)) || first.DTS < 0 && first.PTS > math.MaxInt64+first.DTS {
		return nil, errors.New("frame timeline overflow")
	}
	videoEnd := VideoEnd(v)
	if videoEnd <= 0 {
		return nil, errors.New("empty video timeline")
	}
	total := media.RescaleRound(m.Duration, m.Timescale, v.Timescale)
	end := videoEnd
	if !m.DurationExplicit {
		// An intentional audio delay shifts its tail beyond the video's.
		// Keep it inside the last muxed segment without adding an empty cut.
		for _, a := range m.Tracks {
			if a.Type == "audio" && len(a.Samples) > 0 && a.Samples[0].DTS > 0 {
				end = max(end, min(total, media.RescaleRound(a.Duration, a.Timescale, v.Timescale)))
			}
		}
	}

	// The playlist, audio and subtitles follow presentation time. Video
	// extraction follows a separate half-open interval of decode timestamps.
	type cut struct {
		pts, dts int64
		bytes    uint64
	}
	start := cut{dts: first.DTS}
	out := make([]media.Segment, 0, len(nominal))
	slot := 0
	target := media.RescaleRound(nominal[0].EndMS, 1000, v.Timescale)
	emit := func(next cut) {
		out = append(out, media.Segment{
			Index: nominal[slot].Index, Timescale: v.Timescale, Start: start.pts, Duration: next.pts - start.pts,
			StartMS: media.RescaleRound(start.pts, v.Timescale, 1000), EndMS: media.RescaleRound(next.pts, v.Timescale, 1000),
			VideoStartDTS: start.dts, VideoEndDTS: next.dts, VideoTrackIndex: v.Index,
		})
		start = next
		for slot+1 < len(nominal) && target <= start.pts {
			slot++
			target = media.RescaleRound(nominal[slot].EndMS, 1000, v.Timescale)
		}
	}
	// Defer cuts on leading B pictures only while a nearby closed GOP or
	// the video tail can fit. Never merge an entire long open-GOP stream.
	limit := media.RescaleRound(min(o.DurationMS, 4000)*4, 1000, v.Timescale)
	tooLarge := func(next cut) bool {
		return next.pts-start.pts > limit || next.bytes-start.bytes > 32<<20
	}
	var pending cut
	var bytes uint64
	delay := max(first.PTS-first.DTS, 0)
	for i := range v.Samples {
		s := &v.Samples[i]
		before := bytes
		bytes += uint64(s.Size)
		if i == 0 || !s.Keyframe || s.DTS <= v.Samples[i-1].DTS || s.PTS < delay || slot+1 >= len(nominal) {
			continue
		}
		next := cut{pts: s.PTS - delay, dts: s.DTS, bytes: before}
		if next.pts < target || next.pts <= start.pts || next.pts >= videoEnd || next.dts <= start.dts {
			continue
		}
		if pending.pts != 0 && tooLarge(next) {
			emit(pending)
			pending = cut{}
			if next.pts < target || next.pts <= start.pts || slot+1 >= len(nominal) {
				continue
			}
		}
		if !tooLarge(next) && hasLeadingPictures(v.Samples[i:]) {
			pending = next
			continue
		}
		emit(next)
		pending = cut{}
	}
	tail := cut{pts: end, dts: last.DTS + max(1, int64(last.Duration)), bytes: bytes}
	if pending.pts != 0 && tooLarge(tail) {
		emit(pending)
	}
	emit(tail)
	if out[len(out)-1].EndMS < m.DurationMS() {
		out[len(out)-1].ReadEndMS = m.DurationMS()
	}
	return out, nil
}
