// Package mss writes Microsoft Smooth Streaming manifests and PIFF fragments.
package mss

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"go-vod/internal/media"
	"go-vod/internal/packager"
	"go-vod/internal/packager/mp4"
	"go-vod/internal/subtitles"
	"strings"
)

const Timescale uint32 = 10000000

type Options struct {
	BaseURL                   string
	Live, EndList             bool
	ProtectionHeader          []byte
	ProtectionSystemID        string
	TrackSegments             func(sequence int, track *media.Track) ([]media.Segment, error)
	DuplicateBitrateThreshold uint64
}

func esc(s string) string { var b bytes.Buffer; _ = xml.EscapeText(&b, []byte(s)); return b.String() }
func EncodeBitrate(bitrate uint64, sequence, track int) uint64 {
	return bitrate&^1023 | uint64(sequence&31)<<5 | uint64(track&31)
}
func DecodeBitrate(bitrate uint64) (sequence, track int) {
	return int(bitrate >> 5 & 31), int(bitrate & 31)
}
func Manifest(set *media.MediaSet, segments [][]media.Segment, o Options) ([]byte, error) {
	if set == nil || len(segments) != len(set.Sequences) {
		return nil, fmt.Errorf("invalid media set")
	}
	if len(set.Sequences) > 32 {
		return nil, fmt.Errorf("MSS supports at most 32 sequences")
	}
	var b strings.Builder
	duration := set.DurationMS()
	fmt.Fprintf(&b, "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<SmoothStreamingMedia MajorVersion=\"2\" MinorVersion=\"0\" TimeScale=\"10000000\" Duration=\"%d\"", duration*10000)
	if set.Live || o.Live {
		fmt.Fprintf(&b, " IsLive=\"TRUE\" DVRWindowLength=\"%d\" LookAheadFragmentCount=\"0\"", set.LiveWindowMS*10000)
	}
	b.WriteString(">")
	if len(o.ProtectionHeader) > 0 {
		system := o.ProtectionSystemID
		if system == "" {
			system = "9a04f079-9840-4286-ab92-e65be0885f95"
		}
		fmt.Fprintf(&b, "<Protection><ProtectionHeader SystemID=\"%s\">%s</ProtectionHeader></Protection>", esc(system), base64.StdEncoding.EncodeToString(o.ProtectionHeader))
	}
	type rep struct {
		track           *media.Track
		sequence, index int
	}
	groups := map[string][]rep{}
	var order []string
	dropped := packager.DuplicateTracks(set, o.DuplicateBitrateThreshold, false)
	for i, s := range set.Sequences {
		if s.Movie == nil {
			continue
		}
		counts := map[string]int{}
		for _, t := range s.Movie.Tracks {
			idx := counts[t.Type]
			counts[t.Type]++
			if dropped[t] {
				continue
			}
			if t.Index > 0 {
				idx = int(t.Index) - 1
			}
			if idx >= 32 {
				return nil, fmt.Errorf("MSS supports at most 32 tracks per type")
			}
			key := t.Type
			if t.Type != "video" {
				key += "/" + t.Language
			}
			if _, ok := groups[key]; !ok {
				order = append(order, key)
			}
			groups[key] = append(groups[key], rep{t, i, idx})
		}
	}
	for _, key := range order {
		reps := groups[key]
		first := reps[0]
		typ := first.track.Type
		if typ == "subtitle" {
			typ = "text"
		}
		segs := segments[first.sequence]
		if o.TrackSegments != nil {
			var err error
			segs, err = o.TrackSegments(first.sequence, first.track)
			if err != nil {
				return nil, fmt.Errorf("MSS sequence %d track %d: %w", first.sequence+1, first.track.ID, err)
			}
		}
		fmt.Fprintf(&b, "<StreamIndex Type=\"%s\" Name=\"%s\" Language=\"%s\" QualityLevels=\"%d\" Chunks=\"%d\" Url=\"%sQualityLevels({bitrate})/Fragments(%s={start time})\"", typ, esc(key), esc(first.track.Language), len(reps), len(segs), esc(o.BaseURL), typ)
		if typ == "text" {
			b.WriteString(" Subtype=\"CAPT\"")
		}
		b.WriteString(">")
		for i, r := range reps {
			t := r.track
			bw := packager.Bitrate(t)
			if bw < 1024 {
				bw = 1024
			}
			sequence := r.sequence
			if set.Sequences[r.sequence].Index > 0 {
				sequence = set.Sequences[r.sequence].Index - 1
			}
			bw = EncodeBitrate(bw, sequence, r.index)
			fmt.Fprintf(&b, "<QualityLevel Index=\"%d\" Bitrate=\"%d\"", i, bw)
			switch typ {
			case "video":
				if t.Codec != "avc1" && t.Codec != "avc3" {
					return nil, fmt.Errorf("MSS supports AVC video")
				}
				_, nals, e := packager.NALConfig(t)
				if e != nil {
					return nil, e
				}
				var private []byte
				for _, n := range nals {
					private = append(private, 0, 0, 0, 1)
					private = append(private, n...)
				}
				fmt.Fprintf(&b, " FourCC=\"H264\" MaxWidth=\"%d\" MaxHeight=\"%d\" CodecPrivateData=\"%s\"", t.Width, t.Height, strings.ToUpper(hex.EncodeToString(private)))
			case "audio":
				fourcc := "AACL"
				tag := 255
				var private []byte
				if t.Codec == "mp4a" {
					var e error
					private, e = packager.AudioConfig(t)
					if e != nil {
						return nil, e
					}
				} else if t.Codec == ".mp3" || t.Codec == "mp3 " {
					fourcc = "WMAP"
					tag = 85
				} else {
					return nil, fmt.Errorf("MSS unsupported audio %s", t.Codec)
				}
				fmt.Fprintf(&b, " FourCC=\"%s\" SamplingRate=\"%d\" Channels=\"%d\" BitsPerSample=\"16\" PacketSize=\"4\" AudioTag=\"%d\" CodecPrivateData=\"%s\"", fourcc, t.SampleRate, t.Channels, tag, strings.ToUpper(hex.EncodeToString(private)))
			case "text":
				b.WriteString(" FourCC=\"TTML\"")
			}
			b.WriteString("/>")
		}
		for _, seg := range segs {
			start, duration := segmentTimes(seg)
			fmt.Fprintf(&b, "<c n=\"%d\" t=\"%d\" d=\"%d\"/>", seg.Index-1, start, duration)
		}
		b.WriteString("</StreamIndex>")
	}
	b.WriteString("</SmoothStreamingMedia>\n")
	return []byte(b.String()), nil
}

