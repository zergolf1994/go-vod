package services

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"

	"go-vod/internal/mapping"
	"go-vod/internal/media"
	"go-vod/internal/segmenter"
)

// Inspect every rendition before applying URL selectors. A player can request
// the audio playlist before the video, or seek directly to an audio segment.
// Explicitly authored timelines, live windows and adaptive sets keep their clocks.
func (e *Engine) gapSources(ctx context.Context, s *mapping.Set, req mapping.Request, r *Result) ([]sourceView, error) {
	if !e.Config.HLSSkipGaps || req.Protocol != "hls" || req.Speed != 1 || len(req.Sources) != 1 ||
		req.HasClipFrom || req.HasClipTo || req.ClipFrom != 0 || req.ClipTo != 0 || len(req.Shift) != 0 ||
		s.PlaylistType == "live" || s.PlaylistType == "event" || s.ClipFrom != 0 || s.ClipTo != 0 ||
		len(s.Sequences) == 0 || len(s.Sequences) > 8 || len(s.Durations)+len(s.ClipTimes)+len(s.Notifications) != 0 ||
		s.FirstClipTime != 0 || s.FirstClipStartOffset != 0 || s.SegmentBaseTime != 0 {
		return nil, nil
	}
	for _, seq := range s.Sequences {
		if len(seq.Clips) != 1 {
			return nil, nil
		}
		c := seq.Clips[0]
		if c.Type != "source" || c.Path == "empty" || c.ClipFrom != 0 || c.ClipTo != 0 || c.EncryptionKey != "" ||
			len(c.KeyFrameDurations)+len(c.Notifications) != 0 || c.FirstKeyFrameOffset != 0 {
			return nil, nil
		}
	}
	var keyParts []string
	inputs := make([]*openedSource, len(s.Sequences))
	hasText := false
	for i, seq := range s.Sequences {
		c := seq.Clips[0]
		input, err := e.openSource(ctx, c, r)
		if err != nil {
			return nil, err
		}
		hasText = hasText || input.subtitle != ""
		inputs[i] = input
		keyParts = append(keyParts, input.identity, c.Tracks)
	}
	if hasText {
		views := make([]sourceView, len(inputs))
		for i, o := range inputs {
			r.sourceIndex = nil
			m, err := e.readOpened(ctx, s.Sequences[i].Clips[0], 0, r, o)
			if err != nil {
				return nil, err
			}
			views[i] = sourceView{m, r.sourceIndex}
		}
		return views, nil
	}
	raw, _ := json.Marshal(keyParts)
	key := fmt.Sprintf("hls-gaps:%d:%t:%x", e.Config.HLSGapThresholdMS, e.Config.HLSMPEGTSAlignPTS, sha256.Sum256(raw))
	r.addIdentity(key)
	return e.metadataGroup(ctx, inputs, key, r.Cacheable, r.readOnly, s)
}

// A hole occupies distinct positions on the two clocks when a B-frame is
// decoded after a reference picture displayed on the far side of the hole.
type clockGap struct {
	decodeIndex int
	firstPTS    int64
	start       int64 // first missing presentation tick relative to the stream origin
	length      int64
	total       int64 // cumulative removal, never rounded per segment
}

