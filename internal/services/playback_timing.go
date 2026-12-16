package services

import (
	"fmt"
	"math"
	"sort"

	"go-vod/internal/media"
	"go-vod/internal/segmenter"
)

// Preserve the relative shift even when picture and audio are requested
// as separate renditions. Truncating a negative video offset at DTS zero
// would discard the first IDR and start the following cuts inside each GOP.
func playbackShifts(shift map[string]int64) (map[string]int64, error) {
	if len(shift) == 0 {
		return shift, nil
	}
	// This is the same one-million-second presentation limit as the MP4 reader.
	const limitMS = 1_000_000 * 1000
	origin := int64(0)
	for _, ms := range shift {
		if ms < -limitMS || ms > limitMS {
			return nil, fmt.Errorf("%w: time shift exceeds presentation limit", ErrBadRequest)
		}
		origin = min(origin, ms)
	}
	if origin == 0 {
		return shift, nil
	}
	out := make(map[string]int64, 3)
	for _, kind := range []string{"v", "a", "s"} {
		out[kind] = shift[kind] - origin
		if out[kind] > limitMS {
			return nil, fmt.Errorf("%w: relative time shift exceeds presentation limit", ErrBadRequest)
		}
	}
	return out, nil
}

// alignHLSTails changes only the per-request track header/slice. Never
// change the source index, explicit clip boundaries or standalone audio.
// Legacy edit-list parsing moves DTS but keeps the old mdhd duration.
func alignHLSTails(m *media.Movie) {
	if m.DurationExplicit || len(m.Parts) != 0 {
		return
	}
	var video *media.Track
	for _, tr := range m.Tracks {
		if len(tr.Samples) == 0 || tr.Timescale == 0 {
			continue
		}
		if tr.Type == "video" && video == nil {
			video = tr
		}
		if tr.Type != "video" && tr.Type != "audio" {
			continue
		}
		last := tr.Samples[len(tr.Samples)-1]
		if tr.Samples[0].DTS > 0 && last.DTS <= math.MaxInt64-int64(last.Duration) {
			tr.Duration = last.DTS + int64(last.Duration)
		}
	}
	if video == nil {
		return
	}
	for _, audio := range m.Tracks {
		if audio.Type != "audio" || len(audio.Samples) == 0 || audio.Timescale == 0 || !audio.SortedDTS {
			continue
		}
		// Preserve ordinary encoder padding, short original tails and explicit
		// audio delays. A much longer audio track would otherwise be put in
		// the last video segment in its entirety, causing a frozen picture.
		delay := max(audio.Samples[0].DTS, int64(0))
		slack := int64(audio.Timescale) / 4
		last := video.Samples[len(video.Samples)-1]
		if last.DTS > math.MaxInt64-int64(last.Duration) {
			continue
		}
		decodeEnd := media.RescaleRound(last.DTS+int64(last.Duration), video.Timescale, audio.Timescale)
		if audio.Duration-delay-slack <= decodeEnd && video.Samples[0].Duration <= video.Timescale/4 {
			continue
		}
		end := media.RescaleRound(segmenter.VideoEnd(video), video.Timescale, audio.Timescale)
		if end <= 0 || audio.Duration-delay-slack <= end {
			continue
		}
		end += delay
		cut := sort.Search(len(audio.Samples), func(i int) bool { return audio.Samples[i].DTS >= end })
		audio.Samples = audio.Samples[:cut:cut]
		audio.Duration = end
	}
}

// Sample slices can refer to the shared metadata cache. Only copy the
// track being shifted and reject arithmetic wrapping at the packet end.
func retimeSamples(track *media.Track, ms int64) error {
	delta := media.Rescale(ms, 1000, track.Timescale)
	samples := append([]media.Sample(nil), track.Samples...)
	for i := range samples {
		s := &samples[i]
		if (delta > 0 && max(s.DTS, s.PTS) > math.MaxInt64-delta-int64(s.Duration)) ||
			(delta < 0 && min(s.DTS, s.PTS) < math.MinInt64-delta) {
			return fmt.Errorf("%w: shifted packet time overflow", ErrBadRequest)
		}
		s.DTS += delta
		s.PTS += delta
	}
	track.Samples = samples
	return nil
}
