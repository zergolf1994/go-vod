// Package media contains the protocol-independent, integer-timestamp media model.
package media

import (
	"fmt"
	"io"
	"math"
	"math/bits"
	"sort"
)

// Regular MP4 samples carry offsets only. Keep optional inline data and
// subtitle fields out of the multi-million-entry playback index.
const SampleIndexBytes = 72 // 64-bit targets, verified in tests

type Sample struct {
	Offset, DTS, PTS                 int64
	Size, Duration, DescriptionIndex uint32
	Keyframe                         bool
	Payload                          *SamplePayload
	Reader                           io.ReaderAt // optional override for stitched sources
	Encryption                       *SampleEncryption
}

type SamplePayload struct {
	Data               []byte
	CueID, CueSettings string
}

func (s *Sample) InlineData() []byte {
	if s.Payload != nil {
		return s.Payload.Data
	}
	return nil
}

// SampleEncryption describes ISO common-encryption auxiliary information.
type SampleEncryption struct {
	IV         []byte
	Subsamples []Subsample
}

type Subsample struct {
	Clear     uint16
	Encrypted uint32
}

type Encryption struct {
	Scheme                  string
	KeyID                   []byte
	IVSize                  uint8
	ConstantIV              []byte
	CryptBlocks, SkipBlocks uint8
}

type Track struct {
	PresentationEdit                         bool  // empty edit already compensates composition delay
	SortedDTS                                bool  // parser verified non-decreasing decode timestamps
	FragmentEditDelay                        int64 // media start for HLS fMP4, in track ticks
	InitialPTSDelay                          int64 // first source composition delay, retained through clipping
	PixelAspectRatioNum, PixelAspectRatioDen uint32
	ObjectType                               byte     // MPEG-4 DecoderConfigDescriptor object type, when present
	LegacyTiming                             bool     // nginx-vod source timeline: decode-time boundaries and unclipped priming
	AlignEditPTS                             bool     // full-length video edit anchors the first presentation at zero
	SourcePreroll                            []Sample // source packets preceding an edit-list presentation start
	EditShift                                int64    // original source timestamp minus presented timestamp
	AverageBitrate                           uint64
	ID                                       uint32
	Index                                    uint32 // original one-based index within the media type
	Type                                     string // video, audio, subtitle
	Codec                                    string // avc1, hvc1, av01, vp09, mp4a, ac-3, ec-3, Opus, fLaC, ...
	Timescale                                uint32
	Duration                                 int64
	Width, Height                            uint16
	Channels                                 uint16
	SampleRate                               uint32
	Bitrate                                  uint64
	Language, Label                          string
	Default                                  bool
	CodecConfig                              []byte // complete codec configuration box, including its header
	SampleEntry                              []byte // complete original sample-entry box
	Samples                                  []Sample
	Reader                                   io.ReaderAt
	Encryption                               *Encryption
	ClearLead                                bool
	SampleDescriptionIndex                   uint32 // fragment tfhd override; 0 means default
	DecodeTimeShift                          int64  // stable offset for negative decoder preroll
}

type Movie struct {
	DurationExplicit bool  // mapped or clipped duration must survive track selection
	ClipStartMS      int64 // actual start chosen by the most recent Clip operation
	Timescale        uint32
	Duration         int64
	Tracks           []*Track
	Parts            []Part // discontinuous clips retain their own codec configuration
}

type Part struct {
	StartMS, EndMS int64
	Movie          *Movie // clip-local timestamps, before StartMS is added
}

type Sequence struct {
	Index               int // original one-based sequence ordinal before URL selection
	ID, Language, Label string
	Default             bool
	Movie               *Movie
	Discontinuities     []int64 // milliseconds
}

type MediaSet struct {
	DurationPolicy  string
	Sequences       []Sequence
	Live            bool
	PresentationEnd bool
	FirstClipTime   int64
	LiveWindowMS    int64
}

func (set *MediaSet) DurationMS() int64 {
	var duration int64
	if set == nil {
		return 0
	}
	for _, seq := range set.Sequences {
		d := seq.Movie.DurationMS()
		if d > 0 && (duration == 0 || (set.DurationPolicy == "min" && d < duration) || (set.DurationPolicy != "min" && d > duration)) {
			duration = d
		}
	}
	return duration
}

type Segment struct {
	// Aligned video can start decoding before or after the presentation
	// boundary. Both decode limits are in Timescale ticks and end is exclusive.
	VideoStartDTS, VideoEndDTS int64
	VideoTrackIndex            uint32 // source ordinal survives muxer ID reassignment
	ReadEndMS                  int64  // optional media tail beyond the main-track manifest end
	Timescale                  uint32 // optional exact duration basis, independent of rounded MS boundaries
	Start, Duration            int64
	Index                      int // URL segment numbers are one-based
	StartMS, EndMS             int64
	Discontinuity              bool
}

func (s Segment) DurationMS() int64 {
	if s.Timescale != 0 {
		return RescaleRound(s.Duration, s.Timescale, 1000)
	}
	return s.EndMS - s.StartMS
}

// RescaleRound matches nginx-vod's nearest-integer timestamp conversion.
func RescaleRound(v int64, from, to uint32) int64 {
	return rescale(v, from, to, true)
}

func Rescale(v int64, from, to uint32) int64 {
	return rescale(v, from, to, false)
}

