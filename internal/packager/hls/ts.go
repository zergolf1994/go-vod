package hls

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"github.com/asticode/go-astits"
	"go-vod/internal/drm"
	"go-vod/internal/media"
	"go-vod/internal/packager"
	"sort"
)

type tsSample struct {
	track    *media.Track
	sample   media.Sample
	pid      uint16
	dts, pts int64
}
type iframeRange struct {
	offset, size int
	startMS      int64
}

func compositionDelay(t *media.Track, align bool) int64 {
	if t.Type != "video" || t.PresentationEdit || !(align || t.AlignEditPTS) || len(t.Samples) == 0 {
		return 0
	}
	delay := t.InitialPTSDelay
	if delay == 0 {
		delay = t.Samples[0].PTS - t.Samples[0].DTS
	}
	return max(0, media.Rescale(delay, t.Timescale, 90000))
}

func transportClock(m *media.Movie, align bool) int64 {
	base := int64(9090)
	for _, t := range m.Tracks {
		base = max(base, compositionDelay(t, align))
	}
	return base
}

type transportBuffer struct {
	bytes.Buffer
	limit int64
}

func (b *transportBuffer) Write(p []byte) (int, error) {
	if b.limit > 0 && int64(len(p)) > b.limit-int64(b.Len()) {
		return 0, fmt.Errorf("MPEG-TS output exceeds response limit")
	}
	return b.Buffer.Write(p)
}
func transportStream(ctx context.Context, m *media.Movie, seg media.Segment) ([]byte, error) {
	b, _, e := transportStreamRanges(ctx, m, seg)
	return b, e
}
func transportStreamRanges(ctx context.Context, m *media.Movie, seg media.Segment, options ...Options) (result []byte, ranges []iframeRange, err error) {
	var opts Options
	if len(options) > 0 {
		opts = options[0]
	}
	sampleAES := method(opts.EncryptionMethod) == "SAMPLE-AES"
	iv := opts.IV
	if sampleAES && len(iv) == 0 {
		iv = drm.SequenceIV(uint64(seg.Index))
	}
	if sampleAES && (len(opts.Key) != 16 || len(iv) != 16) {
		return nil, nil, fmt.Errorf("SAMPLE-AES requires 16-byte key and IV")
	}
	out := transportBuffer{limit: opts.MaxOutputBytes}
	mx := astits.NewMuxer(ctx, &out)
	var samples []tsSample
	var pcr uint16
	baseClock := transportClock(m, opts.AlignPTS)
	for i, t := range m.Tracks {
		pid := uint16(256 + i)
		var st astits.StreamType
		switch t.Codec {
		case "avc1", "avc3":
			st = astits.StreamTypeH264Video
		case "hvc1", "hev1":
			st = astits.StreamType(0x24)
		case "mp4a":
			st = astits.StreamTypeAACAudio
		case ".mp3", "mp3 ":
			st = astits.StreamType(0x03)
		case "ac-3":
			st = astits.StreamType(0x81)
		case "ec-3":
			st = astits.StreamType(0x87)
		default:
			return nil, nil, fmt.Errorf("MPEGTS codec %s is unsupported", t.Codec)
		}
		if t.Encryption != nil {
			return nil, nil, fmt.Errorf("encrypted samples require fMP4")
		}
		if sampleAES {
			switch t.Codec {
			case "avc1", "avc3":
				st = astits.StreamType(0xdb)
			case "mp4a":
				st = astits.StreamType(0xcf)
			case "ac-3":
				st = astits.StreamType(0xc1)
			case "ec-3":
				st = astits.StreamType(0xc2)
			default:
				return nil, nil, fmt.Errorf("SAMPLE-AES codec %s is unsupported", t.Codec)
			}
		}
		var descriptors []*astits.Descriptor
		if sampleAES {
			indicator := "zavc"
			audioID := ""
			var extra []byte
			switch t.Codec {
			case "mp4a":
				indicator = "aacd"
				audioID = "zaac"
				var e error
				extra, e = packager.AudioConfig(t)
				if e != nil {
					return nil, nil, e
				}
			case "ac-3":
				indicator = "ac3d"
				audioID = "zac3"
				extra = []byte{0x0b, 0x77, 0, 0, 0, 0, 0, 0, 0, 0}
			case "ec-3":
				indicator = "ec3d"
				audioID = "zec3"
				extra = t.CodecConfig
				if len(extra) > 8 {
					extra = extra[8:]
				}
			}
			descriptors = append(descriptors, &astits.Descriptor{Tag: astits.DescriptorTagPrivateDataIndicator, Length: 4, PrivateDataIndicator: &astits.DescriptorPrivateDataIndicator{Indicator: binary.BigEndian.Uint32([]byte(indicator))}})
			if audioID != "" {
				setup := append([]byte(audioID), 0, 0, 1, byte(len(extra)))
				setup = append(setup, extra...)
				descriptors = append(descriptors, &astits.Descriptor{Tag: astits.DescriptorTagRegistration, Length: uint8(4 + len(setup)), Registration: &astits.DescriptorRegistration{FormatIdentifier: 0x61706164, AdditionalIdentificationInfo: setup}})
			}
		}
		if e := mx.AddElementaryStream(astits.PMTElementaryStream{ElementaryPID: pid, StreamType: st, ElementaryStreamDescriptors: descriptors}); e != nil {
			return nil, nil, e
		}
		if pcr == 0 || t.Type == "video" {
			pcr = pid
		}
		// The common base must accommodate the entire decoder preroll, even
		// for very low frame rates. Keep it stable across random seeks.
		shift := baseClock - compositionDelay(t, opts.AlignPTS)
		packets := segmentPackets(m, t, seg, method(opts.EncryptionMethod) == "", opts.SegmentMaxFrames)
		first := len(samples)
		for _, s := range packets {
			samples = append(samples, tsSample{t, s, pid, media.Rescale(s.DTS, t.Timescale, 90000) + shift, media.Rescale(s.PTS, t.Timescale, 90000) + shift})
		}
		// A zero-duration leading decode sample may share its DTS with
		// its successor. Use one 90 kHz tick of preroll, never move PTS.
		if t.Type == "video" {
			for j := len(samples) - 2; j >= first; j-- {
				cur, next := &samples[j], &samples[j+1]
				if cur.sample.Duration == 0 && cur.sample.DTS == next.sample.DTS && cur.dts >= next.dts && next.dts > 0 && (j == first || samples[j-1].dts < next.dts-1 || samples[j-1].sample.Duration == 0) {
					cur.dts = next.dts - 1
				}
			}
		}
	}
	if len(samples) == 0 {
		return nil, nil, fmt.Errorf("segment contains no samples")
	}
	if opts.OutputID3Timestamps {
		payload := []byte(opts.ID3Data)
		if opts.ID3Data == "" {
			data := struct {
				Timestamp  int64  `json:"timestamp"`
				SequenceID string `json:"sequenceId,omitempty"`
			}{opts.TimestampBaseMS + media.Rescale(samples[0].sample.DTS, samples[0].track.Timescale, 1000), opts.SequenceID}
			payload, _ = json.Marshal(data)
			payload = append(payload, 0)
		}
		frame := id3Text(payload)
		pid := uint16(256 + len(m.Tracks))
		descriptor := []byte{0xff, 0xff, 'I', 'D', '3', ' ', 0xff, 'I', 'D', '3', ' ', 0, 0x0f}
		if e := mx.AddElementaryStream(astits.PMTElementaryStream{ElementaryPID: pid, StreamType: astits.StreamTypeMetadata, ElementaryStreamDescriptors: []*astits.Descriptor{{Tag: 0x26, Length: uint8(len(descriptor)), Unknown: &astits.DescriptorUnknown{Tag: 0x26, Content: descriptor}}}}); e != nil {
			return nil, nil, e
		}
		sample := media.Sample{Payload: &media.SamplePayload{Data: frame}, Size: uint32(len(frame)), Keyframe: true}
		track := &media.Track{Type: "metadata", Codec: "ID3", Timescale: 90000}
		samples = append(samples, tsSample{track, sample, pid, samples[0].dts, samples[0].dts})
	}
	mx.SetPCRPID(pcr)
	if _, e := mx.WriteTables(); e != nil {
		return nil, nil, e
	}
	sort.SliceStable(samples, func(i, j int) bool { return samples[i].dts < samples[j].dts })
	seenPID := map[uint16]bool{}
	align := opts.AlignFrames == nil || *opts.AlignFrames
	audio := map[uint16]*audioPES{}
	for i, s := range samples {
		if e := ctx.Err(); e != nil {
			return nil, nil, e
		}
		data, e := s.track.ReadSample(s.sample)
		if e != nil {
			return nil, nil, e
		}
		if sampleAES && s.track.Type != "metadata" {
			if s.track.Type == "video" {
				data, e = encryptAVCC(s.track, data, opts.Key, iv)
			} else if s.track.Codec == "ec-3" {
				data, e = drm.SampleAESEAC3(data, opts.Key, iv, true)
			} else {
				data, e = drm.SampleAESAudio(data, opts.Key, iv, true)
			}
			if e != nil {
				return nil, nil, e
			}
		}
		stream := uint8(0xc0)
		indicator := uint8(2)
		if s.track.Type == "metadata" {
			stream = 0xbd
		}
		if s.track.Type == "video" {
			data, e = packager.AnnexB(s.track, data, s.sample.Keyframe)
			stream = 0xe0
			indicator = 3
		} else if s.track.Codec == "mp4a" {
			data, e = packager.ADTS(s.track, data)
		}
		if e != nil {
			return nil, nil, e
		}
		if s.track.Type == "audio" && (opts.InterleaveFrames || !align) {
			a := audio[s.pid]
			if a == nil {
				a = &audioPES{pid: s.pid, pcr: s.pid == pcr}
				audio[s.pid] = a
			}
			if e := a.writeFrame(mx, samples[i:], data, opts.InterleaveFrames, align); e != nil {
				return nil, nil, e
			}
			continue
		}
		optional := &astits.PESOptionalHeader{MarkerBits: 2, PTSDTSIndicator: indicator, PTS: &astits.ClockReference{Base: s.pts}, HasOptionalFields: true}
		if indicator == 3 {
			optional.DTS = &astits.ClockReference{Base: s.dts}
		}
		d := &astits.MuxerData{PID: s.pid, PES: &astits.PESData{Header: &astits.PESHeader{StreamID: stream, OptionalHeader: optional}, Data: data}}
		if s.pid == pcr {
			d.AdaptationField = &astits.PacketAdaptationField{HasPCR: true, PCR: &astits.ClockReference{Base: s.dts}, RandomAccessIndicator: s.sample.Keyframe}
		}
		if !seenPID[s.pid] {
			if d.AdaptationField == nil {
				d.AdaptationField = &astits.PacketAdaptationField{}
			}
			d.AdaptationField.DiscontinuityIndicator = true
			seenPID[s.pid] = true
		}
		start := out.Len()
		key := s.track.Type == "video" && s.sample.Keyframe
		if key {
			if _, e = mx.WriteTables(); e != nil {
				return nil, nil, e
			}
		}
		if _, e = mx.WriteData(d); e != nil {
			return nil, nil, e
		}
		if key {
			ranges = append(ranges, iframeRange{start, out.Len() - start, media.Rescale(s.sample.DTS, s.track.Timescale, 1000)})
		}
	}
	return out.Bytes(), ranges, nil
}

