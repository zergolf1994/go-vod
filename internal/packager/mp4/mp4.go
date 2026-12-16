// Package mp4 writes ISO BMFF initialization, media and progressive files.
package mp4

import (
	"context"
	"encoding/binary"
	"fmt"
	"go-vod/internal/media"
	"math"
)

func U16(n uint16) []byte { b := make([]byte, 2); binary.BigEndian.PutUint16(b, n); return b }
func U32(n uint32) []byte { b := make([]byte, 4); binary.BigEndian.PutUint32(b, n); return b }
func U64(n uint64) []byte { b := make([]byte, 8); binary.BigEndian.PutUint64(b, n); return b }
func Join(parts ...[]byte) []byte {
	var n int
	for _, p := range parts {
		n += len(p)
	}
	b := make([]byte, 0, n)
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}
func Box(typ string, parts ...[]byte) []byte {
	payloadSize := 0
	for _, p := range parts {
		payloadSize += len(p)
	}
	out := make([]byte, 4, 4+len(typ)+payloadSize)
	binary.BigEndian.PutUint32(out, uint32(payloadSize+8))
	out = append(out, typ...)
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}
func FullBox(typ string, version byte, flags uint32, parts ...[]byte) []byte {
	h := U32(flags & 0xffffff)
	h[0] = version
	return Box(typ, append([][]byte{h}, parts...)...)
}

var matrix = Join(U32(0x10000), U32(0), U32(0), U32(0), U32(0x10000), U32(0), U32(0), U32(0), U32(0x40000000))

