package packager_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/asticode/go-astits"
	"go-vod/internal/media"
	"go-vod/internal/packager/hls"
	"go-vod/internal/packager/mp4"
)

// Five frames in display order 0,4,2,1,3. The MP4 edit removes a common
// presentation offset. Its duration is in movie ticks, not video ticks.
func paddedVideo(t *testing.T, start, duration uint32, ignore bool) *media.Movie {
	t.Helper()
	u := mp4.U32
	box := mp4.Box
	avc := box("avc1", make([]byte, 78), box("avcC", []byte{1, 66, 0, 30, 0xfc, 0xe0, 0}))
	ctts := mp4.Join(u(0), u(5))
	for _, off := range []uint32{180000, 186000, 180000, 176000, 178000} {
		ctts = append(ctts, mp4.Join(u(1), u(off))...)
	}
	stbl := box("stbl",
		box("stsd", u(0), u(1), avc),
		box("stts", u(0), u(1), u(5), u(2000)),
		box("ctts", ctts),
		box("stsz", u(0), u(2), u(5)),
		box("stsc", u(0), u(1), u(1), u(5), u(1)),
		box("stco", u(0), u(1), u(8)),
	)
	mdia := box("mdia", box("mdhd", make([]byte, 12), u(60000), u(duration), u(0)),
		box("hdlr", make([]byte, 8), []byte("vide")), box("minf", stbl))
	edit := box("edts", box("elst", u(0), u(1), u(167), u(start), u(0x10000)))
	track := box("trak", box("tkhd", make([]byte, 12), u(1), make([]byte, 68)), edit, mdia)
	src := mp4.Join(box("mdat", bytes.Repeat([]byte{1, 0x65}, 5)),
		box("moov", box("mvhd", make([]byte, 12), u(1000), u(167)), track))
	m, err := media.Parse(bytes.NewReader(src), int64(len(src)), media.ParseOptions{LegacyTiming: true, IgnoreEditList: ignore})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestPaddedVideoEdit(t *testing.T) {
	m := paddedVideo(t, 180000, 190000, false)
	v := m.Tracks[0]
	if v.Duration != 10000 || v.InitialPTSDelay != 4000 || len(v.Samples) != 5 {
		t.Errorf("duration=%d initial delay=%d frames=%d", v.Duration, v.InitialPTSDelay, len(v.Samples))
	}
	for i, want := range []int64{4000, 12000, 8000, 6000, 10000} {
		if s := v.Samples[i]; s.DTS != int64(i)*2000 || s.PTS != want {
			t.Errorf("frame %d: DTS=%d PTS=%d", i, s.DTS, s.PTS)
		}
	}
	// IgnoreEditList and genuine trim edits must keep the existing legacy behavior.
	for _, other := range []*media.Movie{
		paddedVideo(t, 180000, 190000, true),
		paddedVideo(t, 178000, 190000, false),
		paddedVideo(t, 180000, 10000, false),
	} {
		if other.Tracks[0].Samples[0].PTS != 180000 {
			t.Error("unrelated edit was compensated")
		}
	}
}

func TestPaddedVideoTransportClock(t *testing.T) {
	m := paddedVideo(t, 180000, 190000, false)
	m.Tracks = append(m.Tracks, &media.Track{ID: 2, Type: "audio", Codec: "mp4a", Timescale: 48000,
		CodecConfig: mp4.FullBox("esds", 0, 0, []byte{5, 2, 0x11, 0x90}),
		Samples:     []media.Sample{{Payload: &media.SamplePayload{Data: []byte{1}}, Duration: 1024}}})
	for _, align := range []bool{false, true} {
		ctx := context.Background()
		data, err := hls.Segment(ctx, m, media.Segment{Index: 1, EndMS: 167}, hls.Options{AlignPTS: align})
		if err != nil {
			t.Fatal(err)
		}
		d := astits.NewDemuxer(ctx, bytes.NewReader(data))
		video, audio, dts := int64(-1), int64(-1), int64(-1)
		for video < 0 || audio < 0 {
			p, err := d.NextData()
			if err != nil {
				t.Fatal(err)
			}
			if p.PES == nil {
				continue
			}
			h := p.PES.Header.OptionalHeader
			if p.PID == 256 && video < 0 {
				video = h.PTS.Base
				dts = h.DTS.Base
			}
			if p.PID == 257 && audio < 0 {
				audio = h.PTS.Base
			}
		}
		if video != 9090 || audio != video || dts != 3090 {
			t.Errorf("align=%t: video PTS=%d DTS=%d and audio PTS=%d", align, video, dts, audio)
		}
	}
}

func TestPaddedVideoMP4Clock(t *testing.T) {
	m := paddedVideo(t, 180000, 190000, false)
	ctx := context.Background()
	progressive, err := mp4.Progressive(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	init, err := mp4.Init(m)
	if err != nil {
		t.Fatal(err)
	}
	fragment, err := mp4.Fragment(ctx, m, media.Segment{Index: 1, EndMS: 167})
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"mp4": progressive, "fmp4": mp4.Join(init, fragment)} {
		out, err := media.Parse(bytes.NewReader(b), int64(len(b)), media.ParseOptions{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for i, want := range []int64{0, 8000, 4000, 2000, 6000} {
			if s := out.Tracks[0].Samples[i]; s.PTS != want || s.DTS != int64(i)*2000 {
				t.Errorf("%s sample %d: PTS=%d DTS=%d", name, i, s.PTS, s.DTS)
			}
		}
	}
}