// audioPES keeps a separate payload and continuity counter per audio PID.
// WriteData always pads and terminates a PES. WritePacket lets us carry the
// same PES across video frames while keeping video PTS and I-frame ranges intact.
type audioPES struct {
	pid         uint16
	pcr         bool
	cc          uint8
	sent, start bool
	dts         int64
	remaining   int
	payload     []byte
}

const maxAudioPES = 0xffff - 8 // optional PES header with PTS

// The C frame joiner starts a new PES at 700 ms. Its non-interleaved
// buffer uses 16 TS packets and limits skew with video to half that delay.
func audioGroup(samples []tsSample, interleave, pcr bool) (size, count int) {
	first := samples[0]
	limit, interval := 15*184+170, int64(31500)
	if interleave {
		limit, interval = maxAudioPES, 63000
	}
	// In audio-only streams bound the gap between PCR-bearing packets.
	if pcr {
		interval = 9000
	}
	prev := first.sample
	for _, s := range samples {
		if s.dts-first.dts >= interval {
			break
		}
		if s.pid != first.pid {
			continue
		}
		if count > 0 && (prev.Duration == 0 || s.sample.DTS-prev.DTS != int64(prev.Duration) || s.sample.PTS-prev.PTS != int64(prev.Duration)) {
			break // never hide a timestamp discontinuity inside a PES
		}
		n := int(s.sample.Size)
		if s.sample.InlineData() != nil {
			n = len(s.sample.InlineData())
		}
		if s.track.Codec == "mp4a" {
			n += 7 // per-frame ADTS header, even with SAMPLE-AES
		}
		if count > 0 && size+n > limit {
			break
		}
		size += n
		count++
		prev = s.sample
	}
	return
}

