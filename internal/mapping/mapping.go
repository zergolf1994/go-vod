package mapping

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

type Notification struct {
	Offset int64  `json:"offset"`
	ID     string `json:"id"`
}
type Caption struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Language string `json:"language"`
}
type Clip struct {
	Type                string         `json:"type"`
	Path                string         `json:"path"`
	ID                  string         `json:"id"`
	SourceType          string         `json:"sourceType"`
	Tracks              string         `json:"tracks"`
	ClipFrom            int64          `json:"clipFrom"`
	ClipTo              int64          `json:"clipTo"`
	EncryptionKey       string         `json:"encryptionKey"`
	EncryptionIV        string         `json:"encryptionIv"`
	EncryptionScheme    string         `json:"encryptionScheme"`
	Rate                float64        `json:"rate"`
	Gain                *float64       `json:"gain"`
	Source              *Clip          `json:"source"`
	Sources             []Clip         `json:"sources"`
	Durations           []int64        `json:"durations"`
	Paths               []string       `json:"paths"`
	ClipIDs             []string       `json:"clipIds"`
	Offset              int64          `json:"offset"`
	BasePath            string         `json:"basePath"`
	KeyFrameDurations   []int64        `json:"keyFrameDurations"`
	FirstKeyFrameOffset int64          `json:"firstKeyFrameOffset"`
	Notifications       []Notification `json:"notifications"`
}
type Sequence struct {
	ID             string            `json:"id"`
	Language       string            `json:"language"`
	Label          string            `json:"label"`
	Default        *bool             `json:"default"`
	Bitrate        map[string]uint64 `json:"bitrate"`
	AverageBitrate map[string]uint64 `json:"avg_bitrate"`
	Clips          []Clip            `json:"clips"`
}
type Set struct {
	ID                          string         `json:"id"`
	Sequences                   []Sequence     `json:"sequences"`
	PlaylistType                string         `json:"playlistType"`
	Durations                   []int64        `json:"durations"`
	Discontinuity               *bool          `json:"discontinuity"`
	SegmentDuration             int64          `json:"segmentDuration"`
	ConsistentSequenceMediaInfo *bool          `json:"consistentSequenceMediaInfo"`
	ReferenceClipIndex          int            `json:"referenceClipIndex"`
	Notifications               []Notification `json:"notifications"`
	ClipFrom                    int64          `json:"clipFrom,omitempty"`
	ClipTo                      int64          `json:"clipTo,omitempty"`
	Cache                       *bool          `json:"cache"`
	ClosedCaptions              []Caption      `json:"closedCaptions"`
	FirstClipTime               int64          `json:"firstClipTime"`
	ClipTimes                   []int64        `json:"clipTimes"`
	SegmentBaseTime             int64          `json:"segmentBaseTime"`
	FirstClipStartOffset        int64          `json:"firstClipStartOffset"`
	InitialClipIndex            int            `json:"initialClipIndex,omitempty"`
	InitialSegmentIndex         int            `json:"initialSegmentIndex,omitempty"`
	PresentationEndTime         int64          `json:"presentationEndTime"`
	ExpirationTime              int64          `json:"expirationTime"`
	LiveWindowDuration          int64          `json:"liveWindowDuration"`
	TimeOffset                  int64          `json:"timeOffset"`
	present                     map[string]bool
}

func (s *Set) UnmarshalJSON(data []byte) error {
	type plain Set
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*s = Set(p)
	s.present = map[string]bool{}
	for key := range raw {
		s.present[key] = true
	}
	return nil
}
func (s *Set) Has(name string) bool { return s.present[name] }
func notificationsValid(ns []Notification) error {
	if len(ns) > 65536 {
		return errors.New("too many notifications")
	}
	for i, n := range ns {
		if n.ID == "" || n.Offset < 0 || (i > 0 && n.Offset < ns[i-1].Offset) {
			return errors.New("notifications require ids and increasing nonnegative offsets")
		}
	}
	return nil
}