// Saturation prevents hostile timestamp ratios from wrapping sign. Source
// parsing separately rejects durations beyond the legacy one-million-second cap.
func rescale(v int64, from, to uint32, round bool) int64 {
	if from == 0 || to == 0 {
		return 0
	}
	negative := v < 0
	magnitude := uint64(v)
	if negative {
		magnitude = uint64(-(v + 1)) + 1
	}
	hi, lo := bits.Mul64(magnitude, uint64(to))
	limit := uint64(math.MaxInt64)
	if negative {
		limit++
	}
	if hi >= uint64(from) {
		if negative {
			return math.MinInt64
		}
		return math.MaxInt64
	}
	q, r := bits.Div64(hi, lo, uint64(from))
	if round && r*2 >= uint64(from) && q < math.MaxUint64 {
		q++
	}
	if q > limit {
		q = limit
	}
	if negative {
		if q == uint64(math.MaxInt64)+1 {
			return math.MinInt64
		}
		return -int64(q)
	}
	return int64(q)
}

func (m *Movie) DurationMS() int64 {
	if m == nil {
		return 0
	}
	return Rescale(m.Duration, m.Timescale, 1000)
}

func (t *Track) ReadSample(s Sample) ([]byte, error) {
	if b := s.InlineData(); b != nil {
		return b, nil
	}
	if s.Size > 64<<20 {
		return nil, fmt.Errorf("sample exceeds 64 MiB limit")
	}
	r := s.Reader
	if r == nil {
		r = t.Reader
	}
	if r == nil {
		return nil, fmt.Errorf("sample has no reader")
	}
	b := make([]byte, s.Size)
	n, err := r.ReadAt(b, s.Offset)
	if n != len(b) {
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return b, nil
}

func SamplesInSegment(t *Track, seg Segment) []Sample {
	var out []Sample
	start, end := segmentBounds(t, seg)
	if t.SortedDTS {
		// Keep callers' sample edits independent of the shared metadata index.
		return append(out, t.decodeWindow(start, end)...)
	}
	for _, s := range t.Samples {
		if s.DTS >= start && s.DTS < end {
			out = append(out, s)
		}
	}
	return out
}

func (t *Track) decodeWindow(start, end int64) []Sample {
	if end <= start {
		return nil
	}
	s := t.Samples
	lo := sort.Search(len(s), func(i int) bool { return s[i].DTS >= start })
	hi := lo + sort.Search(len(s)-lo, func(i int) bool { return s[lo+i].DTS >= end })
	return s[lo:hi]
}

func segmentBounds(t *Track, seg Segment) (int64, int64) {
	if t.Type == "video" && t.Index == seg.VideoTrackIndex && seg.Timescale != 0 && seg.VideoEndDTS > seg.VideoStartDTS {
		return RescaleRound(seg.VideoStartDTS, seg.Timescale, t.Timescale), RescaleRound(seg.VideoEndDTS, seg.Timescale, t.Timescale)
	}
	start := Rescale(seg.StartMS, 1000, t.Timescale)
	end := Rescale(seg.EndMS, 1000, t.Timescale)
	// An edit list may place the first decoding timestamp before zero while
	// presentation starts at zero. Select a GOP using its keyframe decode time.
	if seg.Timescale == 0 && t.Type == "video" && !t.LegacyTiming {
		if seg.StartMS == 0 && len(t.Samples) > 0 && t.Samples[0].DTS < start {
			start = t.Samples[0].DTS
		}
		for _, s := range t.Samples {
			if !s.Keyframe {
				continue
			}
			pts := Rescale(s.PTS, t.Timescale, 1000)
			if pts == seg.StartMS {
				start = s.DTS
			}
			if pts == seg.EndMS {
				end = s.DTS
			}
		}
	}
	if seg.Timescale != 0 {
		start, end = RescaleRound(seg.Start, seg.Timescale, t.Timescale), RescaleRound(seg.Start+seg.Duration, seg.Timescale, t.Timescale)
		if t.Type == "video" && !t.LegacyTiming && len(t.Samples) > 0 && t.Samples[0].DTS < 0 {
			start += t.Samples[0].DTS
			end += t.Samples[0].DTS
		}
	}
	if seg.ReadEndMS > seg.EndMS {
		if readEnd := RescaleRound(seg.ReadEndMS, 1000, t.Timescale); readEnd > end {
			end = readEnd
		}
	}
	return start, end
}

// ValidateSegment applies the C per-track parsed-frame limit without allocating
// a second sample index or reading compressed payloads.
func ValidateSegment(m *Movie, seg Segment, maxFrames int) error {
	if m == nil {
		return fmt.Errorf("nil media")
	}
	if maxFrames <= 0 {
		maxFrames = 65536
	}
	for _, t := range m.Tracks {
		start, end := segmentBounds(t, seg)
		if t.SortedDTS {
			if len(t.decodeWindow(start, end)) > maxFrames {
				return fmt.Errorf("track %d segment frame limit exceeded", t.ID)
			}
			continue
		}
		count := 0
		for _, s := range t.Samples {
			if s.DTS >= start && s.DTS < end {
				count++
				if count > maxFrames {
					return fmt.Errorf("track %d segment frame limit exceeded", t.ID)
				}
			}
		}
	}
	return nil
}
