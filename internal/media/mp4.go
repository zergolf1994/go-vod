package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
)

// ParseOptions limits allocations made from untrusted media metadata.
type ParseOptions struct {
	ParseHDLRName, ParseUDTAName bool
	MaxIndexBytes                int64 // decoded sample index allocation budget (default 512 MiB)
	LegacyTiming                 bool  // preserve nginx-vod source edit-list and mdhd-duration behavior
	MaxMetadataBytes             int64
	MaxSamples                   int
	MaxTracks                    int
	IgnoreEditList               bool
}

type atom struct {
	typ                 string
	start, size, header int64
	data                []byte
}

func u16(p []byte) uint16 { return binary.BigEndian.Uint16(p) }
func u32(p []byte) uint32 { return binary.BigEndian.Uint32(p) }
func u64(p []byte) uint64 { return binary.BigEndian.Uint64(p) }

func children(data []byte) ([]atom, error) {
	var out []atom
	for pos := 0; pos < len(data); {
		if len(out) >= 1<<20 {
			return nil, errors.New("MP4 child box count limit exceeded")
		}
		if len(data)-pos < 8 {
			return nil, errors.New("truncated MP4 box header")
		}
		n := uint64(u32(data[pos:]))
		h := 8
		if n == 1 {
			if len(data)-pos < 16 {
				return nil, errors.New("truncated extended box")
			}
			n = u64(data[pos+8:])
			h = 16
		}
		if n == 0 {
			n = uint64(len(data) - pos)
		}
		if n < uint64(h) || n > uint64(len(data)-pos) {
			return nil, fmt.Errorf("invalid %s box size", string(data[pos+4:pos+8]))
		}
		out = append(out, atom{typ: string(data[pos+4 : pos+8]), start: int64(pos), size: int64(n), header: int64(h), data: data[pos+h : pos+int(n)]})
		pos += int(n)
	}
	return out, nil
}
func find(atoms []atom, typ string) *atom {
	for i := range atoms {
		if atoms[i].typ == typ {
			return &atoms[i]
		}
	}
	return nil
}
func sub(a *atom, typ string) (*atom, error) {
	if a == nil {
		return nil, fmt.Errorf("missing parent for %s", typ)
	}
	c, e := children(a.data)
	if e != nil {
		return nil, e
	}
	return find(c, typ), nil
}
func required(a *atom, typ string) (*atom, error) {
	v, e := sub(a, typ)
	if e != nil {
		return nil, e
	}
	if v == nil {
		return nil, fmt.Errorf("missing %s box", typ)
	}
	return v, nil
}
func full(a *atom, n int) error {
	if a == nil || len(a.data) < n {
		return errors.New("truncated MP4 metadata")
	}
	return nil
}
func readExact(r io.ReaderAt, p []byte, off int64) error {
	n, e := r.ReadAt(p, off)
	if n != len(p) {
		if e == nil {
			e = io.ErrUnexpectedEOF
		}
		return e
	}
	return nil
}

type fragmentDefaults struct{ description, duration, size, flags uint32 }
type edit struct {
	duration  uint64
	mediaTime int64
}
type parseState struct {
	r        io.ReaderAt
	size     int64
	opts     ParseOptions
	count    int
	movie    *Movie
	defaults map[uint32]fragmentDefaults
	edits    map[uint32][]edit
	chapters map[uint32]bool
	mdat     []atom
}

