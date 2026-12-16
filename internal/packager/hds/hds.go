// Package hds implements Adobe HTTP Dynamic Streaming (F4M, bootstrap and F4F).
package hds

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"go-vod/internal/drm"
	"go-vod/internal/media"
	"go-vod/internal/packager"
	"go-vod/internal/packager/mp4"
	"math"
	"sort"
	"strings"
)

type Options struct {
	BaseURL, Selector    string
	Live, EndList        bool
	Key, IV, DRMMetadata []byte
	ClearLeadSegments    int
	TrackSegments        func(sequence int, track *media.Track) ([]media.Segment, error)
	GenerateMoof         bool
	SequenceDRMMetadata  map[int][]byte
}

func esc(s string) string { var b bytes.Buffer; _ = xml.EscapeText(&b, []byte(s)); return b.String() }
func spec(s media.Sequence, i int) string {
	return packager.SequenceSelector(s, i)
}
func Bootstrap(segs []media.Segment, live, end bool) ([]byte, error) {
	if len(segs) == 0 {
		return nil, fmt.Errorf("empty bootstrap")
	}
	asrt := mp4.FullBox("asrt", 0, 0, []byte{0}, mp4.U32(1), mp4.U32(1), mp4.U32(uint32(segs[len(segs)-1].Index)))
	var runs []byte
	count := uint32(0)
	for i, s := range segs {
		if i > 0 && s.Index > segs[i-1].Index+1 {
			previous := segs[i-1]
			runs = append(runs, mp4.Join(mp4.U32(uint32(previous.Index+1)), mp4.U64(uint64(previous.EndMS)), mp4.U32(0), []byte{1})...)
			count++
		}
		if s.Discontinuity {
			runs = append(runs, mp4.Join(mp4.U32(uint32(s.Index)), mp4.U64(uint64(s.StartMS)), mp4.U32(0), []byte{3})...)
			count++
		}
		runs = append(runs, mp4.Join(mp4.U32(uint32(s.Index)), mp4.U64(uint64(s.StartMS)), mp4.U32(uint32(s.DurationMS())))...)
		count++
	}
	if !live || end {
		runs = append(runs, make([]byte, 17)...)
		count++
	}
	afrt := mp4.FullBox("afrt", 0, 0, mp4.U32(1000), []byte{0}, mp4.U32(count), runs)
	flag := byte(0)
	if live {
		flag = 0x20
	}
	return mp4.FullBox("abst", 0, 0, mp4.U32(1), []byte{flag}, mp4.U32(1000), mp4.U64(uint64(segs[len(segs)-1].EndMS)), mp4.U64(0), []byte{0, 0, 0, 0, 0, 1}, asrt, []byte{1}, afrt), nil
}
func Manifest(set *media.MediaSet, segments [][]media.Segment, o Options) ([]byte, error) {
	if set == nil || len(segments) != len(set.Sequences) {
		return nil, fmt.Errorf("invalid media set")
	}
	var b strings.Builder
	typ := "recorded"
	if set.Live || o.Live {
		typ = "live"
	}
	fmt.Fprintf(&b, "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<manifest xmlns=\"http://ns.adobe.com/f4m/1.0\"><id>go-vod</id><streamType>%s</streamType><deliveryType>streaming</deliveryType>", typ)
	if typ == "recorded" {
		fmt.Fprintf(&b, "<duration>%.3f</duration>", float64(set.DurationMS())/1000)
	}
	if len(o.DRMMetadata) > 0 {
		fmt.Fprintf(&b, "<drmAdditionalHeader id=\"drmMetadata1\">%s</drmAdditionalHeader>", base64.StdEncoding.EncodeToString(o.DRMMetadata))
	}
	for i := range set.Sequences {
		if metadata := o.SequenceDRMMetadata[i]; len(metadata) > 0 {
			fmt.Fprintf(&b, "<drmAdditionalHeader id=\"drmSequence%d\">%s</drmAdditionalHeader>", i, base64.StdEncoding.EncodeToString(metadata))
		}
	}
	bootstrapID := 0
	hasVideo := false
	for _, sequence := range set.Sequences {
		if sequence.Movie != nil {
			for _, track := range sequence.Movie.Tracks {
				hasVideo = hasVideo || track.Type == "video"
			}
		}
	}
	for i, s := range set.Sequences {
		if s.Movie == nil {
			continue
		}
		sequenceSpec := spec(s, i)
		if len(set.Sequences) == 1 && s.Index <= 1 && s.ID == "" {
			sequenceSpec = ""
		}
		type indexedTrack struct {
			track *media.Track
			index int
		}
		var videos, audios []indexedTrack
		for _, t := range s.Movie.Tracks {
			switch t.Type {
			case "video":
				if t.Codec != "avc1" && t.Codec != "avc3" {
					return nil, fmt.Errorf("HDS only supports AVC video")
				}
				index := len(videos) + 1
				if t.Index > 0 {
					index = int(t.Index)
				}
				videos = append(videos, indexedTrack{t, index})
			case "audio":
				index := len(audios) + 1
				if t.Index > 0 {
					index = int(t.Index)
				}
				audios = append(audios, indexedTrack{t, index})
			}
		}
		writeRendition := func(v, a *indexedTrack, alternate bool) error {
			suffix := sequenceSpec
			selected := *s.Movie
			selected.Tracks = nil
			var bw uint64
			if v != nil {
				suffix += fmt.Sprintf("-v%d", v.index)
				selected.Tracks = append(selected.Tracks, v.track)
				bw += packager.Bitrate(v.track)
			}
			if a != nil {
				suffix += fmt.Sprintf("-a%d", a.index)
				selected.Tracks = append(selected.Tracks, a.track)
				bw += packager.Bitrate(a.track)
			}
			plan := segments[i]
			if o.TrackSegments != nil {
				var err error
				plan, err = o.TrackSegments(i, selected.Tracks[0])
				if err != nil {
					return err
				}
			}
			boot, err := Bootstrap(plan, set.Live || o.Live, o.EndList || set.PresentationEnd)
			if err != nil {
				return err
			}
			if set.Live || o.Live {
				fmt.Fprintf(&b, "<bootstrapInfo profile=\"named\" id=\"bootstrap%d\" url=\"%s\"/>", bootstrapID, esc(o.BaseURL+"bootstrap"+suffix+".abst"))
			} else {
				fmt.Fprintf(&b, "<bootstrapInfo profile=\"named\" id=\"bootstrap%d\">%s</bootstrapInfo>", bootstrapID, base64.StdEncoding.EncodeToString(boot))
			}
			fmt.Fprintf(&b, "<media bitrate=\"%d\" url=\"%s\" bootstrapInfoId=\"bootstrap%d\"", bw/1000, esc(o.BaseURL+"frag"+suffix+"-"), bootstrapID)
			if v != nil {
				fmt.Fprintf(&b, " width=\"%d\" height=\"%d\"", v.track.Width, v.track.Height)
			}
			if alternate && a != nil {
				label, language := a.track.Label, a.track.Language
				if label == "" {
					label = s.Label
				}
				if label == "" {
					label = language
				}
				if language == "" {
					language = s.Language
				}
				fmt.Fprintf(&b, " type=\"audio\" alternate=\"true\" label=\"%s\" lang=\"%s\"", esc(label), esc(language))
			}
			if len(o.SequenceDRMMetadata[i]) > 0 {
				fmt.Fprintf(&b, " drmAdditionalHeaderId=\"drmSequence%d\"", i)
			} else if len(o.DRMMetadata) > 0 {
				b.WriteString(" drmAdditionalHeaderId=\"drmMetadata1\"")
			}
			fmt.Fprintf(&b, "><metadata>%s</metadata></media>", base64.StdEncoding.EncodeToString(metadata(&selected, typ == "live")))
			bootstrapID++
			return nil
		}
		var defaultAudio *indexedTrack
		if len(audios) > 0 {
			defaultAudio = &audios[0]
		}
		for j := range videos {
			if err := writeRendition(&videos[j], defaultAudio, false); err != nil {
				return nil, err
			}
		}
		for j := range audios {
			if j == 0 && len(videos) > 0 {
				continue
			}
			if err := writeRendition(nil, &audios[j], j > 0 || hasVideo); err != nil {
				return nil, err
			}
		}
	}
	b.WriteString("</manifest>\n")
	return []byte(b.String()), nil
}
func metadata(m *media.Movie, live bool) []byte {
	var fields []byte
	count := uint32(0)
	number := func(name string, value float64) {
		fields = mp4.Join(fields, mp4.U16(uint16(len(name))), []byte(name), []byte{0}, mp4.U64(math.Float64bits(value)))
		count++
	}
	if !live {
		number("duration", float64(m.DurationMS())/1000)
	}
	var size uint64
	for _, track := range m.Tracks {
		for _, sample := range track.Samples {
			size += uint64(sample.Size)
		}
		if track.Type == "video" {
			number("width", float64(track.Width))
			number("height", float64(track.Height))
			number("videodatarate", float64(packager.Bitrate(track))/1000)
			var minimum uint32
			for _, sample := range track.Samples {
				if sample.Duration > 0 && (minimum == 0 || sample.Duration < minimum) {
					minimum = sample.Duration
				}
			}
			fps := float64(0)
			if minimum > 0 {
				fps = float64(track.Timescale) / float64(minimum)
			}
			number("framerate", fps)
			number("videocodecid", 7)
		} else if track.Type == "audio" {
			number("audiodatarate", float64(packager.Bitrate(track))/1000)
			number("audiosamplerate", float64(track.SampleRate))
			bits := uint16(16)
			if len(track.SampleEntry) >= 28 {
				bits = binary.BigEndian.Uint16(track.SampleEntry[26:28])
			}
			number("audiosamplesize", float64(bits))
			stereo := byte(0)
			if track.Channels > 1 {
				stereo = 1
			}
			fields = mp4.Join(fields, mp4.U16(6), []byte("stereo"), []byte{1, stereo})
			count++
			codec := float64(10)
			if track.Codec == ".mp3" || track.Codec == "mp3 " {
				codec = 2
			}
			number("audiocodecid", codec)
		}
	}
	number("filesize", float64(size))
	return mp4.Join([]byte{2, 0, 10}, []byte("onMetaData"), []byte{8}, mp4.U32(count), fields, []byte{0, 0, 9})
}
func tag(kind byte, timestamp int64, payload []byte) []byte {
	n := len(payload)
	ts := uint32(timestamp)
	h := []byte{kind, byte(n >> 16), byte(n >> 8), byte(n), byte(ts >> 16), byte(ts >> 8), byte(ts), byte(ts >> 24), 0, 0, 0}
	return mp4.Join(h, payload, mp4.U32(uint32(n+11)))
}

