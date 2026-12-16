// Package segmenter builds integer-millisecond segment timelines.
package segmenter

import (
	"errors"
	"fmt"
	"go-vod/internal/media"
	"math"
	"sort"
	"time"
)

type Options struct {
	DurationPolicy         string // max (default) or min selected source track duration
	Accurate               bool   // manifest boundaries follow complete decoded frames
	DurationMS             int64
	BootstrapMS            []int64
	KeyframeTimesMS        []int64
	AlignToKeyframes       bool
	LastSegmentPolicy      string // last_short (default), last_long, last_rounded
	StartIndex             int
	Discontinuities        []int64
	Live                   bool
	FirstClipTimeMS        int64 // Unix milliseconds
	SegmentBaseTimeMS      int64 // stable absolute segment origin; zero means relative
	FirstClipStartOffsetMS int64
	LiveWindowMS           int64
	Now                    time.Time
	PresentationEndMS      int64
	MaxSegments            int
}

// BuildManifest implements the legacy metadata-only estimate mode separately
// from request extraction, which still needs actual random-access boundaries.
func BuildManifest(m *media.Movie, o Options) ([]media.Segment, error) {
	if !o.Accurate && len(o.KeyframeTimesMS) == 0 {
		o.AlignToKeyframes = false
	}
	return Build(m, o)
}