// Parse reads MP4 metadata and sample indexes without loading media payloads.
// Both ordinary MP4 sample tables and ISO fragmented MP4 are supported.
func Parse(r io.ReaderAt, size int64, opts ParseOptions) (*Movie, error) {
	if r == nil || size < 8 {
		return nil, errors.New("invalid MP4 input")
	}
	if opts.MaxMetadataBytes <= 0 {
		opts.MaxMetadataBytes = 64 << 20
	}
	if opts.MaxIndexBytes <= 0 {
		opts.MaxIndexBytes = 512 << 20
	}
	if opts.MaxSamples <= 0 {
		opts.MaxSamples = 10_000_000
	}
	if opts.MaxTracks <= 0 {
		opts.MaxTracks = 256
	}
	p := &parseState{r: r, size: size, opts: opts, movie: &Movie{}, defaults: map[uint32]fragmentDefaults{}, edits: map[uint32][]edit{}}
	var roots []atom
	var metadataBytes int64
	var rootCount int64
	var h [16]byte
	var headerReady bool
	for off := int64(0); off < size; {
		rootCount++
		if rootCount > max(int64(1), opts.MaxMetadataBytes/64) {
			return nil, errors.New("MP4 root box count limit exceeded")
		}
		if size-off < 8 {
			return nil, errors.New("truncated MP4 root")
		}
		if !headerReady {
			if err := readExact(r, h[:8], off); err != nil {
				return nil, err
			}
		}
		headerReady = false
		n := uint64(u32(h[:]))
		if off == 0 && n == 0x1a45dfa3 {
			return nil, errors.New("unsupported EBML container (Matroska/WebM), MP4 required")
		}
		header := int64(8)
		if n == 1 {
			if size-off < 16 {
				return nil, errors.New("truncated extended root")
			}
			if err := readExact(r, h[8:], off+8); err != nil {
				return nil, err
			}
			n = u64(h[8:])
			header = 16
		}
		if n == 0 {
			n = uint64(size - off)
		}
		if n < uint64(header) || n > uint64(size-off) {
			return nil, errors.New("MP4 root size outside input")
		}
		a := atom{typ: string(h[4:8]), start: off, size: int64(n), header: header}
		if a.typ == "moov" || a.typ == "moof" {
			metadataBytes += a.size - header
			if metadataBytes > opts.MaxMetadataBytes {
				return nil, errors.New("MP4 metadata limit exceeded")
			}
			// A front-loaded moov usually ends immediately before mdat.
			// Include the next box header to avoid a separate range request.
			payload := a.size - header
			readSize := payload
			if a.typ == "moov" && size-off-a.size >= 8 {
				readSize += 8
				headerReady = true
			}
			data := make([]byte, readSize)
			if err := readExact(r, data, off+header); err != nil {
				return nil, err
			}
			if headerReady {
				copy(h[:8], data[payload:])
			}
			a.data = data[:payload:payload]
			roots = append(roots, a)
		}
		if a.typ == "mdat" {
			p.mdat = append(p.mdat, a)
		}
		off += int64(n)
	}
	moov := find(roots, "moov")
	if moov == nil {
		return nil, errors.New("MP4 has no moov")
	}
	if err := inflateMovie(moov, opts.MaxMetadataBytes-metadataBytes); err != nil {
		return nil, err
	}
	if err := p.parseMovie(moov); err != nil {
		return nil, err
	}
	for i := range roots {
		if roots[i].typ == "moof" {
			if err := p.parseFragment(&roots[i]); err != nil {
				return nil, err
			}
		}
	}
	// FFmpeg may mux a QuickTime chapter track using a text sample
	// entry. It is metadata, not a subtitle rendition. Keep it through
	// fragment parsing so tfhd offsets and sample counts remain validated.
	tracks := p.movie.Tracks[:0]
	for _, t := range p.movie.Tracks {
		if t.Type == "subtitle" && p.chapters[t.ID] {
			continue
		}
		tracks = append(tracks, t)
	}
	clear(p.movie.Tracks[len(tracks):])
	p.movie.Tracks = tracks
	for _, t := range p.movie.Tracks {
		if len(t.Samples) > 0 {
			t.InitialPTSDelay = t.Samples[0].PTS - t.Samples[0].DTS
		}
		t.LegacyTiming = opts.LegacyTiming
		if !opts.IgnoreEditList && len(p.edits[t.ID]) > 0 {
			apply := p.applyEdits
			if opts.LegacyTiming {
				apply = p.applyLegacyEdits
			}
			if err := apply(t, p.edits[t.ID]); err != nil {
				return nil, err
			}
		}
		if opts.LegacyTiming {
			// The legacy parser converts signed CTTS values to a nonnegative
			// composition delay, keeping the decode timeline unchanged.
			var shift int64
			if p.paddedVideoEdit(t) {
				// Permit removing only the delay common to every frame.
				// The remaining offset is needed for B-frame reordering.
				shift = -t.InitialPTSDelay
			}
			for _, s := range t.Samples {
				if s.DTS-s.PTS > shift {
					shift = s.DTS - s.PTS
				}
			}
			if shift < 0 {
				t.Duration -= t.InitialPTSDelay
				t.AlignEditPTS = true
			}
			for i := range t.Samples {
				if shift > 0 && t.Samples[i].PTS > math.MaxInt64-shift {
					return nil, errors.New("composition shift overflow")
				}
				t.Samples[i].PTS += shift
			}
			t.InitialPTSDelay += shift
		}
		if len(t.Samples) > 0 && t.Samples[0].DTS < 0 {
			t.DecodeTimeShift = -t.Samples[0].DTS
		}
		var end int64
		var bytes uint64
		t.SortedDTS = true
		for i, s := range t.Samples {
			if i > 0 && s.DTS < t.Samples[i-1].DTS {
				t.SortedDTS = false
			}
			if s.PTS > math.MaxInt64-int64(s.Duration) {
				return nil, errors.New("sample endpoint overflow")
			}
			if s.PTS+int64(s.Duration) > end {
				end = s.PTS + int64(s.Duration)
			}
			bytes += uint64(s.Size)
		}
		if t.Duration <= 0 || (!opts.LegacyTiming && len(p.edits[t.ID]) == 0) {
			t.Duration = end
		}
		if t.Duration > 1_000_000*int64(t.Timescale) {
			return nil, errors.New("track duration exceeds one million seconds")
		}
		if t.Duration > 0 {
			t.Bitrate = uint64(float64(bytes) * 8 * float64(t.Timescale) / float64(t.Duration))
		}
	}
	if p.movie.Timescale == 0 {
		p.movie.Timescale = 1000
	}
	var duration int64
	for _, t := range p.movie.Tracks {
		d := Rescale(t.Duration, t.Timescale, p.movie.Timescale)
		if opts.LegacyTiming {
			d = RescaleRound(t.Duration, t.Timescale, p.movie.Timescale)
		}
		if d > duration {
			duration = d
		}
	}
	if duration > 0 {
		p.movie.Duration = duration
	}
	if len(p.movie.Tracks) == 0 {
		return nil, errors.New("MP4 has no supported tracks")
	}
	indexes := map[string]uint32{}
	for _, t := range p.movie.Tracks {
		indexes[t.Type]++
		t.Index = indexes[t.Type]
	}
	return p.movie, nil
}

func (p *parseState) parseMovie(moov *atom) error {
	c, e := children(moov.data)
	if e != nil {
		return e
	}
	if mv := find(c, "mvhd"); mv != nil {
		if e = full(mv, 20); e != nil {
			return e
		}
		if mv.data[0] == 1 {
			if e = full(mv, 32); e != nil {
				return e
			}
			p.movie.Timescale = u32(mv.data[20:])
			d := u64(mv.data[24:])
			if d > math.MaxInt64 {
				return errors.New("movie duration overflow")
			}
			p.movie.Duration = int64(d)
		} else {
			p.movie.Timescale = u32(mv.data[12:])
			p.movie.Duration = int64(u32(mv.data[16:]))
		}
	}
	if p.movie.Timescale == 0 {
		return errors.New("invalid movie timescale")
	}
	if mvex := find(c, "mvex"); mvex != nil {
		xs, e := children(mvex.data)
		if e != nil {
			return e
		}
		for _, x := range xs {
			if x.typ == "trex" {
				if len(x.data) < 24 {
					return errors.New("truncated trex")
				}
				p.defaults[u32(x.data[4:])] = fragmentDefaults{u32(x.data[8:]), u32(x.data[12:]), u32(x.data[16:]), u32(x.data[20:])}
			}
		}
	}
	seen := map[uint32]bool{}
	for i := range c {
		if c[i].typ != "trak" {
			continue
		}
		if len(p.movie.Tracks) >= p.opts.MaxTracks {
			return errors.New("track limit exceeded")
		}
		t, e := p.parseTrack(&c[i])
		if e != nil {
			return e
		}
		if t == nil {
			continue
		}
		if t.ID == 0 || seen[t.ID] {
			return errors.New("duplicate or zero track ID")
		}
		seen[t.ID] = true
		if t.Type == "video" || t.Type == "audio" {
			ref, err := sub(&c[i], "tref")
			if err != nil {
				return err
			}
			if ref != nil {
				chap, err := sub(ref, "chap")
				if err != nil {
					return err
				}
				if chap != nil {
					if len(chap.data)%4 != 0 || len(chap.data)/4 > p.opts.MaxTracks {
						return errors.New("invalid chapter references")
					}
					if p.chapters == nil {
						p.chapters = map[uint32]bool{}
					}
					for j := 0; j < len(chap.data); j += 4 {
						p.chapters[u32(chap.data[j:])] = true
					}
				}
			}
		}
		p.movie.Tracks = append(p.movie.Tracks, t)
	}
	return nil
}