var tfxdUUID = []byte{0x6d, 0x1d, 0x9b, 0x05, 0x42, 0xd5, 0x44, 0xe6, 0x80, 0xe2, 0x14, 0x1d, 0xaf, 0xf7, 0x57, 0xb2}

func segmentTimes(seg media.Segment) (int64, int64) {
	if seg.Timescale > 0 {
		return media.RescaleRound(seg.Start, seg.Timescale, Timescale), media.RescaleRound(seg.Duration, seg.Timescale, Timescale)
	}
	return seg.StartMS * 10000, seg.DurationMS() * 10000
}

func Fragment(ctx context.Context, m *media.Movie, seg media.Segment) ([]byte, error) {
	if m == nil || len(m.Tracks) != 1 {
		return nil, fmt.Errorf("MSS fragment requires one selected track")
	}
	copyMovie := *m
	t := *m.Tracks[0]
	if t.Type == "subtitle" {
		doc, e := subtitles.TTML(m, seg)
		if e != nil {
			return nil, e
		}
		t.Timescale = 1000
		t.Codec = "stpp"
		t.SampleEntry = nil
		t.CodecConfig = []byte("http://www.w3.org/ns/ttml\x00\x00\x00")
		t.Samples = []media.Sample{{DTS: seg.StartMS, PTS: seg.StartMS, Duration: uint32(seg.EndMS - seg.StartMS), Keyframe: true, Payload: &media.SamplePayload{Data: doc}, Size: uint32(len(doc))}}
	}
	t.Samples = append([]media.Sample(nil), t.Samples...)
	for i := range t.Samples {
		s := &t.Samples[i]
		end := media.Rescale(s.DTS+int64(s.Duration), t.Timescale, Timescale)
		s.DTS = media.Rescale(s.DTS, t.Timescale, Timescale)
		s.PTS = media.Rescale(s.PTS, t.Timescale, Timescale)
		s.Duration = uint32(end - s.DTS)
	}
	t.Duration = media.Rescale(t.Duration, t.Timescale, Timescale)
	t.DecodeTimeShift = media.Rescale(t.DecodeTimeShift, t.Timescale, Timescale)
	t.Timescale = Timescale
	copyMovie.Tracks = []*media.Track{&t}
	extra := func(_ *media.Track) []byte {
		start, duration := segmentTimes(seg)
		b := mp4.Box("uuid", tfxdUUID, []byte{1, 0, 0, 0}, mp4.U64(uint64(start)), mp4.U64(uint64(duration)))
		if t.Encryption != nil {
			samples := media.SamplesInSegment(&t, seg)
			flags := uint32(0)
			for _, s := range samples {
				if s.Encryption != nil && len(s.Encryption.Subsamples) > 0 {
					flags = 2
				}
			}
			var aux []byte
			for _, s := range samples {
				if s.Encryption != nil {
					aux = append(aux, s.Encryption.IV...)
				}
				if flags != 0 {
					parts := []media.Subsample(nil)
					if s.Encryption != nil {
						parts = s.Encryption.Subsamples
					}
					aux = append(aux, mp4.U16(uint16(len(parts)))...)
					for _, p := range parts {
						aux = append(aux, mp4.U16(p.Clear)...)
						aux = append(aux, mp4.U32(p.Encrypted)...)
					}
				}
			}
			b = append(b, mp4.Box("uuid", []byte{0xa2, 0x39, 0x4f, 0x52, 0x5a, 0x9b, 0x4f, 0x14, 0xa2, 0x44, 0x6c, 0x42, 0x7c, 0x64, 0x8d, 0xf4}, mp4.U32(flags), mp4.U32(uint32(len(samples))), aux)...)
		}
		return b
	}
	h, refs, e := mp4.FragmentLayoutExtra(&copyMovie, seg, extra)
	if e != nil {
		return nil, e
	}
	return mp4.ReadLayout(ctx, h, refs)
}