func videoGaps(ctx context.Context, v *media.Track, thresholdMS int64, align bool) ([]clockGap, error) {
	x := v.Samples
	if len(x) < 8 || v.Timescale == 0 || !v.SortedDTS || x[0].DTS < 0 || x[0].PTS < x[0].DTS {
		return nil, nil
	}
	limit := int64(v.Timescale) * 1_000_000
	if x[0].PTS > limit || v.InitialPTSDelay > limit {
		return nil, nil
	}
	threshold := (thresholdMS*int64(v.Timescale) + 999) / 1000
	var gaps []clockGap
	var removed int64
	for i := 1; i < len(x); i++ {
		if i%8192 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if x[i].DTS < x[i-1].DTS || x[i].DTS > limit || x[i].PTS > limit || x[i].PTS < x[i].DTS {
			return nil, nil
		}
		dt := x[i].DTS - x[i-1].DTS
		if dt <= threshold || i < 4 || i+3 >= len(x) {
			continue
		}
		// Require a steady cadence on both sides. A slow clock, ordinary VFR
		// jitter or a rate change must not be mistaken for missing content.
		var around [6]int64
		for j := 0; j < 3; j++ {
			around[j] = x[i-1-j].DTS - x[i-2-j].DTS
			around[j+3] = x[i+j+1].DTS - x[i+j].DTS
		}
		slices.Sort(around[:])
		step := around[3]
		if step < 1 || around[5]-around[0] > max(1, step/10) || dt < 3*step || dt-step < threshold {
			continue
		}
		if len(gaps) >= 4096 || step > math.MaxUint32 {
			return nil, nil
		}
		removed += dt - step
		gaps = append(gaps, clockGap{decodeIndex: i, length: dt - step, total: removed})
	}
	if len(gaps) == 0 || removed >= v.Duration {
		return nil, nil
	}
	// Sort only timestamps, only on a cold index that actually has candidates.
	// Verify both the presence and size of each hole in display order.
	pts := make([]int64, len(x))
	for i := range x {
		pts[i] = x[i].PTS
	}
	slices.Sort(pts)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	delay := int64(0)
	if !v.PresentationEdit && (align || v.AlignEditPTS) {
		delay = max(v.InitialPTSDelay, 0)
		if delay == 0 {
			delay = x[0].PTS - x[0].DTS
		}
	}
	for k := range gaps {
		g := &gaps[k]
		n := g.decodeIndex
		diff := x[n].DTS - x[n-1].DTS
		// Match the nearest hole, not just the first one of the right
		// length. Equal periodic gaps may share the same search window.
		best := 33
		ambiguous := false
		for j := max(1, n-32); j < min(len(pts), n+33); j++ {
			if abs64(pts[j]-pts[j-1]-diff) > 1 {
				continue
			}
			distance := max(j-n, n-j)
			if distance == best {
				ambiguous = true
			} else if distance < best {
				best, ambiguous = distance, false
				g.firstPTS = pts[j]
			}
		}
		if ambiguous || g.firstPTS == 0 {
			return nil, nil
		}
		g.start = g.firstPTS - delay - g.length
		if g.start < 0 || k > 0 && g.start <= gaps[k-1].start+gaps[k-1].length {
			return nil, nil
		}
	}
	// Validate the new composition offsets before modifying a single packet.
	for i := range x {
		if i%8192 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		d, p := compactedClocks(x[i], i, gaps)
		if p < d || d < 0 || p-d > math.MaxUint32 {
			return nil, nil
		}
	}
	return gaps, nil
}

func compactedClocks(s media.Sample, i int, gaps []clockGap) (int64, int64) {
	d, p := s.DTS, s.PTS
	if n := sort.Search(len(gaps), func(j int) bool { return gaps[j].decodeIndex > i }); n > 0 {
		d -= gaps[n-1].total
	}
	if n := sort.Search(len(gaps), func(j int) bool { return gaps[j].firstPTS > p }); n > 0 {
		p -= gaps[n-1].total
	}
	return d, p
}

// For continuous AAC, discard whole access units. Round the total number
// of samples removed, never each gap in isolation. This bounds the timing
// change relative to the picture to half an AAC frame even after many cuts.
type audioCut struct {
	first, resume int
	total         int64
}

