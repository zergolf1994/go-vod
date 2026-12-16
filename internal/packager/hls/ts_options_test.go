package hls

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/asticode/go-astits"
	"go-vod/internal/media"
)

func audioPacketStats(t *testing.T, b []byte) ([]byte, []int64) {
	t.Helper()
	d := astits.NewDemuxer(context.Background(), bytes.NewReader(b))
	var data []byte
	var pts []int64
	for {
		p, err := d.NextData()
		if err == io.EOF || err == astits.ErrNoMorePackets {
			return data, pts
		}
		if err != nil {
			t.Fatal(err)
		}
		if p.PES != nil && p.PES.Header.StreamID == 0xc0 {
			data = append(data, p.PES.Data...)
			pts = append(pts, p.PES.Header.OptionalHeader.PTS.Base)
		}
	}
}

func TestTSFramePacking(t *testing.T) {
	const frames = 40
	audio := &media.Track{Type: "audio", Codec: "mp3 ", Timescale: 1000}
	video := &media.Track{Type: "video", Codec: "avc1", Timescale: 1000, CodecConfig: []byte{0, 0, 0, 15, 'a', 'v', 'c', 'C', 1, 0x64, 0, 0x1f, 0xff, 0xe0, 0}}
	m := &media.Movie{Tracks: []*media.Track{video, audio}, Timescale: 1000, Duration: frames * 20}
	var want []byte
	for i := range frames {
		dts := int64(i * 20)
		// Small, known payloads expose the TS packet padding.
		frame := bytes.Repeat([]byte{byte(i + 1)}, 70)
		want = append(want, frame...)
		audio.Samples = append(audio.Samples, media.Sample{Payload: &media.SamplePayload{Data: frame}, Size: 70, DTS: dts, PTS: dts, Duration: 20})
		if i%2 == 0 {
			video.Samples = append(video.Samples, media.Sample{Payload: &media.SamplePayload{Data: []byte{0, 0, 0, 2, 0x65, 0xf0}}, Size: 6, DTS: dts, PTS: dts, Duration: 40, Keyframe: i%20 == 0})
		}
	}
	seg := media.Segment{Index: 1, EndMS: frames * 20}
	on, off := true, false
	defaultTS, err := transportStream(context.Background(), m, seg)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		options Options
		groups  []int64
		padded  bool
	}{
		{"default", Options{}, nil, true},
		{"aligned", Options{AlignFrames: &on}, nil, true},
		{"buffered", Options{AlignFrames: &off}, []int64{9090, 9090 + 32400, 9090 + 64800}, false},
		{"interleaved", Options{InterleaveFrames: true}, []int64{9090, 9090 + 63000}, true},
		{"packed interleaved", Options{InterleaveFrames: true, AlignFrames: &off}, []int64{9090, 9090 + 63000}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, ranges, err := transportStreamRanges(context.Background(), m, seg, tc.options)
			if err != nil {
				t.Fatal(err)
			}
			if len(b)%188 != 0 {
				t.Fatal("unaligned transport stream")
			}
			if tc.groups == nil && !bytes.Equal(defaultTS, b) {
				t.Fatal("default packet layout changed")
			}
			got, pts := audioPacketStats(t, b)
			if !bytes.Equal(got, want) {
				t.Fatalf("audio payload mismatch: %d bytes", len(got))
			}
			if tc.groups != nil && !slices.Equal(pts, tc.groups) || tc.groups == nil && len(pts) != frames {
				t.Fatalf("unexpected PES start times %v", pts)
			}
			var packets, videoDuringPES int
			for i := 0; i < len(b); i += 188 {
				p := b[i : i+188]
				pid := uint16(p[1]&0x1f)<<8 | uint16(p[2])
				if pid == 257 {
					if int(p[3]&15) != packets%16 {
						t.Fatal("audio continuity counter")
					}
					packets++
				} else if pid == 256 && packets > 0 && packets < 5 {
					videoDuringPES++
				}
			}
			if tc.padded && packets != frames || !tc.padded && packets >= frames {
				t.Fatalf("unexpected audio packet count %d", packets)
			}
			if tc.options.InterleaveFrames && videoDuringPES == 0 {
				t.Fatal("video missing between audio packets")
			}
			index, err := IFrames(context.Background(), m, []media.Segment{seg}, tc.options)
			if err != nil || len(ranges) != 2 {
				t.Fatalf("I-frame ranges: %v %v", ranges, err)
			}
			for _, r := range ranges {
				if !strings.Contains(string(index), fmt.Sprintf("#EXT-X-BYTERANGE:%d@%d\n", r.size, r.offset)) {
					t.Fatalf("stale I-frame range %v in %s", r, index)
				}
			}
		})
	}
}

func TestTSAudioGroupBounds(t *testing.T) {
	a := &media.Track{Type: "audio", Codec: "mp4a"}
	samples := make([]tsSample, 50)
	for i := range samples {
		dts := int64(i * 900)
		samples[i] = tsSample{track: a, pid: 257, dts: dts, pts: dts, sample: media.Sample{DTS: dts, PTS: dts, Size: 2000, Duration: 900}}
	}
	if size, n := audioGroup(samples, true, false); n != 32 || size != 32*2007 {
		t.Errorf("PES length cap %d/%d", size, n)
	}
	if size, n := audioGroup(samples, false, false); n != 1 || size != 2007 {
		t.Errorf("non-interleaved payload cap %d/%d", size, n)
	}
	samples[2].sample.PTS++
	if _, n := audioGroup(samples, true, false); n != 2 {
		t.Errorf("joined frames across a PTS gap: %d", n)
	}
}

func TestTSFramePackingDecode(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg required for transport stream decode verification")
	}
	p := filepath.Join(t.TempDir(), "av.mp4")
	makeFile := exec.Command(ff, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=25", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", "2", "-c:v", "libx264", "-g", "25", "-bf", "2", "-c:a", "aac", "-y", p)
	if out, err := makeFile.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, out)
	}
	src, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	m, err := media.Parse(bytes.NewReader(src), int64(len(src)), media.ParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	seg := media.Segment{Index: 1, EndMS: 3000}
	off := false
	options := []Options{{}, {AlignFrames: &off}, {InterleaveFrames: true}, {InterleaveFrames: true, AlignFrames: &off}}
	for _, audioOnly := range []bool{false, true} {
		target := *m
		if audioOnly {
			for _, track := range m.Tracks {
				if track.Type == "audio" {
					target.Tracks = []*media.Track{track}
				}
			}
		}
		var original []byte
		for i, o := range options {
			b, err := Segment(context.Background(), &target, seg, o)
			if err != nil {
				t.Fatal(err)
			}
			payload, _ := audioPacketStats(t, b)
			if i == 0 {
				original = payload
			}
			if len(payload) == 0 || !bytes.Equal(payload, original) {
				t.Fatalf("AAC changed in mode %d", i)
			}
			cmd := exec.Command(ff, "-v", "error", "-xerror", "-f", "mpegts", "-i", "pipe:0", "-map", "0:a:0", "-map", "0:v:0?", "-f", "null", "-")
			cmd.Stdin = bytes.NewReader(b)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("decode audioOnly=%t mode=%d: %v %s", audioOnly, i, err, output)
			}
		}
	}
}
