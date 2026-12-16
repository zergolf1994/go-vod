package hls

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"fmt"
	"go-vod/internal/drm"
	"go-vod/internal/media"
	"go-vod/internal/packager"
	"go-vod/internal/packager/mp4"
	"strings"
)

type Options struct {
	SeparateIFrames                                        bool
	MaxOutputBytes                                         int64
	SegmentMaxFrames                                       int
	OutputID3Timestamps, AlignPTS                          bool
	InterleaveFrames                                       bool
	AlignFrames                                            *bool // nil preserves frame-aligned TS packets
	ID3Data, SequenceID                                    string
	TimestampBaseMS                                        int64
	NominalMaxMS                                           int64
	Container, Selector, BaseURL                           string
	PlaylistType                                           string
	Live, EndList, IndependentSegments                     bool
	ForceUnmuxed, OutputIFrames                            bool
	ClearLeadSegments                                      int
	KeyURI, EncryptionMethod, KeyFormat, KeyFormatVersions string
	Key, IV                                                []byte
	OutputIV                                               *bool
	SessionKeys                                            []string  // complete EXT-X-SESSION-KEY attribute lists
	ClosedCaptions                                         []Caption // nil omits; an empty non-nil list declares NONE
}
type Caption struct{ ID, Label, Language string }

