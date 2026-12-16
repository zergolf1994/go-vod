package dash

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"go-vod/internal/media"
	"go-vod/internal/packager"
	"go-vod/internal/packager/mp4"
	"go-vod/internal/packager/webm"
	"go-vod/internal/subtitles"
	"sort"
	"strings"
	"time"
)

type Options struct {
	BaseURL, Selector        string
	Live, EndList            bool
	MinimumUpdatePeriodMS    int64
	PSSH                     [][]byte
	SequencePSSH             map[int][][]byte
	ClipIndexes              []int
	PresentationTimeOffsetMS int64
	// TrackSegments returns the same track-specific plan used by segment requests.
	// sequence is the zero-based index in MediaSet.Sequences, not Sequence.Index.
	TrackSegments                            func(sequence int, track *media.Track) ([]media.Segment, error)
	SubtitleFormat, ManifestFormat, Profiles string
	SegmentDurationMS                        int64
	Version                                  uint32 // one-based URL xN; manifests default to x3
	DuplicateBitrateThreshold                uint64
	WritePlayReadyKID, UseBaseURLTag         bool
}

func esc(s string) string { var b bytes.Buffer; _ = xml.EscapeText(&b, []byte(s)); return b.String() }
func psshData(p []byte) []byte {
	if len(p) < 32 {
		return nil
	}
	pos := 28
	if p[8] == 1 {
		count := uint64(binary.BigEndian.Uint32(p[28:32]))
		offset := uint64(32) + 16*count
		if offset > uint64(len(p)-4) {
			return nil
		}
		pos = int(offset)
	}
	length := uint64(binary.BigEndian.Uint32(p[pos : pos+4]))
	pos += 4
	if length > uint64(len(p)-pos) {
		return nil
	}
	return p[pos : pos+int(length)]
}
func webmTrack(t *media.Track) bool {
	return t.Codec == "vp08" || t.Codec == "vp09" || t.Codec == "vp8 " || t.Codec == "vp9 " || t.Codec == "av01" || t.Codec == "Opus" || t.Codec == "vorb"
}
func spec(s media.Sequence, i int) string {
	return packager.SequenceSelector(s, i)
}
func Manifest(set *media.MediaSet, segments [][]media.Segment, o Options) ([]byte, error) {
	if set == nil || len(set.Sequences) == 0 || len(segments) != len(set.Sequences) {
		return nil, fmt.Errorf("invalid media set/segment plans")
	}
	for _, s := range set.Sequences {
		if s.Movie != nil && len(s.Movie.Parts) > 0 {
			return multiPeriod(set, segments, o)
		}
	}
	var b strings.Builder
	live := set.Live || o.Live
	typ := "static"
	if live && !o.EndList {
		typ = "dynamic"
	}
	duration := set.DurationMS()
	profiles := o.Profiles
	if profiles == "" {
		profiles = "urn:mpeg:dash:profile:isoff-live:2011"
	}
	format := strings.ToLower(o.ManifestFormat)
	if format != "" && format != "segmenttimeline" && format != "segmenttemplate" && format != "segmentlist" {
		return nil, fmt.Errorf("unsupported DASH manifest format %q", o.ManifestFormat)
	}
	fmt.Fprintf(&b, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<MPD xmlns=\"urn:mpeg:dash:schema:mpd:2011\" xmlns:cenc=\"urn:mpeg:cenc:2013\" type=\"%s\" profiles=\"%s\" minBufferTime=\"PT1.5S\"", typ, esc(profiles))
	if typ == "static" {
		fmt.Fprintf(&b, " mediaPresentationDuration=\"PT%.3fS\"", float64(duration)/1000)
	} else {
		up := o.MinimumUpdatePeriodMS
		if up <= 0 {
			up = 2000
		}
		fmt.Fprintf(&b, " minimumUpdatePeriod=\"PT%.3fS\" availabilityStartTime=\"%s\" publishTime=\"%s\"", float64(up)/1000, time.UnixMilli(set.FirstClipTime).UTC().Format(time.RFC3339), time.Now().UTC().Format(time.RFC3339))
		if set.LiveWindowMS > 0 {
			fmt.Fprintf(&b, " timeShiftBufferDepth=\"PT%.3fS\"", float64(set.LiveWindowMS)/1000)
		}
	}
	b.WriteString(">")
	if o.UseBaseURLTag && o.BaseURL != "" {
		fmt.Fprintf(&b, "<BaseURL>%s</BaseURL>", esc(o.BaseURL))
		o.BaseURL = ""
	}
	b.WriteString("<Period id=\"0\" start=\"PT0S\">\n")
	type representation struct {
		sequence, ordinal int
		track             *media.Track
		segments          []media.Segment
	}
	groups := map[string][]representation{}
	var order []string
	dropped := packager.DuplicateTracks(set, o.DuplicateBitrateThreshold, true)
	for i, s := range set.Sequences {
		if s.Movie == nil {
			continue
		}
		counts := map[string]int{}
		for _, t := range s.Movie.Tracks {
			counts[t.Type]++
			if dropped[t] {
				continue
			}
			plan := segments[i]
			if o.TrackSegments != nil {
				var err error
				plan, err = o.TrackSegments(i, t)
				if err != nil {
					return nil, fmt.Errorf("DASH sequence %d track %d: %w", i+1, t.ID, err)
				}
			}
			if len(plan) == 0 {
				continue
			}
			key := t.Type + "/" + t.Codec + "/" + t.Language
			if t.Encryption != nil {
				key += fmt.Sprintf("/%s/%x", t.Encryption.Scheme, t.Encryption.KeyID)
			}
			if _, ok := groups[key]; !ok {
				order = append(order, key)
			}
			ordinal := counts[t.Type]
			if t.Index > 0 {
				ordinal = int(t.Index)
			}
			groups[key] = append(groups[key], representation{i, ordinal, t, plan})
		}
	}
	for adaptation, key := range order {
		for j, r := range groups[key] {
			i, t := r.sequence, r.track
			plan := r.segments
			s := set.Sequences[i]
			suffix := spec(s, i)
			if len(set.Sequences) == 1 && s.Index <= 1 && s.ID == "" {
				suffix = ""
			}
			switch t.Type {
			case "video":
				suffix += fmt.Sprintf("-v%d", r.ordinal)
			case "audio":
				suffix += fmt.Sprintf("-a%d", r.ordinal)
			}
			if t.Type != "subtitle" || strings.EqualFold(o.SubtitleFormat, "smpte-tt") {
				version := o.Version
				if version == 0 {
					version = 3
				}
				suffix += fmt.Sprintf("-x%d", version)
			}
			initSuffix := suffix
			if i < len(o.ClipIndexes) && o.ClipIndexes[i] > 0 {
				initSuffix = fmt.Sprintf("-c%d", o.ClipIndexes[i]) + suffix
			}
			ext, mime := "m4s", t.Type+"/mp4"
			initExt := "mp4"
			if webmTrack(t) {
				ext = "webm"
				initExt = "webm"
				mime = t.Type + "/webm"
			}
			stpp := t.Type == "subtitle" && strings.EqualFold(o.SubtitleFormat, "smpte-tt")
			if stpp {
				mime = "application/mp4"
			} else if t.Type == "subtitle" {
				mime = "text/vtt"
				ext = "vtt"
			}
			contentType := t.Type
			if contentType == "subtitle" {
				contentType = "text"
			}
			if j == 0 {
				fmt.Fprintf(&b, "<AdaptationSet id=\"%d\" contentType=\"%s\" mimeType=\"%s\" lang=\"%s\" segmentAlignment=\"true\">", adaptation+1, esc(contentType), mime, esc(t.Language))
			}
			if j == 0 && t.Encryption != nil {
				key := t.Encryption.KeyID
				if len(key) == 16 {
					uuid := fmt.Sprintf("%x-%x-%x-%x-%x", key[:4], key[4:6], key[6:8], key[8:10], key[10:])
					fmt.Fprintf(&b, "<ContentProtection schemeIdUri=\"urn:mpeg:dash:mp4protection:2011\" value=\"%s\" cenc:default_KID=\"%s\"/>", esc(t.Encryption.Scheme), uuid)
				}
				pssh := o.PSSH
				if selected, ok := o.SequencePSSH[i]; ok {
					pssh = selected
				}
				for _, p := range pssh {
					if len(p) >= 28 {
						sys := p[12:28]
						if fmt.Sprintf("%x", sys) == "9a04f07998404286ab92e65be0885f95" {
							fmt.Fprintf(&b, "<ContentProtection xmlns:mspr=\"urn:microsoft:playready\" schemeIdUri=\"urn:uuid:9a04f079-9840-4286-ab92-e65be0885f95\"")
							if o.WritePlayReadyKID && len(key) == 16 {
								fmt.Fprintf(&b, " value=\"2.0\" cenc:default_KID=\"%x-%x-%x-%x-%x\"", key[:4], key[4:6], key[6:8], key[8:10], key[10:])
							}
							fmt.Fprintf(&b, "><mspr:pro>%s</mspr:pro></ContentProtection>", base64.StdEncoding.EncodeToString(psshData(p)))
						} else {
							fmt.Fprintf(&b, "<ContentProtection schemeIdUri=\"urn:uuid:%x-%x-%x-%x-%x\"><cenc:pssh>%s</cenc:pssh></ContentProtection>", sys[:4], sys[4:6], sys[6:8], sys[8:10], sys[10:], base64.StdEncoding.EncodeToString(p))
						}
					}
				}
			}
			codec := packager.CodecString(t)
			if stpp {
				codec = "stpp"
			}
			fmt.Fprintf(&b, "<Representation id=\"%s\" bandwidth=\"%d\" codecs=\"%s\"", esc(strings.TrimPrefix(suffix, "-")), packager.Bitrate(t), esc(codec))
			if t.Type == "video" {
				fmt.Fprintf(&b, " width=\"%d\" height=\"%d\"", t.Width, t.Height)
			}
			if t.Type == "audio" {
				fmt.Fprintf(&b, " audioSamplingRate=\"%d\"", t.SampleRate)
			}
			b.WriteString(">")
			if t.Type == "audio" {
				fmt.Fprintf(&b, "<AudioChannelConfiguration schemeIdUri=\"urn:mpeg:dash:23003:3:audio_channel_configuration:2011\" value=\"%d\"/>", t.Channels)
			}
			if t.Type == "subtitle" && !stpp {
				fmt.Fprintf(&b, "<BaseURL>%s</BaseURL>", esc(o.BaseURL+"sub"+suffix+".vtt"))
			} else {
				sparse := false
				for j := 1; j < len(plan); j++ {
					if plan[j].Index != plan[j-1].Index+1 {
						sparse = true
						break
					}
				}
				list := format == "segmentlist" || sparse && format == ""
				fixed := format == "segmenttemplate"
				duration := o.SegmentDurationMS
				if duration <= 0 {
					duration = plan[0].DurationMS()
				}
				if fixed {
					fmt.Fprintf(&b, "<SegmentTemplate timescale=\"1000\" presentationTimeOffset=\"%d\" duration=\"%d\" startNumber=\"%d\" initialization=\"%s\" media=\"%s\"/>", o.PresentationTimeOffsetMS, duration, plan[0].Index, esc(o.BaseURL+"init"+initSuffix+"."+initExt), esc(o.BaseURL+"fragment-$Number$"+suffix+"."+ext))
				} else {
					if list {
						fmt.Fprintf(&b, "<SegmentList timescale=\"1000\" presentationTimeOffset=\"%d\"><Initialization sourceURL=\"%s\"/><SegmentTimeline>", o.PresentationTimeOffsetMS, esc(o.BaseURL+"init"+initSuffix+"."+initExt))
					} else {
						fmt.Fprintf(&b, "<SegmentTemplate timescale=\"1000\" presentationTimeOffset=\"%d\" startNumber=\"%d\" initialization=\"%s\" media=\"%s\"><SegmentTimeline>", o.PresentationTimeOffsetMS, plan[0].Index, esc(o.BaseURL+"init"+initSuffix+"."+initExt), esc(o.BaseURL+"fragment-$Number$"+suffix+"."+ext))
					}
					for j, seg := range plan {
						if !list && j > 0 {
							for number := plan[j-1].Index + 1; number < seg.Index; number++ {
								b.WriteString("<S d=\"0\"/>")
							}
						}
						continuous := j > 0 && !seg.Discontinuity && seg.StartMS == plan[j-1].EndMS
						if j > 0 && seg.Timescale > 0 && seg.Timescale == plan[j-1].Timescale {
							continuous = !seg.Discontinuity && seg.Start == plan[j-1].Start+plan[j-1].Duration
						}
						if continuous {
							fmt.Fprintf(&b, "<S d=\"%d\"/>", seg.DurationMS())
						} else {
							fmt.Fprintf(&b, "<S t=\"%d\" d=\"%d\"/>", seg.StartMS, seg.DurationMS())
						}
					}
					b.WriteString("</SegmentTimeline>")
					if list {
						for _, seg := range plan {
							fmt.Fprintf(&b, "<SegmentURL media=\"%s\"/>", esc(o.BaseURL+fmt.Sprintf("fragment-%d%s.%s", seg.Index, suffix, ext)))
						}
						b.WriteString("</SegmentList>")
					} else {
						b.WriteString("</SegmentTemplate>")
					}
				}
			}
			b.WriteString("</Representation>\n")
		}
		b.WriteString("</AdaptationSet>\n")
	}
	b.WriteString("</Period></MPD>\n")
	return []byte(b.String()), nil
}
func multiPeriod(set *media.MediaSet, segments [][]media.Segment, o Options) ([]byte, error) {
	duration := set.DurationMS()
	boundaries := map[int64]bool{0: true, duration: true}
	flat := *set
	flat.Sequences = append([]media.Sequence(nil), set.Sequences...)
	for i, s := range set.Sequences {
		if s.Movie == nil {
			continue
		}
		if s.Movie.DurationMS() < duration {
			boundaries[s.Movie.DurationMS()] = true
		}
		for _, p := range s.Movie.Parts {
			if p.StartMS < duration {
				boundaries[p.StartMS] = true
			}
			if p.EndMS < duration {
				boundaries[p.EndMS] = true
			}
		}
		m := *s.Movie
		m.Parts = nil
		flat.Sequences[i].Movie = &m
	}
	var points []int64
	for n := range boundaries {
		points = append(points, n)
	}
	sort.Slice(points, func(i, j int) bool { return points[i] < points[j] })
	template, e := Manifest(&flat, segments, o)
	if e != nil {
		return nil, e
	}
	head := string(template)
	p := strings.Index(head, "<Period ")
	if p < 0 {
		return nil, fmt.Errorf("missing MPD period")
	}
	var out strings.Builder
	out.WriteString(head[:p])
	periodID := 0
	for n := 0; n+1 < len(points); n++ {
		start, end := points[n], points[n+1]
		partSet := *set
		partSet.Sequences = append([]media.Sequence(nil), set.Sequences...)
		plans := make([][]media.Segment, len(segments))
		opts := o
		opts.ClipIndexes = make([]int, len(segments))
		opts.PresentationTimeOffsetMS = start
		if o.TrackSegments != nil {
			opts.TrackSegments = func(sequence int, track *media.Track) ([]media.Segment, error) {
				all, err := o.TrackSegments(sequence, track)
				if err != nil {
					return nil, err
				}
				var selected []media.Segment
				for _, seg := range all {
					if seg.StartMS >= start && seg.EndMS <= end {
						selected = append(selected, seg)
					}
				}
				return selected, nil
			}
		}
		any := false
		for i, s := range set.Sequences {
			partSet.Sequences[i].Movie = nil
			if s.Movie == nil {
				continue
			}
			for _, seg := range segments[i] {
				if seg.StartMS >= start && seg.EndMS <= end {
					plans[i] = append(plans[i], seg)
				}
			}
			if len(plans[i]) == 0 {
				continue
			}
			m, e := media.ForSegment(s.Movie, media.Segment{Index: 1, StartMS: start, EndMS: end})
			if e != nil {
				return nil, e
			}
			partSet.Sequences[i].Movie = m
			for j, p := range s.Movie.Parts {
				if start >= p.StartMS && start < p.EndMS {
					opts.ClipIndexes[i] = j + 1
					break
				}
			}
			any = true
		}
		if !any {
			continue
		}
		doc, e := Manifest(&partSet, plans, opts)
		if e != nil {
			return nil, e
		}
		text := string(doc)
		a := strings.Index(text, "<Period ")
		z := strings.LastIndex(text, "</Period>")
		if a < 0 || z < a {
			return nil, fmt.Errorf("invalid generated period")
		}
		period := text[a : z+len("</Period>")]
		period = strings.Replace(period, "id=\"0\" start=\"PT0S\"", fmt.Sprintf("id=\"%d\" start=\"PT%.3fS\" duration=\"PT%.3fS\"", periodID, float64(start)/1000, float64(end-start)/1000), 1)
		out.WriteString(period)
		periodID++
	}
	out.WriteString("</MPD>\n")
	return []byte(out.String()), nil
}
func Init(m *media.Movie, options ...Options) ([]byte, error) {
	if len(options) > 0 && strings.EqualFold(options[0].SubtitleFormat, "smpte-tt") && len(m.Tracks) == 1 && m.Tracks[0].Type == "subtitle" {
		m = subtitleMovie(m, nil)
	}
	if len(m.Tracks) == 1 && webmTrack(m.Tracks[0]) {
		return webm.Init(m)
	}
	return mp4.Init(m)
}
func Segment(ctx context.Context, m *media.Movie, s media.Segment, options ...Options) ([]byte, error) {
	if len(options) > 0 && strings.EqualFold(options[0].SubtitleFormat, "smpte-tt") && len(m.Tracks) == 1 && m.Tracks[0].Type == "subtitle" {
		doc, err := subtitles.TTML(m, s)
		if err != nil {
			return nil, err
		}
		m = subtitleMovie(m, &media.Sample{DTS: s.StartMS, PTS: s.StartMS, Duration: uint32(s.EndMS - s.StartMS), Size: uint32(len(doc)), Payload: &media.SamplePayload{Data: doc}, Keyframe: true})
	}
	if len(m.Tracks) == 1 && webmTrack(m.Tracks[0]) {
		return webm.Fragment(ctx, m, s)
	}
	fragment, err := mp4.Fragment(ctx, m, s)
	if err != nil {
		return nil, err
	}
	version := uint32(0)
	if len(options) > 0 {
		version = options[0].Version
	}
	return indexedFragment(m, s, fragment, version)
}

func subtitleMovie(m *media.Movie, sample *media.Sample) *media.Movie {
	out := *m
	t := *m.Tracks[0]
	t.Codec = "stpp"
	t.SampleEntry = nil
	t.CodecConfig = []byte("http://www.w3.org/ns/ttml\x00\x00\x00")
	t.Duration = media.Rescale(t.Duration, t.Timescale, 1000)
	t.Timescale = 1000
	t.Samples = nil
	if sample != nil {
		t.Samples = []media.Sample{*sample}
	}
	out.Tracks = []*media.Track{&t}
	return &out
}