func language(s string) uint16 {
	if len(s) != 3 {
		s = "und"
	}
	return (uint16(s[0]&31) << 10) | (uint16(s[1]&31) << 5) | uint16(s[2]&31)
}
func rawSampleEntry(t *media.Track) ([]byte, error) {
	if len(t.SampleEntry) >= 16 {
		return append([]byte(nil), t.SampleEntry...), nil
	}
	common := Join(make([]byte, 6), U16(1))
	switch t.Type {
	case "video":
		if len(t.CodecConfig) == 0 {
			return nil, fmt.Errorf("track %d has no codec configuration", t.ID)
		}
		return Box(t.Codec, common, make([]byte, 16), U16(t.Width), U16(t.Height), U32(0x480000), U32(0x480000), U32(0), U16(1), make([]byte, 32), U16(24), U16(0xffff), t.CodecConfig), nil
	case "audio":
		return Box(t.Codec, common, make([]byte, 8), U16(t.Channels), U16(16), U32(0), U32(t.SampleRate<<16), t.CodecConfig), nil
	case "subtitle":
		return Box(t.Codec, common, t.CodecConfig), nil
	}
	return nil, fmt.Errorf("unsupported track type %q", t.Type)
}
func sampleEntry(t *media.Track) ([]byte, error) {
	b, e := rawSampleEntry(t)
	if e != nil {
		return nil, e
	}
	if t.Type == "subtitle" && t.Codec == "stpp" {
		return b, nil // stpp carries three NUL-terminated strings, not child boxes.
	}
	start := 16
	if t.Type == "video" {
		start = 86
	} else if t.Type == "audio" {
		start = 36
	}
	if start > len(b) {
		return nil, fmt.Errorf("truncated sample entry")
	}
	out := append([]byte(nil), b[:start]...)
	format := string(b[4:8])
	if format == "encv" || format == "enca" {
		format = t.Codec
	}
	for pos := start; pos < len(b); {
		if pos+8 > len(b) {
			return nil, fmt.Errorf("truncated sample entry child")
		}
		n := int(binary.BigEndian.Uint32(b[pos : pos+4]))
		if n < 8 || n > len(b)-pos {
			return nil, fmt.Errorf("invalid sample entry child")
		}
		if string(b[pos+4:pos+8]) != "sinf" {
			out = append(out, b[pos:pos+n]...)
		} else {
			for child := pos + 8; child+8 <= pos+n; {
				length := int(binary.BigEndian.Uint32(b[child : child+4]))
				if length < 8 || child+length > pos+n {
					return nil, fmt.Errorf("invalid protection child")
				}
				if string(b[child+4:child+8]) == "frma" && length >= 12 {
					format = string(b[child+8 : child+12])
				}
				child += length
			}
		}
		pos += n
	}
	copy(out[4:8], format)
	if enc := t.Encryption; enc != nil {
		if len(enc.KeyID) != 16 {
			return nil, fmt.Errorf("CENC key ID must be 16 bytes")
		}
		if enc.Scheme != "cenc" && enc.Scheme != "cbcs" {
			return nil, fmt.Errorf("unsupported CENC scheme %s", enc.Scheme)
		}
		version := byte(0)
		pattern := byte(0)
		if enc.Scheme == "cbcs" {
			version = 1
			pattern = (enc.CryptBlocks&15)<<4 | enc.SkipBlocks&15
		}
		payload := Join([]byte{0, pattern, 1, enc.IVSize}, enc.KeyID)
		if enc.IVSize == 0 {
			if len(enc.ConstantIV) != 8 && len(enc.ConstantIV) != 16 {
				return nil, fmt.Errorf("missing constant IV")
			}
			payload = append(payload, byte(len(enc.ConstantIV)))
			payload = append(payload, enc.ConstantIV...)
		}
		sinf := Box("sinf", Box("frma", []byte(format)), FullBox("schm", 0, 0, []byte(enc.Scheme), U32(0x10000)), Box("schi", FullBox("tenc", version, 0, payload)))
		out = append(out, sinf...)
		if t.Type == "video" {
			copy(out[4:8], "encv")
		} else {
			copy(out[4:8], "enca")
		}
	}
	binary.BigEndian.PutUint32(out[:4], uint32(len(out)))
	return out, nil
}
func validate(m *media.Movie) error {
	if m == nil || len(m.Tracks) == 0 {
		return fmt.Errorf("movie has no tracks")
	}
	seen := map[uint32]bool{}
	for _, t := range m.Tracks {
		if t == nil || t.ID == 0 || t.Timescale == 0 {
			return fmt.Errorf("invalid track")
		}
		if seen[t.ID] {
			return fmt.Errorf("duplicate track ID %d", t.ID)
		}
		seen[t.ID] = true
	}
	return nil
}
func mvhd(m *media.Movie) []byte {
	return FullBox("mvhd", 1, 0, make([]byte, 16), U32(1000), U64(uint64(m.DurationMS())), U32(0x10000), U16(0x100), make([]byte, 10), matrix, make([]byte, 24), U32(0xffffffff))
}
func trackBox(t *media.Track, stbl []byte) []byte {
	vol := uint16(0)
	hdlr := "vide"
	mh := FullBox("vmhd", 0, 1, make([]byte, 8))
	if t.Type == "audio" {
		vol = 0x100
		hdlr = "soun"
		mh = FullBox("smhd", 0, 0, make([]byte, 4))
	} else if t.Type == "subtitle" {
		hdlr = "subt"
		mh = FullBox("nmhd", 0, 0)
	}
	tkhd := FullBox("tkhd", 1, 7, make([]byte, 16), U32(t.ID), U32(0), U64(uint64(media.Rescale(t.Duration, t.Timescale, 1000))), make([]byte, 8), U16(0), U16(0), U16(vol), U16(0), matrix, U32(uint32(t.Width)<<16), U32(uint32(t.Height)<<16))
	mdhd := FullBox("mdhd", 1, 0, make([]byte, 16), U32(t.Timescale), U64(uint64(t.Duration)), U16(language(t.Language)), U16(0))
	handler := FullBox("hdlr", 0, 0, U32(0), []byte(hdlr), make([]byte, 12), []byte("go-vod\x00"))
	dinf := Box("dinf", FullBox("dref", 0, 0, U32(1), FullBox("url ", 0, 1)))
	var edit []byte
	if t.Type == "video" && t.FragmentEditDelay > 0 {
		// Keep unsigned decode time and the original composition offsets.
		// elst uses movie ticks for duration and media ticks for media_time.
		edit = Box("edts", FullBox("elst", 1, 0, U32(1), U64(uint64(media.RescaleRound(t.Duration, t.Timescale, 1000))), U64(uint64(t.FragmentEditDelay)), U16(1), U16(0)))
	}
	return Box("trak", tkhd, edit, Box("mdia", mdhd, handler, Box("minf", mh, dinf, stbl)))
}
func ftyp() []byte { return Box("ftyp", []byte("iso6"), U32(1), []byte("iso6isommp41dash")) }