func quote(s string) string             { return strings.NewReplacer("\r", "", "\n", "", "\"", "'").Replace(s) }
func uri(o Options, name string) string { return o.BaseURL + name }
func seqSpec(s media.Sequence, i int) string {
	return packager.SequenceSelector(s, i)
}
func Master(set *media.MediaSet, o Options) ([]byte, error) {
	if set == nil || len(set.Sequences) == 0 {
		return nil, fmt.Errorf("no sequences")
	}
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:7\n")
	if o.IndependentSegments {
		b.WriteString("#EXT-X-INDEPENDENT-SEGMENTS\n")
	}
	for _, k := range o.SessionKeys {
		fmt.Fprintf(&b, "#EXT-X-SESSION-KEY:%s\n", k)
	}
	for _, c := range o.ClosedCaptions {
		fmt.Fprintf(&b, "#EXT-X-MEDIA:TYPE=CLOSED-CAPTIONS,GROUP-ID=\"cc\",NAME=\"%s\",LANGUAGE=\"%s\",INSTREAM-ID=\"%s\"\n", quote(c.Label), quote(c.Language), quote(c.ID))
	}
	sequenceSpec := func(s media.Sequence, i int) string {
		if len(set.Sequences) == 1 {
			if o.Selector != "" {
				return o.Selector
			}
			if s.Index > 1 || s.ID != "" {
				return seqSpec(s, i)
			}
			return ""
		}
		return seqSpec(s, i)
	}
	muxed := !o.ForceUnmuxed
	hasVideo := false
	for _, s := range set.Sequences {
		if s.Movie == nil {
			continue
		}
		v, a := 0, 0
		for _, t := range s.Movie.Tracks {
			if t.Type == "video" {
				v++
			}
			if t.Type == "audio" {
				a++
			}
		}
		if v > 0 {
			hasVideo = true
		}
		if a > 1 || a > 0 && v == 0 {
			muxed = false
		}
	}
	if !hasVideo {
		muxed = false
	}
	var audio bool
	var subtitles bool
	var audioCodec string
	var audioBW uint64
	var audioAvg uint64
	audioDefault := false
	hasAudioDefault := false
	for _, s := range set.Sequences {
		if s.Movie != nil {
			for _, t := range s.Movie.Tracks {
				if t.Type == "audio" && (s.Default || t.Default) {
					hasAudioDefault = true
				}
			}
		}
	}
	audioCodecs := map[string]bool{}
	for i, s := range set.Sequences {
		if s.Movie == nil {
			continue
		}
		ai := 0
		for _, t := range s.Movie.Tracks {
			if t.Type == "audio" {
				ai++
				if t.Index > 0 {
					ai = int(t.Index)
				}
				if muxed {
					continue
				}
				audio = true
				if codec := packager.CodecString(t); !audioCodecs[codec] {
					if audioCodec != "" {
						audioCodec += ","
					}
					audioCodec += codec
					audioCodecs[codec] = true
				}
				if packager.Bitrate(t) > audioBW {
					audioBW = packager.Bitrate(t)
				}
				if t.AverageBitrate > audioAvg {
					audioAvg = t.AverageBitrate
				}
				def := "NO"
				if !audioDefault && (t.Default || s.Default || !hasAudioDefault) {
					def = "YES"
					audioDefault = true
				}
				name := t.Label
				if name == "" {
					name = s.Label
				}
				if name == "" {
					name = t.Language
				}
				if name == "" {
					name = fmt.Sprintf("Audio %d.%d", i+1, ai)
				}
				fmt.Fprintf(&b, "#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"audio\",NAME=\"%s\",DEFAULT=%s,AUTOSELECT=YES,LANGUAGE=\"%s\",URI=\"%s\"\n", quote(name), def, quote(t.Language), quote(uri(o, "index"+sequenceSpec(s, i)+fmt.Sprintf("-a%d.m3u8", ai))))
			} else if t.Type == "subtitle" {
				subtitles = true
				name := t.Label
				if name == "" {
					name = t.Language
				}
				fmt.Fprintf(&b, "#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID=\"subs\",NAME=\"%s\",DEFAULT=NO,AUTOSELECT=YES,LANGUAGE=\"%s\",URI=\"%s\"\n", quote(name), quote(t.Language), quote(uri(o, "index"+sequenceSpec(s, i)+".m3u8")))
			}
		}
	}
	variants := 0
	for i, s := range set.Sequences {
		if s.Movie == nil {
			continue
		}
		vi := 0
		for _, t := range s.Movie.Tracks {
			if t.Type != "video" {
				continue
			}
			vi++
			if t.Index > 0 {
				vi = int(t.Index)
			}
			variants++
			codec := packager.CodecString(t)
			bw := packager.Bitrate(t)
			avg := t.AverageBitrate
			suffix := sequenceSpec(s, i) + fmt.Sprintf("-v%d", vi)
			if muxed {
				for _, a := range s.Movie.Tracks {
					if a.Type == "audio" {
						ai := a.Index
						if ai == 0 {
							ai = 1
						}
						suffix += fmt.Sprintf("-a%d", ai)
						codec += "," + packager.CodecString(a)
						bw += packager.Bitrate(a)
						if avg > 0 && a.AverageBitrate > 0 {
							avg += a.AverageBitrate
						} else {
							avg = 0
						}
						break
					}
				}
			}
			if audio {
				codec += "," + audioCodec
				bw += audioBW
				if avg > 0 && audioAvg > 0 {
					avg += audioAvg
				} else {
					avg = 0
				}
			}
			fmt.Fprintf(&b, "#EXT-X-STREAM-INF:BANDWIDTH=%d,RESOLUTION=%dx%d,CODECS=\"%s\"", bw, t.Width, t.Height, codec)
			if len(t.Samples) > 0 && t.Timescale > 0 {
				var duration uint32
				for _, sample := range t.Samples {
					if sample.Duration > 0 && (duration == 0 || sample.Duration < duration) {
						duration = sample.Duration
					}
				}
				if duration > 0 {
					rate := uint64(t.Timescale) * 1000 / uint64(duration)
					fmt.Fprintf(&b, ",FRAME-RATE=%d.%03d", rate/1000, rate%1000)
				}
			}
			if avg > 0 {
				fmt.Fprintf(&b, ",AVERAGE-BANDWIDTH=%d", avg)
			}
			if o.ClosedCaptions != nil {
				if len(o.ClosedCaptions) > 0 {
					b.WriteString(",CLOSED-CAPTIONS=\"cc\"")
				} else {
					b.WriteString(",CLOSED-CAPTIONS=NONE")
				}
			}
			if audio {
				b.WriteString(",AUDIO=\"audio\"")
			}
			if subtitles {
				b.WriteString(",SUBTITLES=\"subs\"")
			}
			fmt.Fprintf(&b, "\n%s\n", uri(o, "index"+suffix+".m3u8"))
			if o.OutputIFrames && method(o.EncryptionMethod) == "" && Container(s.Movie, o) == "mpegts" {
				fmt.Fprintf(&b, "#EXT-X-I-FRAME-STREAM-INF:BANDWIDTH=%d,RESOLUTION=%dx%d,CODECS=\"%s\",URI=\"%s\"\n", packager.Bitrate(t), t.Width, t.Height, packager.CodecString(t), quote(uri(o, "iframes"+suffix+".m3u8")))
			}
		}
	}
	if variants == 0 {
		for i, s := range set.Sequences {
			if s.Movie == nil {
				continue
			}
			ai := 0
			for _, t := range s.Movie.Tracks {
				if t.Type != "audio" {
					continue
				}
				ai++
				if t.Index > 0 {
					ai = int(t.Index)
				}
				fmt.Fprintf(&b, "#EXT-X-STREAM-INF:BANDWIDTH=%d,CODECS=\"%s\"\n%s\n", packager.Bitrate(t), packager.CodecString(t), uri(o, "index"+sequenceSpec(s, i)+fmt.Sprintf("-a%d.m3u8", ai)))
				variants++
			}
		}
	}
	if variants == 0 {
		return nil, fmt.Errorf("no audio/video variants")
	}
	return []byte(b.String()), nil
}
func method(s string) string {
	switch strings.ToLower(s) {
	case "", "none":
		return ""
	case "sample-aes-cenc", "sample-aes-ctr":
		return "SAMPLE-AES-CTR"
	default:
		return strings.ToUpper(s)
	}
}
func Container(m *media.Movie, o Options) string {
	if o.Container != "" && o.Container != "auto" {
		if o.Container == "ts" {
			return "mpegts"
		}
		return o.Container
	}
	if method(o.EncryptionMethod) == "SAMPLE-AES-CTR" {
		return "fmp4"
	}
	if m != nil {
		for _, p := range m.Parts {
			if Container(p.Movie, Options{EncryptionMethod: o.EncryptionMethod}) == "fmp4" {
				return "fmp4"
			}
		}
		for _, t := range m.Tracks {
			if t.Type == "video" && t.Codec != "avc1" && t.Codec != "avc3" {
				return "fmp4"
			}
			if t.Type == "audio" && t.Codec == "mp4a" {
				// ADTS cannot carry explicit HE-AAC (SBR) or HE-AACv2 (PS)
				// object types. Keep the original AudioSpecificConfig in fMP4.
				if asc, err := packager.AudioConfig(t); err == nil {
					switch asc[0] >> 3 {
					case 5, 29:
						return "fmp4"
					}
				}
			}
		}
	}
	return "mpegts"
}
func keyTag(o Options) string {
	if method(o.EncryptionMethod) == "" {
		return ""
	}
	s := fmt.Sprintf("#EXT-X-KEY:METHOD=%s,URI=\"%s\"", method(o.EncryptionMethod), quote(o.KeyURI))
	if len(o.IV) > 0 && (o.OutputIV == nil || *o.OutputIV) {
		s += ",IV=0x" + hex.EncodeToString(o.IV)
	}
	if o.KeyFormat != "" {
		s += ",KEYFORMAT=\"" + quote(o.KeyFormat) + "\""
	}
	if o.KeyFormatVersions != "" {
		s += ",KEYFORMATVERSIONS=\"" + quote(o.KeyFormatVersions) + "\""
	}
	return s + "\n"
}

