package packager

import (
	"encoding/binary"
	"fmt"
	"go-vod/internal/media"
	"math/bits"
)

// NALConfig extracts length-prefix size and decoder parameter sets from avcC/hvcC.
func NALConfig(t *media.Track) (int, [][]byte, error) {
	b := t.CodecConfig
	if len(b) < 9 {
		return 0, nil, fmt.Errorf("missing codec config")
	}
	p := b[8:]
	var out [][]byte
	read := func(pos *int) error {
		if *pos+2 > len(p) {
			return fmt.Errorf("truncated NAL length")
		}
		n := int(binary.BigEndian.Uint16(p[*pos : *pos+2]))
		*pos += 2
		if n == 0 || *pos+n > len(p) {
			return fmt.Errorf("truncated NAL")
		}
		out = append(out, p[*pos:*pos+n])
		*pos += n
		return nil
	}
	if t.Codec == "avc1" || t.Codec == "avc3" {
		if len(p) < 7 {
			return 0, nil, fmt.Errorf("short avcC")
		}
		pos := 6
		for i := 0; i < int(p[5]&31); i++ {
			if e := read(&pos); e != nil {
				return 0, nil, e
			}
		}
		if pos >= len(p) {
			return 0, nil, fmt.Errorf("missing PPS count")
		}
		n := int(p[pos])
		pos++
		for i := 0; i < n; i++ {
			if e := read(&pos); e != nil {
				return 0, nil, e
			}
		}
		return int(p[4]&3) + 1, out, nil
	}
	if t.Codec == "hvc1" || t.Codec == "hev1" {
		if len(p) < 23 {
			return 0, nil, fmt.Errorf("short hvcC")
		}
		pos := 23
		for a := 0; a < int(p[22]); a++ {
			if pos+3 > len(p) {
				return 0, nil, fmt.Errorf("short HEVC array")
			}
			n := int(binary.BigEndian.Uint16(p[pos+1 : pos+3]))
			pos += 3
			for i := 0; i < n; i++ {
				if e := read(&pos); e != nil {
					return 0, nil, e
				}
			}
		}
		return int(p[21]&3) + 1, out, nil
	}
	return 0, nil, fmt.Errorf("codec %s has no NAL framing", t.Codec)
}
func AnnexB(t *media.Track, data []byte, key bool) ([]byte, error) {
	n, sets, e := NALConfig(t)
	if e != nil {
		return nil, e
	}
	b := make([]byte, 0, len(data)+128)
	avc := t.Codec == "avc1" || t.Codec == "avc3"
	start := []byte{0, 0, 0, 1}
	if t.Codec == "avc1" || t.Codec == "avc3" {
		b = append(b, 0, 0, 0, 1, 9, 0xf0)
	} else {
		b = append(b, 0, 0, 0, 1, 70, 1, 0x50)
	}
	if key {
		for _, p := range sets {
			if avc && t.InitialPTSDelay > 0 {
				p = avcSeekSPS(p)
			}
			b = append(b, start...)
			b = append(b, p...)
		}
	}
	for pos := 0; pos < len(data); {
		if pos+n > len(data) {
			return nil, fmt.Errorf("truncated NAL prefix")
		}
		size := 0
		for j := 0; j < n; j++ {
			size = size<<8 | int(data[pos+j])
		}
		pos += n
		if size <= 0 || size > len(data)-pos {
			return nil, fmt.Errorf("invalid NAL size")
		}
		b = append(b, start...)
		nal := data[pos : pos+size]
		if avc && t.InitialPTSDelay > 0 && nal[0]&31 == 7 {
			nal = avcSeekSPS(nal)
		}
		b = append(b, nal...)
		pos += size
	}
	return b, nil
}