func (p *parseState) parseTrack(a *atom) (*Track, error) {
	tk, e := required(a, "tkhd")
	if e != nil {
		return nil, e
	}
	if e = full(tk, 84); e != nil {
		return nil, e
	}
	t := &Track{Reader: p.r, Default: true}
	if tk.data[0] == 1 {
		if e = full(tk, 96); e != nil {
			return nil, e
		}
		t.ID = u32(tk.data[20:])
		t.Width = uint16(u32(tk.data[88:]) >> 16)
		t.Height = uint16(u32(tk.data[92:]) >> 16)
	} else {
		t.ID = u32(tk.data[12:])
		t.Width = uint16(u32(tk.data[76:]) >> 16)
		t.Height = uint16(u32(tk.data[80:]) >> 16)
	}
	mdia, e := required(a, "mdia")
	if e != nil {
		return nil, e
	}
	hdlr, e := required(mdia, "hdlr")
	if e != nil {
		return nil, e
	}
	if e = full(hdlr, 12); e != nil {
		return nil, e
	}
	switch string(hdlr.data[8:12]) {
	case "vide":
		t.Type = "video"
	case "soun":
		t.Type = "audio"
	case "subt", "text", "sbtl", "clcp":
		t.Type = "subtitle"
	default:
		return nil, nil
	}
	if p.opts.ParseHDLRName && len(hdlr.data) > 24 {
		name := hdlr.data[24:]
		if int(name[0]) == len(name)-1 {
			name = name[1:]
		}
		t.Label = strings.TrimRight(string(name), "\x00")
	}
	if p.opts.ParseUDTAName && t.Label == "" {
		udta, err := sub(a, "udta")
		if err != nil {
			return nil, err
		}
		if udta != nil {
			name, err := sub(udta, "name")
			if err != nil {
				return nil, err
			}
			if name != nil {
				t.Label = string(name.data)
			}
		}
	}
	mdhd, e := required(mdia, "mdhd")
	if e != nil {
		return nil, e
	}
	if e = full(mdhd, 24); e != nil {
		return nil, e
	}
	langOff := 20
	if mdhd.data[0] == 1 {
		if e = full(mdhd, 36); e != nil {
			return nil, e
		}
		t.Timescale = u32(mdhd.data[20:])
		d := u64(mdhd.data[24:])
		if d > math.MaxInt64 {
			return nil, errors.New("track duration overflow")
		}
		t.Duration = int64(d)
		langOff = 32
	} else {
		t.Timescale = u32(mdhd.data[12:])
		t.Duration = int64(u32(mdhd.data[16:]))
	}
	if t.Timescale == 0 {
		return nil, errors.New("zero track timescale")
	}
	if t.Duration > 1_000_000*int64(t.Timescale) {
		return nil, errors.New("track duration exceeds one million seconds")
	}
	lang := u16(mdhd.data[langOff:])
	t.Language = string([]byte{byte((lang>>10)&31) + 96, byte((lang>>5)&31) + 96, byte(lang&31) + 96})
	minf, e := required(mdia, "minf")
	if e != nil {
		return nil, e
	}
	stbl, e := required(minf, "stbl")
	if e != nil {
		return nil, e
	}
	boxes, e := children(stbl.data)
	if e != nil {
		return nil, e
	}
	if e = p.parseDescription(t, find(boxes, "stsd")); e != nil {
		return nil, e
	}
	if e = p.parseSamples(t, boxes); e != nil {
		return nil, fmt.Errorf("track %d: %w", t.ID, e)
	}
	// Older encrypted sources put senc directly under trak. The C module
	// accepts this legacy placement in addition to stbl.
	if t.Encryption != nil && (len(t.Samples) == 0 || t.Samples[0].Encryption == nil) {
		if senc, err := sub(a, "senc"); err != nil {
			return nil, err
		} else if senc != nil {
			if err = parseSampleEncryption(t, senc, t.Samples); err != nil {
				return nil, err
			}
		}
	}
	if edts, _ := sub(a, "edts"); edts != nil {
		elst, e := required(edts, "elst")
		if e != nil {
			return nil, e
		}
		edits, e := parseEdits(elst)
		if e != nil {
			return nil, e
		}
		p.edits[t.ID] = edits
	}
	return t, nil
}

func (p *parseState) parseDescription(t *Track, a *atom) error {
	if e := full(a, 8); e != nil {
		return e
	}
	count := u32(a.data[4:])
	if count == 2 {
		entries, e := children(a.data[8:])
		if e != nil || len(entries) != 2 {
			return errors.New("invalid dual sample descriptions")
		}
		parseOne := func(v atom, out *Track) error {
			b := make([]byte, 8+v.size)
			binary.BigEndian.PutUint32(b[4:], 1)
			copy(b[8:], a.data[8+v.start:8+v.start+v.size])
			return p.parseDescription(out, &atom{data: b})
		}
		if e = parseOne(entries[0], t); e != nil {
			return e
		}
		second := *t
		second.Encryption = nil
		second.ClearLead = false
		if e = parseOne(entries[1], &second); e != nil {
			return e
		}
		if t.Encryption == nil || second.Encryption != nil || t.Codec != second.Codec || !bytes.Equal(t.CodecConfig, second.CodecConfig) {
			return errors.New("multiple differing codec descriptions unsupported")
		}
		t.ClearLead = true
		return nil
	}
	if count != 1 {
		return fmt.Errorf("unsupported sample-description count %d", count)
	}
	c, e := children(a.data[8:])
	if e != nil {
		return e
	}
	if len(c) != 1 {
		return errors.New("invalid stsd entries")
	}
	entry := c[0]
	t.Codec = entry.typ
	t.SampleEntry = append([]byte(nil), a.data[8:]...)
	start := 8
	switch t.Type {
	case "video":
		start = 78
		if len(entry.data) < 78 {
			return errors.New("truncated video sample entry")
		}
		t.Width = u16(entry.data[24:])
		t.Height = u16(entry.data[26:])
	case "audio":
		start = 28
		if len(entry.data) < 28 {
			return errors.New("truncated audio sample entry")
		}
		t.Channels = u16(entry.data[16:])
		t.SampleRate = u32(entry.data[24:]) >> 16
		version := u16(entry.data[8:])
		if version == 1 {
			start = 44
		}
		if version == 2 {
			start = 64
			if len(entry.data) >= 56 {
				rate := math.Float64frombits(u64(entry.data[32:]))
				if rate > 0 && rate <= math.MaxUint32 {
					t.SampleRate = uint32(rate)
				}
				ch := u32(entry.data[40:])
				if ch > 65535 {
					return errors.New("channel count overflow")
				}
				t.Channels = uint16(ch)
			}
		}
	}
	if len(entry.data) < start {
		return errors.New("truncated sample entry extensions")
	}
	ex, e := children(entry.data[start:])
	if e != nil {
		if t.Type == "subtitle" {
			return nil
		}
		return e
	}
	for _, x := range ex {
		switch x.typ {
		case "avcC", "hvcC", "av1C", "vpcC", "esds", "dac3", "dec3", "dOps", "dfLa", "vttC":
			t.CodecConfig = append([]byte(nil), entry.data[start+int(x.start):start+int(x.start+x.size)]...)
		case "btrt":
			if len(x.data) >= 12 {
				t.Bitrate = uint64(u32(x.data[8:]))
			}
		case "pasp":
			if len(x.data) < 8 {
				return errors.New("truncated pixel aspect ratio")
			}
			t.PixelAspectRatioNum, t.PixelAspectRatioDen = u32(x.data), u32(x.data[4:])
			if t.PixelAspectRatioNum == 0 || t.PixelAspectRatioDen == 0 {
				return errors.New("invalid pixel aspect ratio")
			}
		case "sinf":
			if err := parseProtection(t, &x); err != nil {
				return err
			}
		case "wave":
			xx, err := children(x.data)
			if err != nil {
				return err
			}
			if es := find(xx, "esds"); es != nil {
				t.CodecConfig = append([]byte(nil), x.data[es.start:es.start+es.size]...)
			}
		}
	}
	if t.Codec == "mp4a" && len(t.CodecConfig) > 12 && string(t.CodecConfig[4:8]) == "esds" {
		object, asc, e := decoderDescriptor(t.CodecConfig[12:], 0)
		if e != nil {
			return e
		}
		t.ObjectType = object
		switch object {
		case 0x69, 0x6b:
			t.Codec = ".mp3"
		case 0xa9:
			t.Codec = "dtsc"
		}
		if t.Codec == "mp4a" && len(asc) > 0 {
			rate, channels, e := aacParameters(asc)
			if e != nil {
				return e
			}
			if rate > 0 {
				t.SampleRate = rate
			}
			if channels > 0 {
				t.Channels = channels
			}
		}
	}
	switch t.Codec {
	case "dva1", "h264", "H264":
		t.Codec = "avc1"
	case "dvh1":
		t.Codec = "hvc1"
	}
	readBitstreamAspect(t)
	return nil
}

