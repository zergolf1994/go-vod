package hls

import (
	"go-vod/internal/media"
	"go-vod/internal/packager"
	"go-vod/internal/segmenter"
)

// segmentPackets keeps an AAC elementary stream present through a short
// missing tail. A seek into a video-only TS with an AAC PID in the PMT
// otherwise leaves the decoder without an ADTS header or sampling rate.
// Only synthesize the requested interval, never the rest of the movie.
func segmentPackets(m *media.Movie, t *media.Track, seg media.Segment, clear bool, maxFrames int) []media.Sample {
	packets := media.SamplesInSegment(t, seg)
	if !clear || t.Type != "audio" || t.Codec != "mp4a" || t.Encryption != nil ||
		m.DurationExplicit || len(m.Parts) != 0 || len(t.Samples) < 2 || t.Timescale != t.SampleRate ||
		(t.SampleRate != 44100 && t.SampleRate != 48000) {
		return packets
	}
	const frame = int64(1024)
	n := len(t.Samples)
	last := t.Samples[n-1]
	if last.Encryption != nil || last.DTS < 0 || last.DTS > 1_000_000*int64(t.Timescale) ||
		last.DTS != last.PTS || last.Duration > uint32(frame) || last.DTS-t.Samples[n-2].DTS != frame {
		return packets
	}
	// ADTS carries a full 1024 samples even when the MP4 edit shortens the
	// last packet. Use that same grid for every independently requested TS.
	next := last.DTS + frame
	start, end := media.Rescale(seg.StartMS, 1000, t.Timescale), media.Rescale(seg.EndMS, 1000, t.Timescale)
	if seg.Timescale != 0 {
		start = media.RescaleRound(seg.Start, seg.Timescale, t.Timescale)
		end = media.RescaleRound(seg.Start+seg.Duration, seg.Timescale, t.Timescale)
	}
	if end <= next {
		return packets
	}
	var videoEnd int64
	for _, v := range m.Tracks {
		if v.Type == "video" && v.Timescale != 0 && len(v.Samples) > 0 {
			videoEnd = media.RescaleRound(segmenter.VideoEnd(v), v.Timescale, t.Timescale)
			break
		}
	}
	if videoEnd <= next {
		return packets
	}
	if gap := videoEnd - next; gap <= int64(t.Timescale)/4 || gap > 10*int64(t.Timescale) {
		return packets
	}
	end = min(end, videoEnd)
	if start >= end {
		return packets
	}
	if start > next {
		next += (start - next + frame - 1) / frame * frame
	}
	if next >= end {
		return packets
	}
	if maxFrames <= 0 {
		maxFrames = 65536
	}
	if (end-next+frame-1)/frame > int64(maxFrames-len(packets)) {
		return packets
	}
	asc, err := packager.AudioConfig(t)
	if err != nil || len(asc) < 2 || asc[0]>>3 != 2 || asc[1]&7 != 0 ||
		(len(asc) != 2 && (len(asc) != 5 || string(asc[2:]) != "\x56\xe5\x00")) {
		return packets // only plain AAC-LC without SBR, PS or a short frame flag
	}
	if freq := (asc[0]&7)<<1 | asc[1]>>7; (freq != 3 || t.SampleRate != 48000) && (freq != 4 || t.SampleRate != 44100) {
		return packets
	}
	// Raw AAC-LC access units for zero PCM, generated with the native AAC
	// encoder. The muxer writes each ADTS header from the track's own ASC.
	var data []byte
	switch (asc[1] >> 3) & 15 {
	case 1:
		data = []byte{0x01, 0x18, 0x20, 0x07}
	case 2:
		data = []byte{0x21, 0x10, 0x04, 0x60, 0x8c, 0x1c}
	default:
		return packets
	}
	payload := &media.SamplePayload{Data: data}
	for ; next < end; next += frame {
		packets = append(packets, media.Sample{DTS: next, PTS: next, Duration: uint32(frame), Size: uint32(len(data)), Keyframe: true, Payload: payload})
	}
	return packets
}