// Fragment emits the Adobe mdat payload. Optional afra/moof indexes are not
// needed for independently addressable fragments (the original C supports this).
func Fragment(ctx context.Context, m *media.Movie, seg media.Segment, options ...Options) ([]byte, error) {
	var o Options
	if len(options) > 0 {
		o = options[0]
	}
	encrypt := len(o.Key) > 0 && seg.Index > o.ClearLeadSegments
	iv := o.IV
	if encrypt && len(iv) == 0 {
		iv = drm.SequenceIV(uint64(seg.Index))
	}
	if encrypt && (len(o.Key) != 16 || len(iv) != 16) {
		return nil, fmt.Errorf("HDS encryption requires 16-byte key and IV")
	}
	type item struct {
		t                          *media.Track
		s                          media.Sample
		ms                         int64
		tagOffset, rawOffset, size int
	}
	var items []item
	var data []byte
	type configTag struct {
		kind    byte
		payload []byte
	}
	var configs []configTag
	for _, t := range m.Tracks {
		if t.Encryption != nil {
			return nil, fmt.Errorf("encrypted HDS requires Adobe-specific encryption")
		}
		samples := media.SamplesInSegment(t, seg)
		if len(samples) == 0 {
			continue
		}
		switch t.Codec {
		case "avc1", "avc3":
			if len(t.CodecConfig) < 9 {
				return nil, fmt.Errorf("missing avcC")
			}
			configs = append(configs, configTag{9, mp4.Join([]byte{0x17, 0, 0, 0, 0}, t.CodecConfig[8:])})
		case "mp4a":
			asc, e := packager.AudioConfig(t)
			if e != nil {
				return nil, e
			}
			configs = append(configs, configTag{8, mp4.Join([]byte{0xaf, 0}, asc)})
		case ".mp3", "mp3 ":
		default:
			return nil, fmt.Errorf("unsupported HDS codec %s", t.Codec)
		}
		for _, s := range samples {
			shift := int64(0)
			if len(t.Samples) > 0 && t.Samples[0].DTS < 0 {
				shift = -t.Samples[0].DTS
			}
			items = append(items, item{t: t, s: s, ms: media.Rescale(s.DTS+shift, t.Timescale, 1000)})
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].ms < items[j].ms })
	writeConfigs := func(timestamp int64) {
		for _, config := range configs {
			data = append(data, tag(config.kind, timestamp, config.payload)...)
		}
	}
	var keyframes int
	for _, it := range items {
		if it.t.Type == "video" && it.s.Keyframe {
			keyframes++
		}
	}
	if keyframes == 0 {
		writeConfigs(seg.StartMS)
	}
	for i := range items {
		it := &items[i]
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		p, e := it.t.ReadSample(it.s)
		if e != nil {
			return nil, e
		}
		kind := byte(8)
		it.tagOffset = len(data)
		if it.t.Type == "video" && it.s.Keyframe {
			writeConfigs(it.ms)
		}
		rawHeader := 1
		if it.t.Codec == "mp4a" {
			rawHeader = 2
		} else if it.t.Type == "video" {
			rawHeader = 5
		}
		if encrypt {
			p, e = drm.AES128Encrypt(p, o.Key, iv)
			if e != nil {
				return nil, e
			}
			p = mp4.Join([]byte{1, 'S', 'E', 0, 0, 0, 17, 0x80}, iv, p)
		}
		switch it.t.Codec {
		case "avc1", "avc3":
			kind = 9
			f := byte(0x27)
			if it.s.Keyframe {
				f = 0x17
			}
			cto := media.Rescale(it.s.PTS, it.t.Timescale, 1000) - it.ms
			if cto < -(1<<23) || cto > 1<<23-1 {
				return nil, fmt.Errorf("HDS composition offset overflow")
			}
			p = mp4.Join([]byte{f, 1, byte(cto >> 16), byte(cto >> 8), byte(cto)}, p)
		case "mp4a":
			p = mp4.Join([]byte{0xaf, 1}, p)
		default:
			flags := byte(0x2f)
			if it.t.Channels == 1 {
				flags &= 0xfe
			}
			p = mp4.Join([]byte{flags}, p)
		}
		if encrypt {
			kind |= 0x20
		}
		it.rawOffset = 8 + len(data) + 11 + rawHeader
		it.size = len(p) - rawHeader
		if encrypt {
			it.rawOffset += 7
			it.size -= 7
		}
		data = append(data, tag(kind, it.ms, p)...)
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("no HDS samples")
	}
	if uint64(len(data)) > math.MaxUint32-8 {
		return nil, fmt.Errorf("HDS fragment too large")
	}
	mdat := mp4.Box("mdat", data)
	if !o.GenerateMoof {
		return mdat, nil
	}
	// HDS moof indexes the raw samples inside interleaved FLV tags. Each
	// sample gets its own trun because the intervening tag headers are not
	// ISO sample data. The tfhd absolute base points to the mdat box.
	buildMoof := func(base uint64) []byte {
		var trafs []byte
		for _, track := range m.Tracks {
			var runs []byte
			for _, it := range items {
				if it.t != track {
					continue
				}
				fields := mp4.Join(mp4.U32(1), mp4.U32(uint32(it.rawOffset)), mp4.U32(uint32(media.RescaleRound(int64(it.s.Duration), track.Timescale, 1000))), mp4.U32(uint32(it.size)))
				flags := uint32(0x301)
				version := byte(0)
				if track.Type == "video" {
					flags = 0xf01
					version = 1
					sampleFlags := uint32(0x1010000)
					if it.s.Keyframe {
						sampleFlags = 0x2000000
					}
					cto := media.RescaleRound(it.s.PTS-it.s.DTS, track.Timescale, 1000)
					fields = mp4.Join(fields, mp4.U32(sampleFlags), mp4.U32(uint32(int32(cto))))
				}
				runs = append(runs, mp4.FullBox("trun", version, flags, fields)...)
			}
			if len(runs) > 0 {
				trafs = append(trafs, mp4.Box("traf", mp4.FullBox("tfhd", 0, 3, mp4.U32(track.ID), mp4.U64(base), mp4.U32(1)), runs)...)
			}
		}
		return mp4.Box("moof", mp4.FullBox("mfhd", 0, 0, mp4.U32(uint32(seg.Index))), trafs)
	}
	afraSize := 21 + keyframes*16
	moof := buildMoof(0)
	base := uint64(afraSize + len(moof))
	moof = buildMoof(base)
	var entries []byte
	for _, it := range items {
		if it.t.Type != "video" || !it.s.Keyframe {
			continue
		}
		entries = mp4.Join(entries, mp4.U64(uint64(media.RescaleRound(it.s.PTS, it.t.Timescale, 1000))), mp4.U64(base+8+uint64(it.tagOffset)))
	}
	afra := mp4.FullBox("afra", 0, 0, []byte{0xc0}, mp4.U32(1000), mp4.U32(uint32(keyframes)), entries)
	return mp4.Join(afra, moof, mdat), nil
}

// FLV converts the HDS mdat payload to a standalone FLV for validation/tools.
func FLV(fragment []byte) ([]byte, error) {
	for len(fragment) >= 8 {
		n := int(binary.BigEndian.Uint32(fragment[:4]))
		if n < 8 || n > len(fragment) {
			break
		}
		if string(fragment[4:8]) == "mdat" {
			return mp4.Join([]byte{'F', 'L', 'V', 1, 5, 0, 0, 0, 9, 0, 0, 0, 0}, fragment[8:n]), nil
		}
		fragment = fragment[n:]
	}
	return nil, fmt.Errorf("invalid HDS mdat")
}