func aacDescriptor(data []byte) ([]byte, error) {
	_, asc, err := decoderDescriptor(data, 0)
	return asc, err
}
func decoderDescriptor(data []byte, depth int) (byte, []byte, error) {
	if depth > 16 {
		return 0, nil, errors.New("MPEG descriptor nesting limit exceeded")
	}
	var object byte
	for pos := 0; pos < len(data); {
		tag := data[pos]
		pos++
		size := 0
		ended := false
		for i := 0; i < 4; i++ {
			if pos >= len(data) {
				return 0, nil, errors.New("truncated MPEG descriptor")
			}
			v := data[pos]
			pos++
			size = size<<7 | int(v&0x7f)
			if v&0x80 == 0 {
				ended = true
				break
			}
		}
		if !ended || size > len(data)-pos {
			return 0, nil, errors.New("invalid MPEG descriptor length")
		}
		body := data[pos : pos+size]
		pos += size
		switch tag {
		case 5:
			return object, body, nil
		case 3:
			if len(body) < 3 {
				return 0, nil, errors.New("truncated ES descriptor")
			}
			skip := 3
			flags := body[2]
			if flags&0x80 != 0 {
				skip += 2
			}
			if flags&0x40 != 0 {
				if skip >= len(body) {
					return 0, nil, errors.New("truncated ES URL")
				}
				skip += 1 + int(body[skip])
			}
			if flags&0x20 != 0 {
				skip += 2
			}
			if skip > len(body) {
				return 0, nil, errors.New("invalid ES flags")
			}
			if obj, b, e := decoderDescriptor(body[skip:], depth+1); e != nil || obj != 0 || len(b) > 0 {
				return obj, b, e
			}
		case 4:
			if len(body) < 13 {
				return 0, nil, errors.New("truncated decoder config descriptor")
			}
			object = body[0]
			_, asc, e := decoderDescriptor(body[13:], depth+1)
			return object, asc, e
		}
	}
	return object, nil, nil
}
func aacParameters(asc []byte) (uint32, uint16, error) {
	pos := 0
	read := func(n int) (uint32, error) {
		if n > len(asc)*8-pos {
			return 0, errors.New("truncated AAC AudioSpecificConfig")
		}
		var v uint32
		for i := 0; i < n; i++ {
			v = v<<1 | uint32(asc[pos/8]>>(7-pos%8)&1)
			pos++
		}
		return v, nil
	}
	object, e := read(5)
	if e != nil {
		return 0, 0, e
	}
	if object == 31 {
		x, e := read(6)
		if e != nil {
			return 0, 0, e
		}
		object = x + 32
	}
	rates := []uint32{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}
	readRate := func() (uint32, error) {
		i, e := read(4)
		if e != nil {
			return 0, e
		}
		if i == 15 {
			return read(24)
		}
		if i >= uint32(len(rates)) {
			return 0, errors.New("reserved AAC sample frequency")
		}
		return rates[i], nil
	}
	rate, e := readRate()
	if e != nil {
		return 0, 0, e
	}
	channels, e := read(4)
	if e != nil {
		return 0, 0, e
	}
	if object == 5 || object == 29 {
		rate, e = readRate()
		if e != nil {
			return 0, 0, e
		}
		object, e = read(5)
		if e != nil {
			return 0, 0, e
		}
		if object == 31 {
			if _, e = read(6); e != nil {
				return 0, 0, e
			}
		}
	}
	counts := []uint16{0, 1, 2, 3, 4, 5, 6, 8}
	if channels >= uint32(len(counts)) {
		return 0, 0, errors.New("reserved AAC channel configuration")
	}
	return rate, counts[channels], nil
}

func parseProtection(t *Track, a *atom) error {
	c, e := children(a.data)
	if e != nil {
		return e
	}
	fr := find(c, "frma")
	if e = full(fr, 4); e != nil {
		return e
	}
	t.Codec = string(fr.data[:4])
	sc := find(c, "schm")
	if e = full(sc, 8); e != nil {
		return e
	}
	enc := &Encryption{Scheme: string(sc.data[4:8])}
	schi := find(c, "schi")
	te, e := required(schi, "tenc")
	if e != nil {
		return e
	}
	if e = full(te, 24); e != nil {
		return e
	}
	if te.data[0] > 0 {
		enc.CryptBlocks = te.data[5] >> 4
		enc.SkipBlocks = te.data[5] & 15
	}
	enc.IVSize = te.data[7]
	enc.KeyID = append([]byte(nil), te.data[8:24]...)
	if enc.IVSize == 0 && len(te.data) > 24 {
		n := int(te.data[24])
		if n != 8 && n != 16 {
			return errors.New("invalid constant IV size")
		}
		if len(te.data) < 25+n {
			return errors.New("truncated constant IV")
		}
		enc.ConstantIV = append([]byte(nil), te.data[25:25+n]...)
	}
	t.Encryption = enc
	return nil
}

