// Package webm writes WebM initialization data and independently addressable clusters.
package webm

import (
	"context"
	"encoding/binary"
	"fmt"
	"go-vod/internal/media"
	"math"
	"sort"
)

func join(p ...[]byte) []byte {
	var b []byte
	for _, x := range p {
		b = append(b, x...)
	}
	return b
}
func uintBytes(n uint64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, n)
	i := 0
	for i < 7 && b[i] == 0 {
		i++
	}
	return b[i:]
}
func id(n uint32) []byte { return uintBytes(uint64(n)) }
func size(n uint64) []byte {
	for width := 1; width <= 8; width++ {
		if n < (uint64(1)<<uint(7*width))-1 {
			b := make([]byte, width)
			v := n | (uint64(1) << uint(width*7))
			for i := width - 1; i >= 0; i-- {
				b[i] = byte(v)
				v >>= 8
			}
			return b
		}
	}
	return nil
}
func elem(n uint32, b []byte) []byte { return join(id(n), size(uint64(len(b))), b) }
func u(n uint32, v uint64) []byte    { return elem(n, uintBytes(v)) }
func str(n uint32, v string) []byte  { return elem(n, []byte(v)) }
func flt(n uint32, v float64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, math.Float64bits(v))
	return elem(n, b)
}
func Init(m *media.Movie) ([]byte, error) {
	if m == nil || len(m.Tracks) == 0 {
		return nil, fmt.Errorf("no WebM tracks")
	}
	head := elem(0x1a45dfa3, join(u(0x4286, 1), u(0x42f7, 1), u(0x42f2, 4), u(0x42f3, 8), str(0x4282, "webm"), u(0x4287, 4), u(0x4285, 2)))
	info := elem(0x1549a966, join(u(0x2ad7b1, 1000000), str(0x4d80, "go-vod"), str(0x5741, "go-vod"), flt(0x4489, float64(m.DurationMS()))))
	var tracks []byte
	for i, t := range m.Tracks {
		if i >= 126 {
			return nil, fmt.Errorf("too many WebM tracks")
		}
		codec := ""
		typ := uint64(1)
		switch t.Codec {
		case "vp08", "vp8 ":
			codec = "V_VP8"
		case "vp09", "vp9 ":
			codec = "V_VP9"
		case "av01":
			codec = "V_AV1"
		case "Opus":
			codec = "A_OPUS"
			typ = 2
		case "vorb":
			codec = "A_VORBIS"
			typ = 2
		default:
			return nil, fmt.Errorf("unsupported WebM codec %s", t.Codec)
		}
		p := join(u(0xd7, uint64(i+1)), u(0x73c5, uint64(t.ID)), u(0x83, typ), u(0x9c, 0), str(0x86, codec), str(0x22b59c, t.Language))
		if t.Encryption != nil {
			if t.Encryption.Scheme != "cenc" || len(t.Encryption.KeyID) != 16 {
				return nil, fmt.Errorf("WebM encryption requires AES-CTR and a 16-byte key ID")
			}
			settings := elem(0x47e7, u(0x47e8, 1))
			encryption := elem(0x5035, join(u(0x47e1, 5), elem(0x47e2, t.Encryption.KeyID), settings))
			encoding := elem(0x6240, join(u(0x5031, 0), u(0x5032, 1), u(0x5033, 1), encryption))
			p = append(p, elem(0x6d80, encoding)...)
		}
		if typ == 1 {
			p = append(p, elem(0xe0, join(u(0xb0, uint64(t.Width)), u(0xba, uint64(t.Height))))...)
		} else {
			p = append(p, elem(0xe1, join(flt(0xb5, float64(t.SampleRate)), u(0x9f, uint64(t.Channels))))...)
		}
		if codec == "A_OPUS" {
			config := t.CodecConfig
			if len(config) >= 19 && string(config[:8]) == "OpusHead" {
			} else if len(config) >= 19 && string(config[4:8]) == "dOps" {
				d := config[8:]
				config = make([]byte, 19)
				copy(config, []byte("OpusHead"))
				config[8] = 1
				config[9] = d[1]
				binary.LittleEndian.PutUint16(config[10:12], binary.BigEndian.Uint16(d[2:4]))
				binary.LittleEndian.PutUint32(config[12:16], binary.BigEndian.Uint32(d[4:8]))
				binary.LittleEndian.PutUint16(config[16:18], binary.BigEndian.Uint16(d[8:10]))
				config[18] = d[10]
				if d[10] != 0 {
					config = append(config, d[11:]...)
				}
			} else {
				return nil, fmt.Errorf("missing OpusHead/dOps")
			}
			p = append(p, elem(0x63a2, config)...)
			delay := uint64(binary.LittleEndian.Uint16(config[10:12])) * 1000000000 / 48000
			p = append(p, u(0x56aa, delay)...)
			p = append(p, u(0x56bb, 80000000)...)
		} else if codec == "V_AV1" {
			config := t.CodecConfig
			if len(config) >= 8 && string(config[4:8]) == "av1C" {
				config = config[8:]
			}
			if len(config) < 4 {
				return nil, fmt.Errorf("missing AV1 configuration")
			}
			p = append(p, elem(0x63a2, config)...)
		} else if codec == "A_VORBIS" {
			if len(t.CodecConfig) == 0 {
				return nil, fmt.Errorf("missing Vorbis private data")
			}
			p = append(p, elem(0x63a2, t.CodecConfig)...)
		}
		tracks = append(tracks, elem(0xae, p)...)
	}
	return join(head, []byte{0x18, 0x53, 0x80, 0x67, 0x01, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, info, elem(0x1654ae6b, tracks)), nil
}
func Fragment(ctx context.Context, m *media.Movie, seg media.Segment) ([]byte, error) {
	type item struct {
		t  *media.Track
		s  media.Sample
		n  int
		ms int64
	}
	var items []item
	for i, t := range m.Tracks {
		if i >= 126 {
			return nil, fmt.Errorf("too many WebM tracks")
		}
		for _, s := range media.SamplesInSegment(t, seg) {
			items = append(items, item{t, s, i + 1, media.Rescale(s.PTS, t.Timescale, 1000)})
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		return media.Rescale(items[i].s.DTS, items[i].t.Timescale, 1000) < media.Rescale(items[j].s.DTS, items[j].t.Timescale, 1000)
	})
	var out, payload []byte
	var base int64 = -1
	flush := func() {
		if payload != nil {
			out = append(out, elem(0x1f43b675, payload)...)
		}
		payload = nil
	}
	for _, x := range items {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if base < 0 || x.ms-base < math.MinInt16 || x.ms-base > math.MaxInt16 {
			flush()
			base = x.ms
			if base < 0 {
				return nil, fmt.Errorf("negative cluster timestamp")
			}
			payload = u(0xe7, uint64(base))
		}
		data, e := x.t.ReadSample(x.s)
		if e != nil {
			return nil, e
		}
		if x.t.Encryption != nil {
			if x.t.Encryption.Scheme != "cenc" {
				return nil, fmt.Errorf("WebM encryption requires AES-CTR")
			}
			enc := x.s.Encryption
			if enc == nil {
				if x.t.SampleDescriptionIndex != 2 && x.s.DescriptionIndex != 2 {
					return nil, fmt.Errorf("WebM sample missing encryption metadata")
				}
				data = join([]byte{0}, data)
			} else {
				if len(enc.IV) != 8 || len(enc.Subsamples) != 0 {
					return nil, fmt.Errorf("WebM encryption requires whole samples with 8-byte IVs")
				}
				data = join([]byte{1}, enc.IV, data)
			}
		}
		if x.n >= 127 {
			return nil, fmt.Errorf("too many WebM tracks")
		}
		flags := byte(0)
		if x.s.Keyframe || x.t.Type == "audio" {
			flags = 128
		}
		rel := int16(x.ms - base)
		block := []byte{0x80 | byte(x.n), byte(uint16(rel) >> 8), byte(rel), flags}
		block = append(block, data...)
		payload = append(payload, elem(0xa3, block)...)
	}
	flush()
	if len(out) == 0 {
		return nil, fmt.Errorf("no WebM samples")
	}
	return out, nil
}