func Decode(r io.Reader) (*Set, error) {
	var s Set
	d := json.NewDecoder(r)
	if e := d.Decode(&s); e != nil {
		return nil, e
	}
	var extra any
	if e := d.Decode(&extra); e != io.EOF {
		return nil, errors.New("mapping contains trailing data")
	}
	if e := s.Validate(); e != nil {
		return nil, e
	}
	return &s, nil
}
func (s *Set) Validate() error {
	if len(s.Sequences) == 0 || len(s.Sequences) > 32 {
		return errors.New("mapping requires 1..32 sequences")
	}
	if len(s.Durations) > 128 {
		return errors.New("too many clips")
	}
	if s.PlaylistType != "" && s.PlaylistType != "vod" && s.PlaylistType != "live" && s.PlaylistType != "event" {
		return errors.New("invalid playlistType")
	}
	for _, d := range s.Durations {
		if d <= 0 || d > math.MaxUint32 {
			return errors.New("clip duration must be positive")
		}
	}
	if s.SegmentDuration < 0 || s.SegmentDuration > math.MaxUint32 {
		return errors.New("invalid segmentDuration")
	}
	if s.ClipFrom < 0 || s.ClipTo < 0 {
		return errors.New("negative clipping time")
	}
	if (s.Has("clipTo") || s.ClipTo > 0) && s.ClipTo <= s.ClipFrom {
		return errors.New("clipTo must exceed clipFrom")
	}
	if s.FirstClipTime < 0 || s.SegmentBaseTime < 0 || s.FirstClipStartOffset < 0 || s.InitialClipIndex < 0 || s.InitialSegmentIndex < 0 || s.ReferenceClipIndex < 0 || s.TimeOffset > math.MaxInt64/1_000_000_000 || s.TimeOffset < math.MinInt64/1_000_000_000 {
		return errors.New("invalid mapping timeline")
	}
	if err := notificationsValid(s.Notifications); err != nil {
		return err
	}
	for _, c := range s.ClosedCaptions {
		valid := c.ID == "CC1" || c.ID == "CC2" || c.ID == "CC3" || c.ID == "CC4"
		if strings.HasPrefix(c.ID, "SERVICE") {
			n, e := strconv.Atoi(strings.TrimPrefix(c.ID, "SERVICE"))
			valid = e == nil && n >= 1 && n <= 63
		}
		if !valid {
			return errors.New("invalid closed-caption INSTREAM-ID")
		}
	}
	if len(s.ClipTimes) > 0 {
		if len(s.ClipTimes) != len(s.Durations) {
			return errors.New("clipTimes and durations lengths differ")
		}
		for i, t := range s.ClipTimes {
			if t < 0 || t > math.MaxInt64-s.Durations[i] {
				return errors.New("invalid clip time")
			}
		}
		for i := 1; i < len(s.ClipTimes); i++ {
			if s.ClipTimes[i] < s.ClipTimes[i-1]+s.Durations[i-1] {
				return errors.New("clipTimes overlap")
			}
		}
	}
	if s.PlaylistType == "live" || s.PlaylistType == "event" {
		first := s.FirstClipTime
		if len(s.ClipTimes) > 0 {
			first = s.ClipTimes[0]
		} else if !s.Has("firstClipTime") && first == 0 {
			return errors.New("live mapping requires firstClipTime or clipTimes")
		}
		continuous := s.Discontinuity != nil && !*s.Discontinuity
		if continuous && !s.Has("segmentBaseTime") && s.SegmentBaseTime == 0 {
			return errors.New("continuous live requires segmentBaseTime")
		}
		if s.SegmentBaseTime > first {
			return errors.New("segmentBaseTime is after first clip")
		}
		if s.FirstClipStartOffset > first-s.SegmentBaseTime {
			return errors.New("firstClipStartOffset exceeds time since segment base")
		}
		if s.Has("initialSegmentIndex") && s.InitialSegmentIndex < 1 {
			return errors.New("initialSegmentIndex is one-based")
		}
		if s.Has("initialClipIndex") && s.InitialClipIndex < 1 {
			return errors.New("initialClipIndex is one-based")
		}
	}
	for i, seq := range s.Sequences {
		if s.ReferenceClipIndex > len(seq.Clips) {
			return errors.New("referenceClipIndex exceeds clip count")
		}
		if len(seq.Clips) == 0 || len(seq.Clips) > 128 {
			return fmt.Errorf("sequence %d has invalid clip count", i+1)
		}
		if (len(s.Durations) > 0 && len(seq.Clips) != len(s.Durations)) || (len(seq.Clips) > 1 && len(s.Durations) == 0) {
			return errors.New("durations must match sequence clips")
		}
		for _, c := range seq.Clips {
			if e := ValidateClip(c, 0); e != nil {
				return e
			}
		}
	}
	return nil
}
func ValidateClip(c Clip, depth int) error {
	if depth > 32 {
		return errors.New("clip graph exceeds depth limit")
	}
	if c.ClipFrom < 0 || c.ClipTo < 0 {
		return errors.New("negative clip offset")
	}
	if c.ClipTo > 0 && c.ClipTo <= c.ClipFrom {
		return errors.New("clipTo must exceed clipFrom")
	}
	if c.Tracks != "" {
		if _, err := ParseSelection(c.Tracks); err != nil {
			return err
		}
	}
	if c.EncryptionScheme != "" && c.EncryptionScheme != "cenc" && c.EncryptionScheme != "aes-cbc" {
		return errors.New("unsupported source encryption scheme")
	}
	if c.EncryptionScheme != "" && c.EncryptionKey == "" {
		return errors.New("encrypted source requires key")
	}
	if err := notificationsValid(c.Notifications); err != nil {
		return err
	}
	for _, d := range c.KeyFrameDurations {
		if d <= 0 || d > math.MaxUint32 {
			return errors.New("invalid keyframe duration")
		}
	}
	if c.FirstKeyFrameOffset < 0 {
		return errors.New("negative keyframe offset")
	}
	switch c.Type {
	case "source":
		if c.Path == "" {
			return errors.New("source path is required")
		}
		if c.SourceType != "" && c.SourceType != "file" && c.SourceType != "http" {
			return errors.New("invalid sourceType")
		}
	case "silence":
	case "dynamic":
		if c.ID == "" {
			return errors.New("dynamic id is required")
		}
	case "rateFilter", "gainFilter":
		if c.Source == nil {
			return errors.New("filter source is required")
		}
		if c.Type == "rateFilter" && (math.IsNaN(c.Rate) || math.IsInf(c.Rate, 0) || c.Rate < 0.5 || c.Rate > 2 || math.Abs(c.Rate*100-math.Round(c.Rate*100)) > 0.000001) {
			return errors.New("rate must be 0.5..2 with at most two decimal places")
		}
		if c.Type == "gainFilter" && (c.Gain == nil || *c.Gain < 0 || math.IsInf(*c.Gain, 0) || math.IsNaN(*c.Gain) || math.Abs(*c.Gain*100-math.Round(*c.Gain*100)) > 0.000001) {
			return errors.New("invalid gain")
		}
		return ValidateClip(*c.Source, depth+1)
	case "mixFilter":
		if len(c.Sources) == 0 || len(c.Sources) > 32 {
			return errors.New("mix requires 1..32 sources")
		}
		for _, x := range c.Sources {
			if e := ValidateClip(x, depth+1); e != nil {
				return e
			}
		}
	case "concat":
		if c.Offset < math.MinInt32 || c.Offset > math.MaxInt32 {
			return errors.New("concat offset is out of range")
		}
		n := len(c.Paths)
		if n == 0 {
			n = len(c.ClipIDs)
		}
		if n == 0 || n > 128 || len(c.Durations) != n || (len(c.Paths) > 0 && len(c.ClipIDs) > 0) {
			return errors.New("concat paths/clipIds must match durations")
		}
		cursor := c.Offset
		for _, d := range c.Durations {
			if d <= 0 || d > math.MaxInt32-max(cursor, 0) {
				return errors.New("invalid concat duration")
			}
			cursor += d
		}
	default:
		return fmt.Errorf("unknown clip type %q", c.Type)
	}
	return nil
}
