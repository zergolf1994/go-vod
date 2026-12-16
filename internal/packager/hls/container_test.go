package hls

import (
	"strings"
	"testing"

	"go-vod/internal/media"
)

func TestHEAACContainer(t *testing.T) {
	aac := func(asc ...byte) *media.Track {
		// ES descriptor, DecoderConfigDescriptor, then DecoderSpecificInfo.
		n := byte(len(asc))
		esds := []byte{
			0, 0, 0, 34 + n, 'e', 's', 'd', 's', 0, 0, 0, 0,
			3, 20 + n, 0, 1, 0,
			4, 15 + n, 0x40, 0x15, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
			5, n,
		}
		return &media.Track{Type: "audio", Codec: "mp4a", CodecConfig: append(esds, asc...)}
	}
	avc := &media.Track{Type: "video", Codec: "avc1"}
	lc := aac(0x12, 0x10)
	he := aac(0x2b, 0x92, 0x08, 0x00)
	hev2 := aac(0xeb, 0x8a, 0x08, 0x00)
	muxed := &media.Movie{Tracks: []*media.Track{avc, he}}
	audio := &media.Movie{Tracks: []*media.Track{hev2}}
	standard := &media.Movie{Tracks: []*media.Track{avc, lc}}
	concat := &media.Movie{Parts: []media.Part{{Movie: standard}, {Movie: muxed}}}

	for _, tc := range []struct {
		name       string
		movie      *media.Movie
		mode, want string
	}{
		{"H264 and HE-AAC", muxed, "auto", "fmp4"},
		{"HE-AACv2 audio only", audio, "", "fmp4"},
		{"HE-AAC in a later clip", concat, "auto", "fmp4"},
		{"H264 and AAC-LC", standard, "auto", "mpegts"},
		{"explicit MPEG-TS", muxed, "mpegts", "mpegts"},
		{"explicit TS alias", audio, "ts", "mpegts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Container(tc.movie, Options{Container: tc.mode}); got != tc.want {
				t.Fatalf("Container() = %q, want %q", got, tc.want)
			}
		})
	}

	playlist, err := Playlist(muxed, []media.Segment{{Index: 1, EndMS: 5000}}, Options{Container: "auto", Selector: "-v1-a1"})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(playlist); !strings.Contains(s, `#EXT-X-MAP:URI="init-v1-a1.mp4"`) || !strings.Contains(s, "seg-1-v1-a1.m4s") {
		t.Fatalf("expected fMP4 playlist, got:\n%s", s)
	}
}