// Accurate plans already round each boundary to milliseconds. Taking their
// difference keeps the sum of EXTINF values on the media clock, even over
// thousands of fractional-duration video GOPs or AAC packets.
func playlistDurationMS(s media.Segment) int64 {
	if s.EndMS > s.StartMS {
		return s.EndMS - s.StartMS
	}
	return s.DurationMS()
}

// Use cumulative boundaries, never add individually rounded frame durations.
// Some HLS demuxers discard the first IDR if the advertised seek point is
// even one 90 kHz tick later than its DTS. Only compensate clock rounding,
// not real edit offsets or VFR gaps. Preserve the final presentation length.
func playlistDurations(segs []media.Segment, ts bool, origin int64) []int64 {
	// The first DTS is rounded to microseconds, but subsequent packet
	// timestamps are truncated on seek. Include the TS clock offset in
	// both conversions. Even a 1 us overshoot can discard an entire GOP.
	firstUS := media.RescaleRound(origin, 90000, 1_000_000)
	result := make([]int64, len(segs))
	var correction int64
	for i, s := range segs {
		var next int64
		if ts && i+1 < len(segs) && s.Timescale > 0 && s.VideoEndDTS > s.VideoStartDTS &&
			s.Timescale == segs[i+1].Timescale && s.VideoEndDTS == segs[i+1].VideoStartDTS &&
			s.EndMS == segs[i+1].StartMS && !segs[i+1].Discontinuity {
			actual := media.Rescale(media.Rescale(s.VideoEndDTS, s.Timescale, 90000)+origin, 90000, 1_000_000) - firstUS
			delta := actual - s.EndMS*1000
			if delta >= -1000 && delta < 0 {
				next = delta
			}
		}
		result[i] = playlistDurationMS(s)*1000 + next - correction
		correction = next
	}
	return result
}

