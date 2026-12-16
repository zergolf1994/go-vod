package media

import (
	"bytes"
	"errors"
	"fmt"
	"math"
)

// Concat preserves per-clip codec configuration and creates a shared timing
// index. Packet payloads continue to refer to their original source readers.
func Concat(movies []*Movie, durations []int64) (*Movie, error) {
	return ConcatAt(movies, durations, nil)
}

// ConcatAt also supports sparse timelines; starts are milliseconds relative to
// the presentation start. Overlapping clips are rejected rather than mixed.
func ConcatAt(movies []*Movie, durations, starts []int64) (*Movie, error) {
	if len(movies) == 0 {
		return nil, errors.New("empty concatenation")
	}
	if len(starts) != 0 && len(starts) != len(movies) {
		return nil, errors.New("clip start count mismatch")
	}
	if len(durations) != 0 && len(durations) != len(movies) {
		return nil, errors.New("clip duration count mismatch")
	}
	out := &Movie{Timescale: 1000, DurationExplicit: len(durations) > 0 || len(starts) > 0}
	destinations := map[string]*Track{}
	cursor := int64(0)
	for i, m := range movies {
		if m == nil || m.Timescale == 0 {
			return nil, errors.New("invalid concatenation clip")
		}
		duration := m.DurationMS()
		if len(durations) > 0 {
			duration = durations[i]
		}
		if duration <= 0 {
			return nil, errors.New("clip duration must be positive")
		}
		start := cursor
		if len(starts) > 0 {
			start = starts[i]
		}
		if start < cursor || start > math.MaxInt64-duration {
			return nil, errors.New("overlapping/overflowing clip timeline")
		}
		end := start + duration
		if len(m.Parts) > 0 {
			for _, p := range m.Parts {
				if p.StartMS >= duration {
					break
				}
				limit := p.EndMS
				if limit > duration {
					limit = duration
				}
				out.Parts = append(out.Parts, Part{StartMS: start + p.StartMS, EndMS: start + limit, Movie: p.Movie})
			}
		} else {
			out.Parts = append(out.Parts, Part{StartMS: start, EndMS: end, Movie: m})
		}
		counts := map[string]uint32{}
		for _, t := range m.Tracks {
			counts[t.Type]++
			index := t.Index
			if index == 0 {
				index = counts[t.Type]
			}
			key := fmt.Sprintf("%s:%d", t.Type, index)
			dest := destinations[key]
			if dest == nil {
				tt := *t
				tt.Index = index
				tt.Samples = nil
				tt.Duration = 0
				dest = &tt
				destinations[key] = dest
				out.Tracks = append(out.Tracks, dest)
			}
			shift := Rescale(start, 1000, dest.Timescale)
			for _, s := range t.Samples {
				if Rescale(s.DTS, t.Timescale, 1000) >= duration {
					break
				}
				ss := s
				if ss.Reader == nil {
					ss.Reader = t.Reader
				}
				ss.DTS = Rescale(s.DTS, t.Timescale, dest.Timescale) + shift
				ss.PTS = Rescale(s.PTS, t.Timescale, dest.Timescale) + shift
				next := Rescale(s.DTS+int64(s.Duration), t.Timescale, dest.Timescale) + shift
				if next < ss.DTS || next-ss.DTS > math.MaxUint32 {
					return nil, errors.New("rescaled sample duration overflow")
				}
				ss.Duration = uint32(next - ss.DTS)
				if n := len(dest.Samples); n > 0 && dest.Samples[n-1].DTS > ss.DTS {
					dest.SortedDTS = false
				}
				dest.Samples = append(dest.Samples, ss)
			}
			dest.Duration = Rescale(end, 1000, dest.Timescale)
		}
		cursor = end
	}
	out.Duration = cursor
	if len(out.Parts) == 1 && out.Parts[0].StartMS == 0 {
		out.Parts = nil
	}
	return out, nil
}

func PartAt(m *Movie, ms int64) (Part, bool) {
	if m == nil {
		return Part{}, false
	}
	if len(m.Parts) == 0 {
		return Part{StartMS: 0, EndMS: m.DurationMS(), Movie: m}, ms >= 0 && ms < m.DurationMS()
	}
	for _, p := range m.Parts {
		if ms >= p.StartMS && ms < p.EndMS {
			return p, true
		}
	}
	return Part{}, false
}

// ForSegment selects the codec configuration for a single discontinuous clip
// and exposes its timestamps on the global media timeline. Call before muxing.
func ForSegment(m *Movie, seg Segment) (*Movie, error) {
	if m == nil {
		return nil, errors.New("nil movie")
	}
	if len(m.Parts) == 0 {
		return m, nil
	}
	part, ok := PartAt(m, seg.StartMS)
	if !ok {
		return nil, errors.New("segment lies in a timeline gap")
	}
	if seg.EndMS > part.EndMS {
		if CompatibleCodecs(m) {
			return m, nil
		}
		return nil, errors.New("segment crosses a codec/discontinuity boundary")
	}
	out := &Movie{Timescale: m.Timescale, Duration: m.Duration, DurationExplicit: m.DurationExplicit, ClipStartMS: m.ClipStartMS}
	counts := map[string]uint32{}
	for _, t := range part.Movie.Tracks {
		counts[t.Type]++
		index := t.Index
		if index == 0 {
			index = counts[t.Type]
		}
		var reference *Track
		for _, r := range m.Tracks {
			ri := r.Index
			if ri == 0 {
				ri = 1
			}
			if r.Type == t.Type && ri == index {
				reference = r
				break
			}
		}
		if reference == nil {
			continue
		}
		nt := *t
		nt.Index = index
		nt.Language = reference.Language
		nt.Label = reference.Label
		nt.Default = reference.Default
		nt.Samples = make([]Sample, len(t.Samples))
		delta := Rescale(part.StartMS, 1000, t.Timescale)
		for i, s := range t.Samples {
			if s.Reader == nil {
				s.Reader = t.Reader
			}
			s.DTS += delta
			s.PTS += delta
			nt.Samples[i] = s
		}
		nt.Duration = Rescale(part.EndMS, 1000, t.Timescale)
		out.Tracks = append(out.Tracks, &nt)
	}
	return out, nil
}

// CompatibleCodecs checks if one continuous MP4 initialization can describe all
// parts. Discontinuous HLS/DASH use the original per-part descriptions instead.
func CompatibleCodecs(m *Movie) bool {
	if m == nil || len(m.Parts) < 2 {
		return true
	}
	first := m.Parts[0].Movie
	for _, p := range m.Parts[1:] {
		if len(p.Movie.Tracks) != len(first.Tracks) {
			return false
		}
		for i, t := range p.Movie.Tracks {
			ref := first.Tracks[i]
			if t.Type != ref.Type || t.Codec != ref.Codec || t.Timescale != ref.Timescale || t.Width != ref.Width || t.Height != ref.Height || t.Channels != ref.Channels || t.SampleRate != ref.SampleRate || t.PixelAspectRatioNum != ref.PixelAspectRatioNum || t.PixelAspectRatioDen != ref.PixelAspectRatioDen || !bytes.Equal(t.CodecConfig, ref.CodecConfig) {
				return false
			}
		}
	}
	return true
}