func (a *audioPES) writeFrame(mx *astits.Muxer, samples []tsSample, data []byte, interleave, align bool) error {
	if a.remaining == 0 {
		s := samples[0]
		size, count := audioGroup(samples, interleave, a.pcr)
		if size > maxAudioPES {
			return fmt.Errorf("audio frame exceeds MPEG-TS PES limit")
		}
		if a.pcr && a.sent {
			if _, err := mx.WriteTables(); err != nil {
				return err
			}
		}
		a.remaining, a.dts, a.start = count, s.dts, true
		// PES start code, audio stream ID, length and PTS-only header.
		pts := uint64(s.pts)
		a.payload = make([]byte, 0, 14+size)
		a.payload = append(a.payload, 0, 0, 1, 0xc0, byte((size+8)>>8), byte(size+8), 0x84, 0x80, 5,
			0x21|byte(pts>>29)&0x0e, byte(pts>>22), byte(pts>>14)|1, byte(pts>>7), byte(pts<<1)|1)
	}
	a.remaining--
	a.payload = append(a.payload, data...)
	if !interleave && a.remaining > 0 {
		return nil
	}
	for len(a.payload) > 0 {
		capacity := 184
		var af *astits.PacketAdaptationField
		if !a.sent || (a.start && a.pcr) {
			af = &astits.PacketAdaptationField{DiscontinuityIndicator: !a.sent}
			capacity -= 2
			if a.pcr {
				af.HasPCR = true
				af.PCR = &astits.ClockReference{Base: a.dts}
				af.RandomAccessIndicator = true
				capacity -= 6
			}
		}
		n := min(capacity, len(a.payload))
		if pad := capacity - n; pad > 0 {
			if !align && a.remaining > 0 {
				break // the next audio frame can occupy this packet's tail
			}
			if af == nil {
				af = &astits.PacketAdaptationField{IsOneByteStuffing: pad == 1, StuffingLength: max(0, pad-2)}
			} else {
				af.StuffingLength = pad
			}
		}
		packet := astits.Packet{
			Header: astits.PacketHeader{PID: a.pid, ContinuityCounter: a.cc, HasPayload: true,
				HasAdaptationField: af != nil, PayloadUnitStartIndicator: a.start},
			AdaptationField: af, Payload: a.payload[:n],
		}
		if _, err := mx.WritePacket(&packet); err != nil {
			return err
		}
		a.start, a.sent = false, true
		a.cc = (a.cc + 1) & 15
		a.payload = a.payload[n:]
	}
	return nil
}

func encryptAVCC(t *media.Track, b, key, iv []byte) ([]byte, error) {
	n, _, e := packager.NALConfig(t)
	if e != nil {
		return nil, e
	}
	var out []byte
	for pos := 0; pos < len(b); {
		if pos+n > len(b) {
			return nil, fmt.Errorf("truncated NAL")
		}
		size := 0
		for i := 0; i < n; i++ {
			size = size<<8 | int(b[pos+i])
		}
		pos += n
		if size <= 0 || size > len(b)-pos {
			return nil, fmt.Errorf("invalid NAL length")
		}
		nal, e := drm.SampleAESAVC(b[pos:pos+size], key, iv, true)
		if e != nil {
			return nil, e
		}
		if uint64(len(nal)) >= uint64(1)<<uint(n*8) {
			return nil, fmt.Errorf("encrypted NAL length overflow")
		}
		for i := n - 1; i >= 0; i-- {
			out = append(out, byte(len(nal)>>uint(i*8)))
		}
		out = append(out, nal...)
		pos += size
	}
	return out, nil
}
