package mp4

import (
	"bytes"
	"encoding/binary"
	"go-vod/internal/media"
	"testing"
)

func TestProgressiveVariableTimingRuns(t *testing.T) {
	// Alternate both tables on every sample. A builder which recopies the
	// preceding runs for each append becomes quadratic for long VFR media.
	const n = 30000
	tr := &media.Track{ID: 1, Type: "audio", Codec: "mp4a", Timescale: 48000, SampleRate: 48000, Channels: 2}
	var dts int64
	for i := 0; i < n; i++ {
		dur := uint32(1023 + i%2)
		tr.Samples = append(tr.Samples, media.Sample{Size: 1, DTS: dts, PTS: dts + int64(1-2*(i%2)), Duration: dur, Keyframe: true})
		dts += int64(dur)
	}
	tr.Duration = dts
	header, refs, err := ProgressiveLayout(&media.Movie{Timescale: 48000, Duration: dts, Tracks: []*media.Track{tr}})
	if err != nil || len(refs) != n {
		t.Fatal(len(refs), err)
	}
	for _, typ := range []string{"stts", "ctts"} {
		p := bytes.Index(header, []byte(typ))
		if p < 0 || len(header) < p+12+8*n || binary.BigEndian.Uint32(header[p+8:]) != n {
			t.Fatal(typ, p)
		}
		for i := 0; i < n; i++ {
			row := header[p+12+i*8:]
			expected := int32(1023 + i%2)
			if typ == "ctts" {
				expected = int32(1 - 2*(i%2))
			}
			if binary.BigEndian.Uint32(row) != 1 || int32(binary.BigEndian.Uint32(row[4:])) != expected {
				t.Fatal(typ, i)
			}
		}
	}
}