func Playlist(m *media.Movie, segs []media.Segment, o Options) ([]byte, error) {
	if len(segs) == 0 {
		return nil, fmt.Errorf("no segments")
	}
	var b strings.Builder
	version := 3
	ext := "ts"
	fmp4 := Container(m, o) == "fmp4"
	if fmp4 {
		version = 7
		ext = "m4s"
	}
	if len(m.Tracks) > 0 && m.Tracks[0].Type == "subtitle" {
		ext = "vtt"
		fmp4 = false
	}
	var origin int64
	if ext == "ts" && segs[0].VideoStartDTS == 0 && !o.Live && len(m.Parts) == 0 {
		for _, t := range m.Tracks {
			if t.Type == "video" && len(t.Samples) > 0 && t.Samples[0].DTS == 0 {
				origin = transportClock(m, o.AlignPTS) - compositionDelay(t, o.AlignPTS)
				break
			}
		}
	}
	durations := playlistDurations(segs, ext == "ts", origin)
	longest := o.NominalMaxMS * 1000
	for _, d := range durations {
		if d > longest {
			longest = d
		}
	}
	// Match the module's rounded maximum, with a one-second floor for short clips.
	target := longest / 1_000_000
	if longest%1_000_000 >= 500000 {
		target++
	}
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:%d\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:%d\n", version, max(target, 1), segs[0].Index)
	if strings.EqualFold(o.PlaylistType, "event") {
		b.WriteString("#EXT-X-PLAYLIST-TYPE:EVENT\n")
	} else if !o.Live {
		b.WriteString("#EXT-X-PLAYLIST-TYPE:VOD\n")
	}
	encryptionActive := false
	cipherMethod := method(o.EncryptionMethod)
	sequenceIV := !fmp4 && len(o.IV) == 0 && (cipherMethod == "AES-128" || cipherMethod == "SAMPLE-AES")
	dynamicIV := o.OutputIV != nil && *o.OutputIV && len(o.IV) == 0
	segmentKeyTag := func(index int) string {
		options := o
		if dynamicIV {
			options.IV = drm.SequenceIV(uint64(index))
			options.OutputIV = nil
		}
		return keyTag(options)
	}
	if cipherMethod != "" && segs[0].Index > o.ClearLeadSegments {
		b.WriteString(segmentKeyTag(segs[0].Index))
		encryptionActive = true
	}
	clipAt := func(ms int64) int {
		for i, p := range m.Parts {
			if ms >= p.StartMS && ms < p.EndMS {
				return i + 1
			}
		}
		return 0
	}
	currentClip := clipAt(segs[0].StartMS)
	writeMap := func(clip int) {
		suffix := ""
		if clip > 0 {
			suffix = fmt.Sprintf("-c%d", clip)
		}
		fmt.Fprintf(&b, "#EXT-X-MAP:URI=\"%s\"\n", quote(uri(o, "init"+suffix+o.Selector+".mp4")))
	}
	if fmp4 {
		writeMap(currentClip)
	}
	for i, s := range segs {
		if cipherMethod != "" {
			// Keyframe alignment can skip a URL number. HLS implicit IVs
			// increase by playlist position, while our TS muxer uses Index.
			if sequenceIV && s.Index-segs[0].Index != i {
				dynamicIV = true
			}
			active := s.Index > o.ClearLeadSegments
			if active != encryptionActive {
				if active {
					b.WriteString(segmentKeyTag(s.Index))
				} else {
					b.WriteString("#EXT-X-KEY:METHOD=NONE\n")
				}
				encryptionActive = active
			} else if active && dynamicIV && s.Index != segs[0].Index {
				b.WriteString(segmentKeyTag(s.Index))
			}
		}
		nextClip := clipAt(s.StartMS)
		if s.Discontinuity || nextClip != currentClip {
			b.WriteString("#EXT-X-DISCONTINUITY\n")
		}
		if fmp4 && nextClip != currentClip {
			writeMap(nextClip)
		}
		currentClip = nextClip
		duration := durations[i]
		if duration <= 0 {
			return nil, fmt.Errorf("nonpositive HLS duration")
		}
		precision := 3
		if duration%1000 != 0 {
			precision = 6
		}
		fmt.Fprintf(&b, "#EXTINF:%.*f,\n%s\n", precision, float64(duration)/1_000_000, uri(o, fmt.Sprintf("seg-%d%s.%s", s.Index, o.Selector, ext)))
	}
	if !o.Live || o.EndList {
		b.WriteString("#EXT-X-ENDLIST\n")
	}
	return []byte(b.String()), nil
}
func Segment(ctx context.Context, m *media.Movie, s media.Segment, o Options) ([]byte, error) {
	var b []byte
	var e error
	if s.Index <= o.ClearLeadSegments {
		o.EncryptionMethod = ""
	}
	switch method(o.EncryptionMethod) {
	case "", "AES-128", "SAMPLE-AES", "SAMPLE-AES-CTR":
	default:
		return nil, fmt.Errorf("unsupported HLS encryption method %q", o.EncryptionMethod)
	}
	if Container(m, o) == "fmp4" {
		if method(o.EncryptionMethod) == "SAMPLE-AES" || method(o.EncryptionMethod) == "SAMPLE-AES-CTR" {
			for _, t := range m.Tracks {
				if t.Encryption == nil {
					return nil, fmt.Errorf("fMP4 sample encryption must be applied before packaging")
				}
			}
		}
		b, e = mp4.Fragment(ctx, m, s)
	} else {
		b, _, e = transportStreamRanges(ctx, m, s, o)
	}
	if e != nil {
		return nil, e
	}
	if strings.EqualFold(o.EncryptionMethod, "AES-128") {
		if len(o.Key) != 16 {
			return nil, fmt.Errorf("AES-128 requires a 16-byte key")
		}
		iv := o.IV
		if len(iv) == 0 {
			iv = drm.SequenceIV(uint64(s.Index))
		}
		if len(iv) != 16 {
			return nil, fmt.Errorf("AES-128 requires a 16-byte IV")
		}
		pad := 16 - len(b)%16
		for i := 0; i < pad; i++ {
			b = append(b, byte(pad))
		}
		block, _ := aes.NewCipher(o.Key)
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(b, b)
	}
	return b, nil
}