type tableRun struct{ count, value uint32 }

func runs(a *atom) ([]tableRun, error) {
	if e := full(a, 8); e != nil {
		return nil, e
	}
	n := int(u32(a.data[4:]))
	if n > (len(a.data)-8)/8 {
		return nil, errors.New("truncated run table")
	}
	out := make([]tableRun, n)
	for i := range out {
		out[i] = tableRun{u32(a.data[8+i*8:]), u32(a.data[12+i*8:])}
	}
	return out, nil
}

func (p *parseState) parseSamples(t *Track, c []atom) error {
	sz := find(c, "stsz")
	z2 := find(c, "stz2")
	var sizes []uint32
	if sz != nil {
		if e := full(sz, 12); e != nil {
			return e
		}
		fixed := u32(sz.data[4:])
		n := u32(sz.data[8:])
		if uint64(n) > uint64(p.opts.MaxSamples-p.count) || uint64(n)+uint64(p.count) > uint64(p.opts.MaxIndexBytes/192) {
			return errors.New("sample limit exceeded")
		}
		if fixed == 0 && uint64(n) > uint64((len(sz.data)-12)/4) {
			return errors.New("truncated stsz")
		}
		sizes = make([]uint32, n)
		for i := range sizes {
			sizes[i] = fixed
			if fixed == 0 {
				sizes[i] = u32(sz.data[12+i*4:])
			}
		}
	} else if z2 != nil {
		if e := full(z2, 12); e != nil {
			return e
		}
		bits := int(z2.data[7])
		n := u32(z2.data[8:])
		if bits != 4 && bits != 8 && bits != 16 {
			return errors.New("invalid stz2 field size")
		}
		if uint64(n) > uint64(p.opts.MaxSamples-p.count) || uint64(n)+uint64(p.count) > uint64(p.opts.MaxIndexBytes/192) || uint64(n)*uint64(bits) > uint64(len(z2.data)-12)*8 {
			return errors.New("invalid stz2 size")
		}
		sizes = make([]uint32, n)
		for i := range sizes {
			switch bits {
			case 4:
				v := z2.data[12+i/2]
				if i%2 == 0 {
					v >>= 4
				}
				sizes[i] = uint32(v & 15)
			case 8:
				sizes[i] = uint32(z2.data[12+i])
			case 16:
				sizes[i] = uint32(u16(z2.data[12+i*2:]))
			}
		}
	} else {
		return nil
	}
	if len(sizes) == 0 {
		return nil
	}
	p.count += len(sizes)
	t.Samples = make([]Sample, len(sizes))
	for i, n := range sizes {
		t.Samples[i].Size = n
		t.Samples[i].Keyframe = true
	}
	stts, e := runs(find(c, "stts"))
	if e != nil {
		return e
	}
	idx := 0
	dts := int64(0)
	for _, v := range stts {
		if v.count > uint32(len(sizes)-idx) {
			return errors.New("stts sample count mismatch")
		}
		for j := uint32(0); j < v.count; j++ {
			if dts > math.MaxInt64-int64(v.value) {
				return errors.New("timestamp overflow")
			}
			t.Samples[idx].DTS = dts
			t.Samples[idx].PTS = dts
			t.Samples[idx].Duration = v.value
			dts += int64(v.value)
			idx++
		}
	}
	if idx != len(sizes) {
		return errors.New("stts does not cover samples")
	}
	if dts > 1_000_000*int64(t.Timescale) {
		return errors.New("sample timeline exceeds one million seconds")
	}
	if ct := find(c, "ctts"); ct != nil {
		rr, e := runs(ct)
		if e != nil {
			return e
		}
		idx = 0
		for _, v := range rr {
			if v.count > uint32(len(sizes)-idx) {
				return errors.New("ctts count mismatch")
			}
			delay := int64(v.value)
			// Some encoders put signed B-frame offsets in version 0. Match
			// nginx-vod before the legacy timeline normalizes the PTS delay.
			if ct.data[0] == 1 || (ct.data[0] == 0 && p.opts.LegacyTiming && t.Type == "video") {
				delay = int64(int32(v.value))
			}
			for j := uint32(0); j < v.count; j++ {
				if delay > 0 && t.Samples[idx].DTS > math.MaxInt64-delay {
					return errors.New("PTS overflow")
				}
				t.Samples[idx].PTS = t.Samples[idx].DTS + delay
				idx++
			}
		}
		if idx != len(sizes) {
			return errors.New("ctts does not cover samples")
		}
	}
	if ss := find(c, "stss"); ss != nil {
		if e = full(ss, 8); e != nil {
			return e
		}
		n := u32(ss.data[4:])
		if uint64(n) > uint64((len(ss.data)-8)/4) {
			return errors.New("truncated stss")
		}
		for i := range t.Samples {
			t.Samples[i].Keyframe = false
		}
		for i := uint32(0); i < n; i++ {
			v := u32(ss.data[8+int(i)*4:])
			if v == 0 || int(v) > len(sizes) {
				return errors.New("invalid sync sample")
			}
			t.Samples[v-1].Keyframe = true
		}
	}
	sc := find(c, "stsc")
	if e = full(sc, 8); e != nil {
		return e
	}
	n := u32(sc.data[4:])
	if n == 0 || uint64(n) > uint64((len(sc.data)-8)/12) {
		return errors.New("invalid stsc")
	}
	type chunkRun struct{ first, count, description uint32 }
	cr := make([]chunkRun, n)
	for i := range cr {
		off := 8 + i*12
		cr[i] = chunkRun{u32(sc.data[off:]), u32(sc.data[off+4:]), u32(sc.data[off+8:])}
		if cr[i].first == 0 || cr[i].count == 0 || (cr[i].description != 1 && !(t.ClearLead && cr[i].description == 2)) || (i > 0 && cr[i].first <= cr[i-1].first) {
			return errors.New("invalid sample-to-chunk entry")
		}
	}
	if cr[0].first != 1 {
		return errors.New("stsc does not start at chunk 1")
	}
	co := find(c, "stco")
	width := 4
	if co == nil {
		co = find(c, "co64")
		width = 8
	}
	if e = full(co, 8); e != nil {
		return e
	}
	chunks := u32(co.data[4:])
	if uint64(chunks) > uint64((len(co.data)-8)/width) {
		return errors.New("truncated chunk offsets")
	}
	idx = 0
	run := 0
	for i := uint32(0); i < chunks; i++ {
		if run+1 < len(cr) && cr[run+1].first == i+1 {
			run++
		}
		off := 8 + int(i)*width
		pos := uint64(u32(co.data[off:]))
		if width == 8 {
			pos = u64(co.data[off:])
		}
		for j := uint32(0); j < cr[run].count; j++ {
			if idx >= len(sizes) {
				return errors.New("chunk table exceeds samples")
			}
			if pos > uint64(p.size) || uint64(sizes[idx]) > uint64(p.size)-pos {
				return errors.New("sample outside input")
			}
			t.Samples[idx].Offset = int64(pos)
			t.Samples[idx].DescriptionIndex = cr[run].description
			if !p.inMedia(int64(pos), int64(sizes[idx])) {
				return errors.New("sample outside mdat")
			}
			pos += uint64(sizes[idx])
			idx++
		}
	}
	if idx != len(sizes) {
		return errors.New("chunks do not cover samples")
	}
	return parseSampleEncryption(t, find(c, "senc"), t.Samples)
}