func audioCuts(ctx context.Context, a, v *media.Track, gaps []clockGap) ([]audioCut, bool) {
	x := a.Samples
	if a.Timescale == 0 || !a.SortedDTS || len(x) < 3 || a.Codec != "mp4a" || x[0].DTS < 0 {
		return nil, false
	}
	scale := func(t int64) int64 { return media.RescaleRound(t, v.Timescale, a.Timescale) }
	const step int64 = 1024
	if a.SampleRate != a.Timescale {
		return nil, false
	}
	total := scale(gaps[len(gaps)-1].total)
	tail := x[len(x)-1]
	if tail.DTS > int64(a.Timescale)*1_000_000 || tail.Duration > uint32(step) {
		return nil, false
	}
	distance := scale(segmenter.VideoEnd(v)) - (tail.DTS + int64(tail.Duration))
	tolerance := min(int64(a.Timescale)/8, total/3)
	compact := abs64(distance-total) <= tolerance
	if !compact && abs64(distance) > tolerance {
		return nil, false
	}
	// An audio timestamp jump matching a video hole already represents
	// missing samples. Keep the access unit before it, including priming.
	var jumps []int
	for i := range x {
		if i%8192 == 0 && ctx.Err() != nil {
			return nil, false
		}
		if x[i].PTS != x[i].DTS {
			return nil, false
		}
		if i == 0 {
			continue
		}
		dt := x[i].DTS - x[i-1].DTS
		if dt == step {
			continue
		}
		if compact || dt < step || len(jumps) >= len(gaps) {
			return nil, false
		}
		jumps = append(jumps, i)
	}
	if compact {
		return nil, true
	}
	var cuts []audioCut
	var removed int64
	var prev int
	for _, g := range gaps {
		target := scale(g.total)
		begin := scale(g.start)
		var first, resume int
		if len(jumps) > 0 && abs64(x[jumps[0]-1].DTS+step-begin) <= 2*step {
			first = jumps[0]
			resume = first
			jumps = jumps[1:]
			removed += x[first].DTS - x[first-1].DTS - step
		} else {
			first = sort.Search(len(x), func(i int) bool { return x[i].DTS >= begin })
			frames := (target - removed + step/2) / step
			if frames <= 0 || frames >= int64(len(x)-first) {
				return nil, false
			}
			resume = first + int(frames)
			removed += frames * step
		}
		if first <= prev || resume >= len(x) || abs64(target-removed) > step/2 || abs64(x[resume].DTS-scale(g.start+g.length)) > 2*step {
			return nil, false
		}
		prev = resume
		cuts = append(cuts, audioCut{first, resume, removed})
	}
	if len(jumps) > 0 || removed >= a.Duration {
		return nil, false
	}
	return cuts, true
}

func applyAudioCuts(ctx context.Context, a *media.Track, cuts []audioCut) error {
	if len(cuts) == 0 {
		return nil
	}
	src := a.Samples
	out := src[:cuts[0].first]
	for k, c := range cuts {
		end := len(src)
		if k+1 < len(cuts) {
			end = cuts[k+1].first
		}
		out[len(out)-1].Duration = 1024
		for i, s := range src[c.resume:end] {
			if i%8192 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			s.DTS -= c.total
			s.PTS -= c.total
			out = append(out, s)
		}
	}
	clear(src[len(out):])
	a.Samples = out
	a.Duration -= cuts[len(cuts)-1].total
	return nil
}

// All views are freshly parsed and private here. If any track has an
// ambiguous time base, keep the entire group unchanged.
func compactTimeline(ctx context.Context, views []sourceView, threshold int64, align bool) error {
	var video *media.Track
	var audio []*media.Track
	for _, view := range views {
		for _, t := range view.movie.Tracks {
			if t.Encryption != nil {
				return nil
			}
			switch t.Type {
			case "video":
				if video != nil {
					return nil
				}
				video = t
			case "audio":
				audio = append(audio, t)
			default:
				return nil
			}
		}
	}
	if video == nil {
		return nil
	}
	// Keep the presentation origin used to cut audio in both HLS
	// containers. TS compensates this reorder delay in the mux clock,
	// fMP4 uses a media-time edit. Never undo an empty edit.
	if align && !video.PresentationEdit && !video.AlignEditPTS && len(video.Samples) > 0 && video.Samples[0].DTS == 0 &&
		video.InitialPTSDelay > 0 && video.InitialPTSDelay < video.Duration {
		video.FragmentEditDelay = video.InitialPTSDelay
	}
	gaps, err := videoGaps(ctx, video, threshold, align)
	if err != nil || len(gaps) == 0 {
		return err
	}
	edits := make([][]audioCut, len(audio))
	for i, a := range audio {
		cuts, ok := audioCuts(ctx, a, video, gaps)
		if !ok {
			return ctx.Err()
		}
		edits[i] = cuts
	}
	for i := range video.Samples {
		if i%8192 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		s := &video.Samples[i]
		s.DTS, s.PTS = compactedClocks(*s, i, gaps)
	}
	for _, g := range gaps {
		i := g.decodeIndex
		video.Samples[i-1].Duration = uint32(video.Samples[i].DTS - video.Samples[i-1].DTS)
	}
	video.Duration -= gaps[len(gaps)-1].total
	for i, a := range audio {
		if err := applyAudioCuts(ctx, a, edits[i]); err != nil {
			return err
		}
	}
	for _, view := range views {
		selectedDuration(view.movie)
	}
	return ctx.Err()
}