// Decode timelines in BMFF are unsigned. Keep presentation timestamps intact
// by moving a negative initial DTS into the signed composition-time offsets.
func decodeShift(t *media.Track) int64 {
	if t.DecodeTimeShift > 0 {
		return t.DecodeTimeShift
	}
	if len(t.Samples) > 0 && t.Samples[0].DTS < 0 {
		return -t.Samples[0].DTS
	}
	return 0
}

// A padded edit has already been removed from the decode timeline.
// Express the remaining reorder delay in signed CTTS/trun offsets only.
func compositionShift(t *media.Track, shift int64) int64 {
	if t.AlignEditPTS {
		shift += t.InitialPTSDelay
	}
	return shift
}

func Init(m *media.Movie) ([]byte, error) {
	if err := validate(m); err != nil {
		return nil, err
	}
	parts := [][]byte{mvhd(m)}
	var trex [][]byte
	for _, t := range m.Tracks {
		entry, err := sampleEntry(t)
		if err != nil {
			return nil, err
		}
		count := uint32(1)
		if t.ClearLead && t.Encryption != nil {
			clear := *t
			clear.Encryption = nil
			clearEntry, e := sampleEntry(&clear)
			if e != nil {
				return nil, e
			}
			entry = append(entry, clearEntry...)
			count = 2
		}
		stbl := Box("stbl", FullBox("stsd", 0, 0, U32(count), entry), FullBox("stts", 0, 0, U32(0)), FullBox("stsc", 0, 0, U32(0)), FullBox("stsz", 0, 0, U32(0), U32(0)), FullBox("stco", 0, 0, U32(0)))
		parts = append(parts, trackBox(t, stbl))
		trex = append(trex, FullBox("trex", 0, 0, U32(t.ID), U32(1), U32(0), U32(0), U32(0)))
	}
	parts = append(parts, Box("mvex", trex...))
	return Join(ftyp(), Box("moov", parts...)), nil
}

type SampleRef struct {
	Track  *media.Track
	Sample media.Sample
}

// FragmentLayout returns the contiguous headers and ordered sample references.
// Each trun data offset is relative to the beginning of the returned moof.
func FragmentLayout(m *media.Movie, seg media.Segment) ([]byte, []SampleRef, error) {
	return fragmentLayout(m, seg, nil)
}