func (p *parseState) inMedia(off, n int64) bool {
	for _, a := range p.mdat {
		start := a.start + a.header
		if off >= start && off <= a.start+a.size && n <= a.start+a.size-off {
			return true
		}
	}
	return false
}
func parseEdits(a *atom) ([]edit, error) {
	if e := full(a, 8); e != nil {
		return nil, e
	}
	n := u32(a.data[4:])
	width := 12
	if a.data[0] == 1 {
		width = 20
	}
	if uint64(n) > uint64((len(a.data)-8)/width) {
		return nil, errors.New("truncated edit list")
	}
	out := make([]edit, n)
	for i := range out {
		off := 8 + i*width
		if width == 12 {
			out[i] = edit{uint64(u32(a.data[off:])), int64(int32(u32(a.data[off+4:])))}
			off += 8
		} else {
			out[i] = edit{u64(a.data[off:]), int64(u64(a.data[off+8:]))}
			off += 16
		}
		if u32(a.data[off:]) != 0x10000 {
			return nil, errors.New("unsupported non-unit edit rate")
		}
	}
	return out, nil
}
func (p *parseState) applyEdits(t *Track, edits []edit) error {
	if uint64(len(edits))*uint64(len(t.Samples)) > uint64(p.opts.MaxSamples)*16 {
		return errors.New("edit list processing budget exceeded")
	}
	maxOutput := p.opts.MaxSamples - (p.count - len(t.Samples))
	if byBytes := int(p.opts.MaxIndexBytes/192) - (p.count - len(t.Samples)); byBytes < maxOutput {
		maxOutput = byBytes
	}
	var out []Sample
	cursor := int64(0)
	for _, ed := range edits {
		if ed.duration > math.MaxInt64 {
			return errors.New("edit duration overflow")
		}
		length := Rescale(int64(ed.duration), p.movie.Timescale, t.Timescale)
		if length < 0 || cursor > math.MaxInt64-length {
			return errors.New("edit timeline overflow")
		}
		if ed.mediaTime == -1 {
			cursor += length
			continue
		}
		if length == 0 {
			continue
		}
		if ed.mediaTime < 0 {
			return errors.New("invalid edit media time")
		}
		end := ed.mediaTime + length
		if end < ed.mediaTime {
			return errors.New("edit endpoint overflow")
		}
		for _, s := range t.Samples {
			if s.PTS > math.MaxInt64-int64(s.Duration) {
				return errors.New("edit sample endpoint overflow")
			}
			if s.PTS+int64(s.Duration) <= ed.mediaTime || s.PTS >= end {
				if cursor == 0 && t.Type == "audio" && s.PTS+int64(s.Duration) <= ed.mediaTime {
					t.SourcePreroll = append(t.SourcePreroll, s)
				}
				continue
			}
			shift := cursor - ed.mediaTime
			if (shift > 0 && (s.DTS > math.MaxInt64-shift || s.PTS > math.MaxInt64-shift)) || (shift < 0 && (s.DTS < math.MinInt64-shift || s.PTS < math.MinInt64-shift)) {
				return errors.New("edited timestamp overflow")
			}
			s.DTS += shift
			s.PTS += shift
			if len(out)+len(t.SourcePreroll) >= maxOutput {
				return errors.New("edited sample index budget exceeded")
			}
			out = append(out, s)
		}
		if cursor == 0 && t.Type == "audio" {
			t.EditShift = ed.mediaTime
		}
		cursor += length
	}
	p.count += len(out) + len(t.SourcePreroll) - len(t.Samples)
	t.Samples = out
	t.Duration = cursor
	return nil
}

// Some muxers add constant padding to CTTS and mdhd, then cancel it
// with a single edit. Require both the first presentation time and the
// full decode duration to match, so trims and empty edits stay intact.
func (p *parseState) paddedVideoEdit(t *Track) bool {
	edits := p.edits[t.ID]
	if p.opts.IgnoreEditList || t.Type != "video" || len(edits) != 1 ||
		t.InitialPTSDelay <= 0 || edits[0].mediaTime != t.InitialPTSDelay ||
		len(t.Samples) == 0 || t.Samples[0].DTS != 0 {
		return false
	}
	last := t.Samples[len(t.Samples)-1]
	end := t.Duration - t.InitialPTSDelay
	return end > 0 && end-int64(last.Duration) == last.DTS &&
		edits[0].duration == uint64(RescaleRound(end, t.Timescale, p.movie.Timescale))
}

func (p *parseState) applyLegacyEdits(t *Track, edits []edit) error {
	if len(edits) == 0 {
		return nil
	}
	var empty int64
	start := edits[0].mediaTime
	if start == -1 {
		if edits[0].duration > math.MaxInt64 {
			return errors.New("edit duration overflow")
		}
		empty = RescaleRound(int64(edits[0].duration), p.movie.Timescale, t.Timescale)
		start = 0
		if len(edits) > 1 {
			start = edits[1].mediaTime
		}
	}
	if start < 0 {
		return errors.New("invalid edit media time")
	}
	// The C parser intentionally clamps a negative net offset; its source
	// timeline consequently includes AAC priming and does not trim to elst.
	if empty > 0 && t.Type == "video" && start == t.InitialPTSDelay && start > 0 {
		t.PresentationEdit = true
	}
	shift := empty - start
	if shift <= 0 {
		return nil
	}
	for i := range t.Samples {
		if t.Samples[i].PTS > math.MaxInt64-shift || t.Samples[i].DTS > math.MaxInt64-shift {
			return errors.New("edit timestamp overflow")
		}
		t.Samples[i].DTS += shift
		t.Samples[i].PTS += shift
	}
	return nil
}