// AudioConfig walks MPEG-4 descriptor nesting; descriptor lengths use 7-bit groups.
func AudioConfig(t *media.Track) ([]byte, error) {
	b := t.CodecConfig
	if len(b) < 12 || string(b[4:8]) != "esds" {
		return nil, fmt.Errorf("missing esds")
	}
	var walk func([]byte) ([]byte, error)
	walk = func(p []byte) ([]byte, error) {
		for len(p) > 0 {
			tag := p[0]
			p = p[1:]
			n := 0
			ended := false
			for i := 0; i < 4; i++ {
				if len(p) == 0 {
					return nil, fmt.Errorf("truncated descriptor")
				}
				v := p[0]
				p = p[1:]
				n = n<<7 | int(v&127)
				if v&128 == 0 {
					ended = true
					break
				}
			}
			if !ended || n > len(p) {
				return nil, fmt.Errorf("invalid descriptor size")
			}
			d := p[:n]
			p = p[n:]
			if tag == 5 {
				return append([]byte(nil), d...), nil
			}
			skip := -1
			if tag == 3 {
				if len(d) < 3 {
					return nil, fmt.Errorf("short ES descriptor")
				}
				skip = 3
				if d[2]&128 != 0 {
					skip += 2
				}
				if d[2]&64 != 0 {
					if skip >= len(d) {
						return nil, fmt.Errorf("short URL descriptor")
					}
					skip += 1 + int(d[skip])
				}
				if d[2]&32 != 0 {
					skip += 2
				}
			} else if tag == 4 {
				skip = 13
			}
			if skip >= 0 && skip <= len(d) {
				v, e := walk(d[skip:])
				if e != nil {
					return nil, e
				}
				if v != nil {
					return v, nil
				}
			}
		}
		return nil, nil
	}
	asc, e := walk(b[12:])
	if e != nil {
		return nil, e
	}
	if len(asc) < 2 {
		return nil, fmt.Errorf("no AudioSpecificConfig")
	}
	return asc, nil
}
func ADTS(t *media.Track, data []byte) ([]byte, error) {
	asc, e := AudioConfig(t)
	if e != nil {
		return nil, e
	}
	obj := asc[0] >> 3
	freq := ((asc[0] & 7) << 1) | (asc[1] >> 7)
	ch := (asc[1] >> 3) & 15
	if obj == 0 || obj > 4 || freq >= 13 || ch == 0 || ch > 7 {
		return nil, fmt.Errorf("AAC configuration cannot be represented by ADTS")
	}
	n := len(data) + 7
	if n > 8191 {
		return nil, fmt.Errorf("AAC frame too large")
	}
	h := []byte{255, 241, (obj-1)<<6 | freq<<2 | ch>>2, (ch&3)<<6 | byte(n>>11), byte(n >> 3), byte(n&7)<<5 | 31, 252}
	return append(h, data...), nil
}
func CodecString(t *media.Track) string {
	b := t.CodecConfig
	if len(t.SampleEntry) >= 86 {
		format := string(t.SampleEntry[4:8])
		if format == "dva1" || format == "dvh1" {
			for pos := 86; pos+12 <= len(t.SampleEntry); {
				n := int(binary.BigEndian.Uint32(t.SampleEntry[pos : pos+4]))
				if n < 8 || pos+n > len(t.SampleEntry) {
					break
				}
				kind := string(t.SampleEntry[pos+4 : pos+8])
				if (kind == "dvcC" || kind == "dvvC") && n >= 12 {
					return fmt.Sprintf("%s.%02d.%02d", format, t.SampleEntry[pos+10]>>1, (t.SampleEntry[pos+10]&1)<<5|t.SampleEntry[pos+11]>>3)
				}
				pos += n
			}
		}
	}
	switch t.Codec {
	case "avc1", "avc3":
		if len(b) >= 12 {
			return fmt.Sprintf("%s.%02x%02x%02x", t.Codec, b[9], b[10], b[11])
		}
	case "mp4a":
		objectType := t.ObjectType
		if objectType == 0 {
			objectType = 0x40
		}
		if a, e := AudioConfig(t); e == nil {
			return fmt.Sprintf("mp4a.%02x.%d", objectType, a[0]>>3)
		}
		return fmt.Sprintf("mp4a.%02x", objectType)
	case ".mp3", "mp3 ", "dtsc":
		objectType := t.ObjectType
		if objectType == 0 {
			if t.Codec == "dtsc" {
				objectType = 0xa9
			} else {
				objectType = 0x6b
			}
		}
		return fmt.Sprintf("mp4a.%02x", objectType)
	case "hvc1", "hev1":
		if len(b) >= 21 {
			space := ""
			if b[9]>>6 != 0 {
				space = string(rune('A' + (b[9] >> 6) - 1))
			}
			tier := 'L'
			if b[9]&32 != 0 {
				tier = 'H'
			}
			value := fmt.Sprintf("%s.%s%d.%X.%c%d.%02X", t.Codec, space, b[9]&31, bits.Reverse32(binary.BigEndian.Uint32(b[10:14])), tier, b[20], b[14])
			last := 19
			for last > 14 && b[last] == 0 {
				last--
			}
			for i := 15; i <= last; i++ {
				value += fmt.Sprintf(".%02X", b[i])
			}
			return value
		}
	case "av01":
		if len(b) >= 12 {
			tier := 'M'
			if b[10]&128 != 0 {
				tier = 'H'
			}
			depth := 8
			if b[10]&64 != 0 {
				depth = 10
			}
			if b[10]&32 != 0 {
				depth = 12
			}
			return fmt.Sprintf("av01.%d.%02d%c.%02d", b[9]>>5, b[9]&31, tier, depth)
		}
	case "vp08", "vp8 ":
		return "vp8"
	case "vp09", "vp9 ":
		return "vp9"
	case "Opus":
		return "opus"
	case "vorb":
		return "vorbis"
	}
	return t.Codec
}
func TrackSelector(t *media.Track) string {
	prefix := "v"
	if t.Type == "audio" {
		prefix = "a"
	} else if t.Type == "subtitle" {
		prefix = "s"
	}
	return fmt.Sprintf("-%s%d", prefix, t.ID)
}
func Bitrate(t *media.Track) uint64 {
	if t.Bitrate > 0 {
		return t.Bitrate
	}
	var n uint64
	for _, s := range t.Samples {
		n += uint64(s.Size)
	}
	if t.Duration <= 0 {
		return 1
	}
	return n * 8 * uint64(t.Timescale) / uint64(t.Duration)
}