// FragmentLayoutExtra inserts a protocol-specific traf child (for example PIFF tfxd).
func FragmentLayoutExtra(m *media.Movie, seg media.Segment, extra func(*media.Track) []byte) ([]byte, []SampleRef, error) {
	return fragmentLayout(m, seg, extra)
}
func fragmentLayout(m *media.Movie, seg media.Segment, extra func(*media.Track) []byte) ([]byte, []SampleRef, error) {
	if err := validate(m); err != nil {
		return nil, nil, err
	}
	if seg.Index < 1 || seg.EndMS <= seg.StartMS {
		return nil, nil, fmt.Errorf("invalid segment")
	}
	var refs []SampleRef
	var trafs [][]byte
	var lengths []uint32
	var total uint64
	for _, t := range m.Tracks {
		samples := media.SamplesInSegment(t, seg)
		if len(samples) == 0 {
			continue
		}
		var entries []byte
		var size uint64
		shift := decodeShift(t)
		bias := compositionShift(t, shift)
		for _, s := range samples {
			if s.DTS+shift < 0 {
				return nil, nil, fmt.Errorf("decode timeline is not ordered")
			}
			n := s.Size
			if s.InlineData() != nil {
				n = uint32(len(s.InlineData()))
			}
			size += uint64(n)
			flags := uint32(0x1010000)
			if s.Keyframe || t.Type != "video" {
				flags = 0x2000000
			}
			entries = append(entries, Join(U32(s.Duration), U32(n), U32(flags), U32(uint32(int32(s.PTS-s.DTS-bias))))...)
			refs = append(refs, SampleRef{t, s})
		}
		if size > math.MaxInt32 || total+size > math.MaxInt32 {
			return nil, nil, fmt.Errorf("fragment exceeds 2 GiB")
		}
		lengths = append(lengths, uint32(size))
		total += size
		tfhd := FullBox("tfhd", 0, 0x020000, U32(t.ID))
		if t.SampleDescriptionIndex > 0 {
			tfhd = FullBox("tfhd", 0, 0x020002, U32(t.ID), U32(t.SampleDescriptionIndex))
		}
		tfdt := FullBox("tfdt", 1, 0, U64(uint64(samples[0].DTS+shift)))
		trun := FullBox("trun", 1, 0xf01, U32(uint32(len(samples))), U32(0), entries)
		children := [][]byte{tfhd, tfdt, trun}
		if t.Encryption != nil && t.SampleDescriptionIndex != 2 {
			aux, e := auxiliary(t, samples)
			if e != nil {
				return nil, nil, e
			}
			children = append(children, aux...)
		}
		if extra != nil {
			children = append(children, extra(t))
		}
		trafs = append(trafs, Box("traf", children...))
	}
	if len(refs) == 0 {
		return nil, nil, fmt.Errorf("segment contains no samples")
	}
	moof := Box("moof", append([][]byte{FullBox("mfhd", 0, 0, U32(uint32(seg.Index)))}, trafs...)...)
	offset := uint32(len(moof) + 8)
	pos := 8 + 16
	for i, tr := range trafs {
		var senc, saio int
		for p := pos + 8; p < pos+len(tr); {
			n := int(binary.BigEndian.Uint32(moof[p : p+4]))
			if n < 8 || p+n > pos+len(tr) {
				return nil, nil, fmt.Errorf("invalid traf layout")
			}
			switch string(moof[p+4 : p+8]) {
			case "trun":
				binary.BigEndian.PutUint32(moof[p+16:p+20], offset)
			case "senc":
				senc = p + 16
			case "saio":
				saio = p + 16
			}
			p += n
		}
		if senc != 0 && saio != 0 {
			binary.BigEndian.PutUint32(moof[saio:saio+4], uint32(senc))
		}
		offset += lengths[i]
		pos += len(tr)
	}
	return Join(moof, U32(uint32(total)+8), []byte("mdat")), refs, nil
}
func auxiliary(t *media.Track, samples []media.Sample) ([][]byte, error) {
	subs := false
	for _, s := range samples {
		if s.Encryption != nil && len(s.Encryption.Subsamples) > 0 {
			subs = true
		}
	}
	var data, sizes []byte
	flags := uint32(0)
	if subs {
		flags = 2
	}
	for _, s := range samples {
		start := len(data)
		info := s.Encryption
		if info == nil && t.Encryption.IVSize != 0 {
			return nil, fmt.Errorf("missing sample IV")
		}
		if t.Encryption.IVSize > 0 {
			if len(info.IV) != int(t.Encryption.IVSize) {
				return nil, fmt.Errorf("invalid sample IV length")
			}
			data = append(data, info.IV...)
		}
		if subs {
			var parts []media.Subsample
			if info != nil {
				parts = info.Subsamples
			}
			if len(parts) > 65535 {
				return nil, fmt.Errorf("too many encrypted subsamples")
			}
			data = append(data, U16(uint16(len(parts)))...)
			for _, p := range parts {
				data = append(data, U16(p.Clear)...)
				data = append(data, U32(p.Encrypted)...)
			}
		}
		n := len(data) - start
		if n > 255 {
			return nil, fmt.Errorf("sample encryption auxiliary data exceeds 255 bytes")
		}
		sizes = append(sizes, byte(n))
	}
	return [][]byte{FullBox("senc", 0, flags, U32(uint32(len(samples))), data), FullBox("saiz", 0, 0, []byte{0}, U32(uint32(len(samples))), sizes), FullBox("saio", 0, 0, U32(1), U32(0))}, nil
}
func ReadLayout(ctx context.Context, header []byte, refs []SampleRef) ([]byte, error) {
	out := header
	for _, ref := range refs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b, err := ref.Track.ReadSample(ref.Sample)
		if err != nil {
			return nil, err
		}
		out = append(out, b...)
	}
	return out, nil
}
func Fragment(ctx context.Context, m *media.Movie, seg media.Segment) ([]byte, error) {
	h, r, e := FragmentLayout(m, seg)
	if e != nil {
		return nil, e
	}
	return ReadLayout(ctx, h, r)
}