// Build creates stable segment numbers before applying a moving live window.
// Alignment advances boundaries to video random-access samples and never emits
// zero-length segments when several nominal boundaries lie inside one GOP.
func Build(m *media.Movie, o Options) ([]media.Segment, error) {
	if o.MaxSegments <= 0 {
		o.MaxSegments = 100_000
	}
	if o.FirstClipTimeMS < 0 || o.SegmentBaseTimeMS < 0 || o.FirstClipStartOffsetMS < 0 {
		return nil, errors.New("negative timeline origin")
	}
	if m != nil && len(m.Parts) > 0 && (len(o.Discontinuities) > 0 || !media.CompatibleCodecs(m) || hasGaps(m)) {
		var all []media.Segment
		next := o.StartIndex
		if next == 0 {
			next = 1
		}
		for i, p := range m.Parts {
			if p.Movie == nil || p.StartMS < 0 || p.EndMS <= p.StartMS || o.FirstClipTimeMS > math.MaxInt64-p.StartMS {
				return nil, errors.New("invalid part timeline")
			}
			clip := *p.Movie
			clip.Parts = nil
			clip.Duration = media.Rescale(p.EndMS-p.StartMS, 1000, clip.Timescale)
			po := o
			// C uses metadata estimates for explicitly timed playlists.
			po.Accurate = false
			po.Live = false
			po.Discontinuities = nil
			po.StartIndex = next
			po.FirstClipTimeMS = o.FirstClipTimeMS + p.StartMS
			po.KeyframeTimesMS = nil
			for _, k := range o.KeyframeTimesMS {
				if k >= p.StartMS && k < p.EndMS {
					po.KeyframeTimesMS = append(po.KeyframeTimesMS, k-p.StartMS)
				}
			}
			if i > 0 {
				po.FirstClipStartOffsetMS = 0
			}
			part, e := buildFlat(&clip, po)
			if e != nil {
				return nil, e
			}
			if i > 0 && o.SegmentBaseTimeMS > 0 && len(part) > 0 && part[0].Index < next {
				return nil, errors.New("timing gap smaller than segment duration with absolute segment base")
			}
			for j := range part {
				part[j].StartMS += p.StartMS
				part[j].EndMS += p.StartMS
				if part[j].ReadEndMS > 0 {
					part[j].ReadEndMS += p.StartMS
				}
				if j == 0 && i > 0 {
					part[j].Discontinuity = true
				}
			}
			if len(part) > 0 {
				next = part[len(part)-1].Index + 1
			}
			all = append(all, part...)
			if len(all) > o.MaxSegments {
				return nil, errors.New("segment count limit exceeded")
			}
		}
		return liveWindow(all, m.DurationMS(), o), nil
	}
	return buildFlat(m, o)
}
func hasGaps(m *media.Movie) bool {
	last := int64(0)
	for _, p := range m.Parts {
		if p.StartMS > last {
			return true
		}
		last = p.EndMS
	}
	return false
}
func buildFlat(m *media.Movie, o Options) ([]media.Segment, error) {
	if m == nil {
		return nil, errors.New("nil movie")
	}
	var policyErr error
	m, policyErr = ApplyDurationPolicy(m, o.DurationPolicy)
	if policyErr != nil {
		return nil, policyErr
	}
	total := m.DurationMS()
	if total <= 0 {
		return nil, errors.New("empty media timeline")
	}
	if o.DurationMS == 0 {
		o.DurationMS = 10000
	}
	if o.DurationMS < 0 {
		return nil, errors.New("negative segment duration")
	}
	if o.StartIndex == 0 {
		o.StartIndex = 1
	}
	if o.StartIndex < 1 {
		return nil, errors.New("segment index must be positive")
	}
	if o.MaxSegments <= 0 {
		o.MaxSegments = 100_000
	}
	if o.LastSegmentPolicy == "" {
		o.LastSegmentPolicy = "last_short"
	}
	switch o.LastSegmentPolicy {
	case "last_short", "last_long", "last_rounded":
	default:
		return nil, fmt.Errorf("invalid last segment policy %q", o.LastSegmentPolicy)
	}
	for _, v := range o.BootstrapMS {
		if v <= 0 {
			return nil, errors.New("bootstrap durations must be positive")
		}
	}
	if o.Accurate && len(m.Parts) == 0 && len(o.Discontinuities) == 0 && !o.Live && o.SegmentBaseTimeMS == 0 && o.FirstClipStartOffsetMS == 0 {
		if out, ok, err := buildAccurate(m, o); ok || err != nil {
			return out, err
		}
	}
	keys := []int64{}
	if o.AlignToKeyframes {
		if len(o.KeyframeTimesMS) > 0 {
			keys = append(keys, o.KeyframeTimesMS...)
		} else {
			for _, t := range m.Tracks {
				if t.Type != "video" {
					continue
				}
				for _, s := range t.Samples {
					if s.Keyframe {
						ts := s.PTS
						if t.LegacyTiming {
							ts = s.DTS
						}
						ms := media.Rescale(ts, t.Timescale, 1000)
						if ms > 0 && ms < total {
							keys = append(keys, ms)
						}
					}
				}
				break
			}
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	}
	discs := append([]int64(nil), o.Discontinuities...)
	sort.Slice(discs, func(i, j int) bool { return discs[i] < discs[j] })
	for _, d := range discs {
		if d <= 0 || d >= total {
			return nil, errors.New("discontinuity outside timeline")
		}
	}
	boundaries := []int64{0}
	nominal := int64(0)
	slot := 0
	scheduleOffset := int64(0)
	headIncomplete := false
	if o.SegmentBaseTimeMS > 0 {
		offset := o.FirstClipTimeMS - o.SegmentBaseTimeMS
		scheduleOffset = offset
		if offset < 0 {
			return nil, errors.New("first clip precedes segment base")
		}
		remaining := offset
		for slot < len(o.BootstrapMS) && remaining >= o.BootstrapMS[slot] {
			remaining -= o.BootstrapMS[slot]
			slot++
		}
		if slot == len(o.BootstrapMS) {
			slot += int(remaining / o.DurationMS)
			remaining %= o.DurationMS
		}
		nominal = -remaining
		o.StartIndex = slot + 1
		headIncomplete = remaining > 0 && o.FirstClipStartOffsetMS > 0
	} else if o.FirstClipStartOffsetMS > 0 {
		scheduleOffset = o.FirstClipStartOffsetMS
		remaining := o.FirstClipStartOffsetMS % o.DurationMS
		nominal = -remaining
		headIncomplete = remaining > 0
	}
	if scheduleOffset > math.MaxInt64-total || o.StartIndex > math.MaxInt-o.MaxSegments || scheduleSlot(scheduleOffset+total, o.BootstrapMS, o.DurationMS) > math.MaxInt-o.StartIndex {
		return nil, errors.New("segment index or timeline overflow")
	}
	iterations := 0
	for nominal < total {
		iterations++
		if iterations > o.MaxSegments {
			return nil, errors.New("nominal segment count limit exceeded")
		}
		if len(boundaries) > o.MaxSegments {
			return nil, errors.New("segment count limit exceeded")
		}
		duration := o.DurationMS
		if slot < len(o.BootstrapMS) {
			duration = o.BootstrapMS[slot]
		}
		slot++
		if nominal > math.MaxInt64-duration {
			return nil, errors.New("segment timeline overflow")
		}
		nominal += duration
		if nominal >= total {
			break
		}
		if slot >= len(o.BootstrapMS) {
			remaining := total - nominal
			if o.LastSegmentPolicy == "last_long" && remaining < o.DurationMS {
				break
			}
			if o.LastSegmentPolicy == "last_rounded" && remaining < o.DurationMS/2 {
				break
			}
		}
		boundary := nominal
		if o.AlignToKeyframes && len(keys) > 0 {
			i := sort.Search(len(keys), func(i int) bool { return keys[i] >= boundary })
			if i == len(keys) {
				break
			}
			boundary = keys[i]
		}
		if boundary > boundaries[len(boundaries)-1] && boundary < total {
			boundaries = append(boundaries, boundary)
		}
	}
	boundaries = append(boundaries, discs...)
	boundaries = append(boundaries, total)
	sort.Slice(boundaries, func(i, j int) bool { return boundaries[i] < boundaries[j] })
	unique := boundaries[:0]
	for _, v := range boundaries {
		if len(unique) == 0 || v != unique[len(unique)-1] {
			unique = append(unique, v)
		}
	}
	boundaries = unique
	if len(boundaries)-1 > o.MaxSegments {
		return nil, errors.New("segment count limit exceeded")
	}
	available := total
	windowStart := int64(0)
	if o.Live {
		now := o.Now
		if now.IsZero() {
			now = time.Now()
		}
		available = now.UnixMilli() - o.FirstClipTimeMS
		if available < 0 {
			return []media.Segment{}, nil
		}
		if available > total {
			available = total
		}
		if o.PresentationEndMS > 0 && now.UnixMilli() >= o.PresentationEndMS {
			available = total
		}
		if o.LiveWindowMS > 0 {
			windowStart = available - o.LiveWindowMS
		}
	}
	out := make([]media.Segment, 0, len(boundaries)-1)
	baseSlot := scheduleSlot(scheduleOffset, o.BootstrapMS, o.DurationMS)
	for i := 0; i < len(boundaries)-1; i++ {
		s := media.Segment{Index: o.StartIndex + i, StartMS: boundaries[i], EndMS: boundaries[i+1]}
		if o.AlignToKeyframes {
			s.Index = o.StartIndex + scheduleSlot(scheduleOffset+s.StartMS, o.BootstrapMS, o.DurationMS) - baseSlot
			if len(out) > 0 && s.Index <= out[len(out)-1].Index {
				s.Index = out[len(out)-1].Index + 1
			}
		}
		j := sort.Search(len(discs), func(j int) bool { return discs[j] >= s.StartMS })
		s.Discontinuity = j < len(discs) && discs[j] == s.StartMS
		if headIncomplete && i == 0 {
			continue
		}
		if o.Live && (s.EndMS > available || s.EndMS <= windowStart) {
			continue
		}
		out = append(out, s)
	}
	return out, nil
}

func scheduleSlot(ms int64, bootstrap []int64, duration int64) int {
	slot := 0
	for _, d := range bootstrap {
		if ms < d {
			return slot
		}
		ms -= d
		slot++
	}
	if duration <= 0 {
		return slot
	}
	return slot + int(ms/duration)
}

func liveWindow(segments []media.Segment, total int64, o Options) []media.Segment {
	if !o.Live {
		return segments
	}
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	available := now.UnixMilli() - o.FirstClipTimeMS
	if available < 0 {
		return []media.Segment{}
	}
	if available > total {
		available = total
	}
	if o.PresentationEndMS > 0 && now.UnixMilli() >= o.PresentationEndMS {
		available = total
	}
	windowStart := int64(0)
	if o.LiveWindowMS > 0 {
		windowStart = available - o.LiveWindowMS
	}
	out := segments[:0]
	for _, s := range segments {
		if s.EndMS <= available && s.EndMS > windowStart {
			out = append(out, s)
		}
	}
	return out
}

func Find(segments []media.Segment, index int) (media.Segment, bool) {
	for _, s := range segments {
		if s.Index == index {
			return s, true
		}
	}
	return media.Segment{}, false
}
