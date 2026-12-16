package dash

import (
	"encoding/binary"
	"fmt"
	"go-vod/internal/media"
	"go-vod/internal/packager/mp4"
	"math"
)

func indexedFragment(m *media.Movie, seg media.Segment, fragment []byte, urlVersion uint32) ([]byte, error) {
	if len(m.Tracks) == 0 {
		return nil, fmt.Errorf("DASH fragment has no track")
	}
	t := m.Tracks[0]
	samples := media.SamplesInSegment(t, seg)
	if err := applyURLVersion(m, seg, fragment, urlVersion); err != nil {
		return nil, err
	}
	earliest := media.RescaleRound(seg.StartMS, 1000, t.Timescale)
	var duration int64
	sap := uint32(0x90000000)
	if len(samples) > 0 {
		earliest = dashDecodeTime(t, samples, urlVersion)
		for _, sample := range samples {
			duration += int64(sample.Duration)
		}
		if t.Type == "video" && !samples[0].Keyframe {
			sap = 0
		}
	} else {
		duration = media.RescaleRound(seg.DurationMS(), 1000, t.Timescale)
	}
	if earliest < 0 {
		earliest = 0
	}
	if len(fragment) > math.MaxInt32 || duration > math.MaxUint32 {
		return nil, fmt.Errorf("DASH sidx reference exceeds ISO field range")
	}
	version := byte(0)
	timing := mp4.Join(mp4.U32(uint32(earliest)), mp4.U32(0))
	if earliest > math.MaxUint32 {
		version = 1
		timing = mp4.Join(mp4.U64(uint64(earliest)), mp4.U64(0))
	}
	sidx := mp4.FullBox("sidx", version, 0, mp4.U32(t.ID), mp4.U32(t.Timescale), timing, mp4.U16(0), mp4.U16(1), mp4.U32(uint32(len(fragment))), mp4.U32(uint32(duration)), mp4.U32(sap))
	styp := mp4.Box("styp", []byte("iso6"), mp4.U32(1), []byte("isomiso6dash"))
	if urlVersion >= 3 {
		styp = mp4.Box("styp", []byte("msdh"), mp4.U32(0), []byte("msdhmsix"))
	}
	return mp4.Join(styp, sidx, fragment), nil
}

// The original URLs encode three timestamp conventions: x1 retains the initial
// presentation delay in tfdt, x2 compensates tfdt, and x3 also uses signed trun
// offsets with that delay removed. Keep these semantics when serving old URLs.
func dashDecodeTime(t *media.Track, samples []media.Sample, version uint32) int64 {
	if len(samples) == 0 {
		return 0
	}
	shift := t.DecodeTimeShift
	if shift == 0 && len(t.Samples) > 0 && t.Samples[0].DTS < 0 {
		shift = -t.Samples[0].DTS
	}
	clock := samples[0].DTS + shift
	if t.Type == "video" && t.LegacyTiming {
		clock += samples[0].PTS - samples[0].DTS
		if version >= 2 {
			clock -= t.InitialPTSDelay
		}
	}
	return clock
}

func applyURLVersion(m *media.Movie, seg media.Segment, fragment []byte, version uint32) error {
	tracks := make(map[uint32]*media.Track, len(m.Tracks))
	for _, t := range m.Tracks {
		tracks[t.ID] = t
	}
	var walk func([]byte) error
	walk = func(data []byte) error {
		for pos := 0; pos+8 <= len(data); {
			n := int(binary.BigEndian.Uint32(data[pos:]))
			if n < 8 || n > len(data)-pos {
				return fmt.Errorf("invalid DASH fragment box")
			}
			box := data[pos : pos+n]
			switch string(box[4:8]) {
			case "moof":
				if err := walk(box[8:]); err != nil {
					return err
				}
			case "traf":
				var track *media.Track
				var tfdt, trun []byte
				for p := 8; p+8 <= len(box); {
					length := int(binary.BigEndian.Uint32(box[p:]))
					if length < 8 || length > len(box)-p {
						return fmt.Errorf("invalid DASH traf child")
					}
					child := box[p : p+length]
					switch string(child[4:8]) {
					case "tfhd":
						track = tracks[binary.BigEndian.Uint32(child[12:16])]
					case "tfdt":
						tfdt = child
					case "trun":
						trun = child
					}
					p += length
				}
				if track != nil && track.Type == "video" && track.LegacyTiming {
					samples := media.SamplesInSegment(track, seg)
					clock := dashDecodeTime(track, samples, version)
					if clock < 0 || len(tfdt) < 20 || len(trun) != 20+16*len(samples) {
						return fmt.Errorf("invalid DASH video timeline")
					}
					binary.BigEndian.PutUint64(tfdt[12:], uint64(clock))
					trun[8] = 0
					bias := int64(0)
					if version >= 3 {
						trun[8] = 1
						bias = track.InitialPTSDelay
					}
					for i, s := range samples {
						delay := s.PTS - s.DTS - bias
						if (version >= 3 && (delay < math.MinInt32 || delay > math.MaxInt32)) || (version < 3 && (delay < 0 || delay > math.MaxUint32)) {
							return fmt.Errorf("DASH composition offset exceeds version range")
						}
						binary.BigEndian.PutUint32(trun[32+16*i:], uint32(delay))
					}
				}
			}
			pos += n
		}
		return nil
	}
	return walk(fragment)
}