// Progressive writes a fast-start MP4, rebuilding all offsets after clipping.
func Progressive(ctx context.Context, m *media.Movie) ([]byte, error) {
	header, refs, err := progressiveLayout(ctx, m)
	if err != nil {
		return nil, err
	}
	return ReadLayout(ctx, header, refs)
}

// ProgressiveLayout returns a fast-start file header and source sample extents.
// Payload bytes are read only when the caller streams the returned extents.
func ProgressiveLayout(m *media.Movie) ([]byte, []SampleRef, error) {
	return progressiveLayout(context.Background(), m)
}

func progressiveLayout(ctx context.Context, m *media.Movie) ([]byte, []SampleRef, error) {
	header, _, err := progressiveHeader(ctx, m)
	if err != nil {
		return nil, nil, err
	}
	count := 0
	for _, t := range m.Tracks {
		count += len(t.Samples)
	}
	refs := make([]SampleRef, 0, count)
	for _, t := range m.Tracks {
		for i := range t.Samples {
			if i%4096 == 0 && ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			refs = append(refs, SampleRef{t, t.Samples[i]})
		}
	}
	return header, refs, nil
}

// Write payload-relative offsets first. co64 uses fixed-width fields, so
// resolving their final file offsets doesn't require rebuilding the moov.
func progressiveHeader(ctx context.Context, m *media.Movie) ([]byte, []progressiveTrack, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err := validate(m); err != nil {
		return nil, nil, err
	}
	var payload uint64
	makeMoov := func() ([]byte, error) {
		parts := [][]byte{mvhd(m)}
		for _, t := range m.Tracks {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			entry, e := sampleEntry(t)
			if e != nil {
				return nil, e
			}
			var stts, ctts, stss []byte
			stsz := make([]byte, 0, 4*len(t.Samples))
			co64 := make([]byte, 0, 8*len(t.Samples))
			shift := compositionShift(t, decodeShift(t))
			var runs uint32
			var cruns uint32
			var lastDur uint32
			var lastCT int64
			var count, ccount uint32
			flush := func() {
				if count > 0 {
					stts = binary.BigEndian.AppendUint32(stts, count)
					stts = binary.BigEndian.AppendUint32(stts, lastDur)
					runs++
				}
			}
			cflush := func() {
				if ccount > 0 {
					ctts = binary.BigEndian.AppendUint32(ctts, ccount)
					ctts = binary.BigEndian.AppendUint32(ctts, uint32(int32(lastCT)))
					cruns++
				}
			}
			for i, s := range t.Samples {
				if i%4096 == 0 && ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if count > 0 && s.Duration != lastDur {
					flush()
					count = 0
				}
				lastDur = s.Duration
				count++
				ct := s.PTS - s.DTS - shift
				if ccount > 0 && ct != lastCT {
					cflush()
					ccount = 0
				}
				lastCT = ct
				ccount++
				n := s.Size
				if s.InlineData() != nil {
					n = uint32(len(s.InlineData()))
				}
				stsz = binary.BigEndian.AppendUint32(stsz, n)
				co64 = binary.BigEndian.AppendUint64(co64, payload)
				if uint64(n) > math.MaxInt64-payload {
					return nil, fmt.Errorf("MP4 length overflow")
				}
				payload += uint64(n)
				if s.Keyframe {
					stss = binary.BigEndian.AppendUint32(stss, uint32(i+1))
				}
			}
			flush()
			cflush()
			n := uint32(len(t.Samples))
			chunks := U32(0)
			if n > 0 {
				chunks = Join(U32(1), U32(1), U32(1), U32(1))
			}
			stbl := Box("stbl", FullBox("stsd", 0, 0, U32(1), entry), FullBox("stts", 0, 0, U32(runs), stts), FullBox("ctts", 1, 0, U32(cruns), ctts), FullBox("stsc", 0, 0, chunks), FullBox("stsz", 0, 0, U32(0), U32(n), stsz), FullBox("co64", 0, 0, U32(n), co64), FullBox("stss", 0, 0, U32(uint32(len(stss)/4)), stss))
			if t.Encryption != nil {
				aux, err := auxiliary(t, t.Samples)
				if err != nil {
					return nil, err
				}
				stbl = Box("stbl", append([][]byte{stbl[8:]}, aux...)...)
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			parts = append(parts, trackBox(t, stbl))
		}
		return Box("moov", parts...), nil
	}
	moov, e := makeMoov()
	if e != nil {
		return nil, nil, e
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	mdatHeader := Join(U32(uint32(payload)+8), []byte("mdat"))
	if payload > math.MaxUint32-8 {
		mdatHeader = Join(U32(1), []byte("mdat"), U64(payload+16))
	}
	ft := ftyp()
	header := Join(ft, moov, mdatHeader)
	if payload > math.MaxInt64-uint64(len(header)) {
		return nil, nil, fmt.Errorf("MP4 length overflow")
	}
	var tables [][]byte
	if err := patchProgressiveOffsets(ctx, header[len(ft):len(ft)+len(moov)], len(ft), uint64(len(header)), &tables); err != nil {
		return nil, nil, err
	}
	if len(tables) != len(m.Tracks) {
		return nil, nil, fmt.Errorf("missing progressive track offsets")
	}
	tracks := make([]progressiveTrack, len(tables))
	for i, table := range tables {
		t := m.Tracks[i]
		if len(table) != 8*len(t.Samples) {
			return nil, nil, fmt.Errorf("wrong progressive offset count")
		}
		end := int64(len(header))
		if i != 0 {
			end = tracks[i-1].end
		}
		if n := len(t.Samples); n > 0 {
			last := &t.Samples[n-1]
			size := int64(last.Size)
			if b := last.InlineData(); b != nil {
				size = int64(len(b))
			}
			end = int64(binary.BigEndian.Uint64(table[len(table)-8:])) + size
		}
		tracks[i] = progressiveTrack{track: t, offsets: table, end: end}
	}
	return header, tracks, nil
}

func patchProgressiveOffsets(ctx context.Context, data []byte, base int, headerSize uint64, tables *[][]byte) error {
	var senc, saio int
	for pos := 0; pos+8 <= len(data); {
		n := int(binary.BigEndian.Uint32(data[pos:]))
		if n < 8 || pos+n > len(data) {
			return fmt.Errorf("invalid generated MP4 box")
		}
		switch string(data[pos+4 : pos+8]) {
		case "moov", "trak", "mdia", "minf", "stbl":
			if err := patchProgressiveOffsets(ctx, data[pos+8:pos+n], base+pos+8, headerSize, tables); err != nil {
				return err
			}
		case "co64":
			if n < 16 || (n-16)%8 != 0 {
				return fmt.Errorf("invalid generated MP4 chunk offsets")
			}
			table := data[pos+16 : pos+n]
			for i := 0; i < len(table); i += 8 {
				if i%(4096*8) == 0 && ctx.Err() != nil {
					return ctx.Err()
				}
				binary.BigEndian.PutUint64(table[i:], headerSize+binary.BigEndian.Uint64(table[i:]))
			}
			*tables = append(*tables, table)
		case "senc":
			senc = pos + 16
		case "saio":
			saio = pos + 16
		}
		pos += n
	}
	if senc > 0 && saio > 0 {
		binary.BigEndian.PutUint32(data[saio:saio+4], uint32(base+senc))
	}
	return nil
}