func parseSampleEncryption(t *Track, a *atom, samples []Sample) error {
	if a == nil {
		return nil
	}
	if t.Encryption == nil {
		return errors.New("sample encryption without track encryption")
	}
	if e := full(a, 8); e != nil {
		return e
	}
	flags := u32(a.data[:4]) & 0xffffff
	pos := 4
	ivSize := int(t.Encryption.IVSize)
	if flags&1 != 0 {
		if len(a.data) < pos+20 {
			return errors.New("truncated senc override")
		}
		ivSize = int(a.data[pos+3])
		pos += 20
	}
	if len(a.data) < pos+4 {
		return errors.New("truncated senc count")
	}
	n := u32(a.data[pos:])
	pos += 4
	if int(n) != len(samples) {
		return errors.New("senc sample count mismatch")
	}
	if ivSize != 0 && ivSize != 8 && ivSize != 16 {
		return errors.New("invalid sample IV size")
	}
	for i := range samples {
		enc := &SampleEncryption{}
		if len(a.data)-pos < ivSize {
			return errors.New("truncated sample IV")
		}
		enc.IV = append([]byte(nil), a.data[pos:pos+ivSize]...)
		pos += ivSize
		if flags&2 != 0 {
			if len(a.data)-pos < 2 {
				return errors.New("truncated subsample count")
			}
			count := int(u16(a.data[pos:]))
			pos += 2
			if count > (len(a.data)-pos)/6 {
				return errors.New("truncated subsamples")
			}
			enc.Subsamples = make([]Subsample, count)
			var total uint64
			for j := range enc.Subsamples {
				enc.Subsamples[j] = Subsample{u16(a.data[pos:]), u32(a.data[pos+2:])}
				total += uint64(enc.Subsamples[j].Clear) + uint64(enc.Subsamples[j].Encrypted)
				pos += 6
			}
			if total > uint64(samples[i].Size) {
				return errors.New("subsamples exceed sample")
			}
		}
		samples[i].Encryption = enc
	}
	return nil
}

func (p *parseState) parseFragment(moof *atom) error {
	c, e := children(moof.data)
	if e != nil {
		return e
	}
	implicitBase := moof.start
	for _, traf := range c {
		if traf.typ != "traf" {
			continue
		}
		cc, e := children(traf.data)
		if e != nil {
			return e
		}
		tf := find(cc, "tfhd")
		if e = full(tf, 8); e != nil {
			return e
		}
		flags := u32(tf.data) & 0xffffff
		id := u32(tf.data[4:])
		var t *Track
		for _, v := range p.movie.Tracks {
			if v.ID == id {
				t = v
				break
			}
		}
		if t == nil {
			return fmt.Errorf("fragment references unknown track %d", id)
		}
		def := p.defaults[id]
		pos := 8
		base := implicitBase
		if flags&0x20000 != 0 {
			base = moof.start
		}
		if flags&1 != 0 {
			if len(tf.data)-pos < 8 {
				return errors.New("truncated tfhd offset")
			}
			v := u64(tf.data[pos:])
			if v > math.MaxInt64 {
				return errors.New("fragment base overflow")
			}
			base = int64(v)
			pos += 8
		}
		read := func() (uint32, error) {
			if len(tf.data)-pos < 4 {
				return 0, errors.New("truncated tfhd")
			}
			v := u32(tf.data[pos:])
			pos += 4
			return v, nil
		}
		if flags&2 != 0 {
			def.description, e = read()
			if e != nil {
				return e
			}
			if def.description != 1 && !(t.ClearLead && def.description == 2) {
				return errors.New("unsupported fragment sample description")
			}
		}
		if flags&8 != 0 {
			def.duration, e = read()
			if e != nil {
				return e
			}
		}
		if flags&16 != 0 {
			def.size, e = read()
			if e != nil {
				return e
			}
		}
		if flags&32 != 0 {
			def.flags, e = read()
			if e != nil {
				return e
			}
		}
		dts := int64(0)
		if len(t.Samples) > 0 {
			s := t.Samples[len(t.Samples)-1]
			dts = s.DTS + int64(s.Duration)
		}
		if dt := find(cc, "tfdt"); dt != nil {
			if e = full(dt, 8); e != nil {
				return e
			}
			if dt.data[0] == 1 {
				if e = full(dt, 12); e != nil {
					return e
				}
				v := u64(dt.data[4:])
				if v > math.MaxInt64 {
					return errors.New("fragment decode time overflow")
				}
				dts = int64(v)
			} else {
				dts = int64(u32(dt.data[4:]))
			}
		}
		begin := len(t.Samples)
		dataPos := base
		for _, tr := range cc {
			if tr.typ != "trun" {
				continue
			}
			if len(tr.data) < 8 {
				return errors.New("truncated trun")
			}
			fl := u32(tr.data) & 0xffffff
			count := u32(tr.data[4:])
			if uint64(count) > uint64(p.opts.MaxSamples-p.count) || uint64(count)+uint64(p.count) > uint64(p.opts.MaxIndexBytes/192) {
				return errors.New("sample limit exceeded")
			}
			p.count += int(count)
			q := 8
			next := func() (uint32, error) {
				if len(tr.data)-q < 4 {
					return 0, errors.New("truncated trun entry")
				}
				v := u32(tr.data[q:])
				q += 4
				return v, nil
			}
			if fl&1 != 0 {
				v, e := next()
				if e != nil {
					return e
				}
				dataPos = base + int64(int32(v))
			}
			firstFlags := def.flags
			if fl&4 != 0 {
				firstFlags, e = next()
				if e != nil {
					return e
				}
			}
			for i := uint32(0); i < count; i++ {
				s := Sample{Offset: dataPos, DTS: dts, PTS: dts, Size: def.size, Duration: def.duration, DescriptionIndex: def.description}
				sf := def.flags
				if i == 0 {
					sf = firstFlags
				}
				if fl&0x100 != 0 {
					s.Duration, e = next()
					if e != nil {
						return e
					}
				}
				if fl&0x200 != 0 {
					s.Size, e = next()
					if e != nil {
						return e
					}
				}
				if fl&0x400 != 0 {
					sf, e = next()
					if e != nil {
						return e
					}
				}
				if fl&0x800 != 0 {
					v, e := next()
					if e != nil {
						return e
					}
					off := int64(v)
					if tr.data[0] == 1 {
						off = int64(int32(v))
					}
					if off > 0 && dts > math.MaxInt64-off {
						return errors.New("fragment composition time overflow")
					}
					s.PTS = dts + off
				}
				s.Keyframe = sf&0x10000 == 0
				if dataPos < 0 || dataPos > p.size || int64(s.Size) > p.size-dataPos || !p.inMedia(dataPos, int64(s.Size)) {
					return errors.New("fragment sample outside mdat")
				}
				t.Samples = append(t.Samples, s)
				if dts > math.MaxInt64-int64(s.Duration) {
					return errors.New("fragment time overflow")
				}
				dts += int64(s.Duration)
				dataPos += int64(s.Size)
			}
		}
		implicitBase = dataPos
		if e = parseSampleEncryption(t, find(cc, "senc"), t.Samples[begin:]); e != nil {
			return e
		}
	}
	return nil
}