// IFrames references an independently generated one-frame fragment for each keyframe.
// The HTTP layer dispatches iframe-N suffixes to IFrameSegment.
func IFrames(ctx context.Context, m *media.Movie, segs []media.Segment, o Options) ([]byte, error) {
	if o.EncryptionMethod != "" && o.EncryptionMethod != "none" {
		return nil, fmt.Errorf("encrypted iframe playlist is unsupported")
	}
	if o.Container != "fmp4" && !o.SeparateIFrames {
		return tsIFrames(ctx, m, segs, o)
	}
	var t *media.Track
	for _, v := range m.Tracks {
		if v.Type == "video" {
			t = v
			break
		}
	}
	if t == nil {
		return nil, fmt.Errorf("no video track")
	}
	// For remote/large VOD the byte-range variant must read and remux the
	// entire movie just to open the scrubber. Emit standalone one-frame
	// URLs from the existing sample table and read only requested keyframes.
	var keys []int64
	var delay int64
	if o.Container != "fmp4" && len(t.Samples) > 0 {
		delay = t.Samples[0].PTS - t.Samples[0].DTS
	}
	for i := range t.Samples {
		if i%4096 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		s := &t.Samples[i]
		if !s.Keyframe {
			continue
		}
		if o.MaxOutputBytes > 0 && int64(len(keys)) >= o.MaxOutputBytes/20 {
			return nil, fmt.Errorf("I-frame index exceeds response limit")
		}
		at := s.DTS
		if o.Container != "fmp4" {
			at = s.PTS - delay
		}
		keys = append(keys, media.Rescale(at, t.Timescale, 1000))
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("no keyframes")
	}
	end := m.DurationMS()
	if o.Container != "fmp4" && len(segs) > 0 {
		end = segs[len(segs)-1].EndMS
	}
	keys = append(keys, end)
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-I-FRAMES-ONLY\n")
	longest := int64(1)
	for i, start := range keys[:len(keys)-1] {
		longest = max(longest, keys[i+1]-start)
	}
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:1\n", (longest+999)/1000)
	ext := "ts"
	if o.Container == "fmp4" {
		ext = "m4s"
		fmt.Fprintf(&b, "#EXT-X-MAP:URI=\"%s\"\n", quote(uri(o, "init"+o.Selector+".mp4")))
	}
	for i, start := range keys[:len(keys)-1] {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if keys[i+1] <= start {
			continue
		}
		fmt.Fprintf(&b, "#EXTINF:%.3f,\n%s\n", float64(keys[i+1]-start)/1000, uri(o, fmt.Sprintf("iframe-%d%s.%s", i+1, o.Selector, ext)))
		if o.MaxOutputBytes > 0 && int64(b.Len()) > o.MaxOutputBytes {
			return nil, fmt.Errorf("I-frame index exceeds response limit")
		}
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return []byte(b.String()), nil
}

func tsIFrames(ctx context.Context, m *media.Movie, segs []media.Segment, o Options) ([]byte, error) {
	type entry struct {
		iframeRange
		index int
	}
	var entries []entry
	for _, seg := range segs {
		_, ranges, e := transportStreamRanges(ctx, m, seg, o)
		if e != nil {
			return nil, e
		}
		for _, r := range ranges {
			entries = append(entries, entry{r, seg.Index})
		}
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("no keyframes")
	}
	var b strings.Builder
	var max int64 = 1
	duration := func(i int) int64 {
		end := m.DurationMS()
		if i+1 < len(entries) {
			end = entries[i+1].startMS
		}
		return end - entries[i].startMS
	}
	for i := range entries {
		if d := duration(i); d > max {
			max = d
		}
	}
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:4\n#EXT-X-I-FRAMES-ONLY\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:1\n", (max+999)/1000)
	for i, e := range entries {
		fmt.Fprintf(&b, "#EXTINF:%.3f,\n#EXT-X-BYTERANGE:%d@%d\n%s\n", float64(duration(i))/1000, e.size, e.offset, uri(o, fmt.Sprintf("seg-%d%s.ts", e.index, o.Selector)))
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return []byte(b.String()), nil
}
func IFrameSegment(ctx context.Context, m *media.Movie, index int, o Options) ([]byte, error) {
	for _, t := range m.Tracks {
		if t.Type != "video" {
			continue
		}
		n := 0
		for i := range t.Samples {
			if i%4096 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			s := t.Samples[i]
			if !s.Keyframe {
				continue
			}
			n++
			if n != index {
				continue
			}
			tc := *t
			tc.Samples = []media.Sample{s}
			mc := *m
			mc.Tracks = []*media.Track{&tc}
			start := media.Rescale(s.DTS, t.Timescale, 1000)
			end := media.Rescale(s.DTS+int64(s.Duration), t.Timescale, 1000) + 1
			if o.MaxOutputBytes > 0 && int64(s.Size) > o.MaxOutputBytes {
				return nil, fmt.Errorf("I-frame exceeds response limit")
			}
			if o.Container == "mpegts" {
				return Segment(ctx, &mc, media.Segment{Index: index, StartMS: start, EndMS: end, Timescale: t.Timescale, Start: s.DTS, Duration: max(1, int64(s.Duration)), VideoStartDTS: s.DTS, VideoEndDTS: s.DTS + max(1, int64(s.Duration)), VideoTrackIndex: t.Index}, o)
			}
			return Segment(ctx, &mc, media.Segment{Index: index, StartMS: start, EndMS: end}, o)
		}
	}
	return nil, fmt.Errorf("iframe index out of range")
}
