package media

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestChapterReferenceDoesNotHideCaptions(t *testing.T) {
	for _, tc := range []struct {
		reference uint32
		want      int
	}{{8, 1}, {9, 2}} {
		data := rewriteFixtureBox(indexedFixture(), []string{"moov"}, func(movie []byte) []byte {
			parts, err := children(movie)
			if err != nil {
				t.Fatal(err)
			}
			orig := parts[1].data
			audio := testBox("trak", orig, testBox("tref", testBox("chap", words(tc.reference))))
			sub := rewriteFixtureBox(orig, []string{"tkhd"}, func(b []byte) []byte { binary.BigEndian.PutUint32(b[12:], 8); return b })
			sub = rewriteFixtureBox(sub, []string{"mdia", "hdlr"}, func(b []byte) []byte { copy(b[8:], "text"); return b })
			sub = bytes.Replace(sub, []byte("mp4a"), []byte("text"), 1)
			return bytes.Join([][]byte{testBox("mvhd", parts[0].data), audio, testBox("trak", sub)}, nil)
		})
		m, err := Parse(bytes.NewReader(data), int64(len(data)), ParseOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(m.Tracks) != tc.want || m.Tracks[0].Type != "audio" {
			t.Fatalf("reference %d: got %d tracks, want %d", tc.reference, len(m.Tracks), tc.want)
		}
	}
}