// Clip creates a view of a movie. Video starts at the next random access
// sample; samples and backing readers are shared, while track slices are copied.
func Clip(m *Movie, fromMS, toMS int64) (*Movie, error) {
	return clipAt(m, fromMS, toMS, true)
}
func clipAt(m *Movie, fromMS, toMS int64, align bool) (*Movie, error) {
	if m == nil || fromMS < 0 || toMS < 0 || (toMS != 0 && toMS <= fromMS) {
		return nil, errors.New("invalid clip range")
	}
	if toMS == 0 || toMS > m.DurationMS() {
		toMS = m.DurationMS()
	}
	if fromMS >= toMS {
		return nil, errors.New("clip starts after media end")
	}
	start := fromMS
	for _, t := range m.Tracks {
		if t.Type != "video" || !align {
			continue
		}
		target := Rescale(fromMS, 1000, t.Timescale)
		key := int64(math.MaxInt64)
		for _, s := range t.Samples {
			ts := s.PTS
			if t.LegacyTiming {
				ts = s.DTS
			}
			if s.Keyframe && ts >= target && ts < key {
				key = ts
			}
		}
		if key == math.MaxInt64 {
			return nil, errors.New("clip has no subsequent random access sample")
		}
		ms := Rescale(key, t.Timescale, 1000)
		if ms > start {
			start = ms
		}
	}
	if start >= toMS {
		return nil, errors.New("clip ends before first random access sample")
	}
	out := &Movie{Timescale: m.Timescale, Duration: Rescale(toMS-start, 1000, m.Timescale), ClipStartMS: start, DurationExplicit: true}
	for _, t := range m.Tracks {
		nt := *t
		if start > 0 {
			nt.SourcePreroll = nil
			nt.EditShift = 0
		}
		nt.Samples = nil
		from := Rescale(start, 1000, t.Timescale)
		to := Rescale(toMS, 1000, t.Timescale)
		samples := SamplesInSegment(t, Segment{StartMS: start, EndMS: toMS})
		if t.Type == "subtitle" {
			samples = nil
			for _, s := range t.Samples {
				end := s.PTS + int64(s.Duration)
				if end <= from || s.PTS >= to {
					continue
				}
				if s.PTS < from {
					s.PTS = from
					s.DTS = from
				}
				if end > to {
					end = to
				}
				s.Duration = uint32(end - s.PTS)
				samples = append(samples, s)
			}
		}
		for _, s := range samples {
			s.DTS -= from
			s.PTS -= from
			nt.Samples = append(nt.Samples, s)
		}
		nt.Duration = to - from
		nt.DecodeTimeShift = 0
		if len(nt.Samples) > 0 && nt.Samples[0].DTS < 0 {
			nt.DecodeTimeShift = -nt.Samples[0].DTS
		}
		if len(nt.Samples) > 0 {
			out.Tracks = append(out.Tracks, &nt)
		}
	}
	if len(out.Tracks) == 0 {
		return nil, errors.New("clip contains no samples")
	}
	for _, p := range m.Parts {
		a, b := p.StartMS, p.EndMS
		if a < start {
			a = start
		}
		if b > toMS {
			b = toMS
		}
		if b <= a {
			continue
		}
		part, e := clipAt(p.Movie, a-p.StartMS, b-p.StartMS, false)
		if e != nil {
			return nil, e
		}
		out.Parts = append(out.Parts, Part{StartMS: a - start, EndMS: b - start, Movie: part})
	}
	return out, nil
}

// Select filters by one-based track indexes within each media type. A zero index
// means all tracks of that type; nil means no restriction, an empty slice none.
func Select(m *Movie, videoIDs, audioIDs []uint32, langs []string) *Movie {
	if m == nil {
		return nil
	}
	out := &Movie{Timescale: m.Timescale, Duration: m.Duration, ClipStartMS: m.ClipStartMS, DurationExplicit: m.DurationExplicit}
	counts := map[string]uint32{}
	for _, t := range m.Tracks {
		counts[t.Type]++
		index := t.Index
		if index == 0 {
			index = counts[t.Type]
		}
		ids := []uint32(nil)
		switch t.Type {
		case "video":
			ids = videoIDs
		case "audio":
			ids = audioIDs
		}
		keep := ids == nil
		for _, id := range ids {
			if id == 0 || id == index {
				keep = true
			}
		}
		if keep && len(langs) > 0 && t.Type != "video" {
			keep = false
			for _, l := range langs {
				if strings.EqualFold(l, t.Language) {
					keep = true
				}
			}
		}
		if keep {
			nt := *t
			out.Tracks = append(out.Tracks, &nt)
		}
	}
	for _, p := range m.Parts {
		np := p
		np.Movie = Select(p.Movie, videoIDs, audioIDs, langs)
		out.Parts = append(out.Parts, np)
	}
	// A direct source's duration is the longest selected track. Mapped clip
	// durations remain explicit, so selecting tracks cannot collapse its gaps.
	if !m.DurationExplicit && len(m.Parts) == 0 && len(out.Tracks) > 0 && out.Tracks[0].LegacyTiming {
		out.Duration = 0
		for _, t := range out.Tracks {
			if d := RescaleRound(t.Duration, t.Timescale, out.Timescale); d > out.Duration {
				out.Duration = d
			}
		}
	}
	return out
}

// SortSamples is useful when importing generated packet streams with preserved
// decode timestamps; compressed B frames must never be sorted by presentation.
func SortSamples(t *Track) {
	sort.SliceStable(t.Samples, func(i, j int) bool { return t.Samples[i].DTS < t.Samples[j].DTS })
}
