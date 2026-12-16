package mp4

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"testing"

	"go-vod/internal/media"
)

func rangeMovie() *media.Movie {
	tracks := []*media.Track{}
	for n := 0; n < 3; n++ {
		tr := &media.Track{ID: uint32(n + 1), Type: "audio", Codec: "mp4a", Timescale: 48000, SampleRate: 48000, Channels: 2, Reader: bytes.NewReader([]byte("abcxyz"))}
		if n != 1 {
			tr.Duration = 3 * 1024
			tr.Samples = []media.Sample{
				{DTS: 0, PTS: 0, Duration: 1024, Offset: 0, Size: 3, Keyframe: true},
				{DTS: 1024, PTS: 1024, Duration: 1024, Offset: 3, Size: 0},
				{DTS: 2048, PTS: 2048, Duration: 1024, Payload: &media.SamplePayload{Data: []byte{byte(n), 1}}, Size: 2, Keyframe: true},
			}
		}
		tracks = append(tracks, tr)
	}
	return &media.Movie{Timescale: 48000, Duration: 3072, Tracks: tracks}
}

func TestProgressiveCompactRangeLayout(t *testing.T) {
	m := rangeMovie()
	all, err := Progressive(t.Context(), m)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(all)); got != "31c8eebc6ff12921ed4654c3a3631458722540702e595c76388c6fb53d6beb38" {
		t.Fatalf("file bytes changed %s", got)
	}
	r, err := ProgressiveReader(m)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.refs) > 0 || len(r.ends) > 0 || len(r.tracks) != len(m.Tracks) {
		t.Fatal("progressive range duplicated sample metadata")
	}
	if r.Size() != int64(len(all)) {
		t.Fatal("wrong output length")
	}
	for off := len(all) - 18; off <= len(all); off++ {
		buf := make([]byte, 7)
		n, err := r.ReadAt(buf, int64(off))
		want := all[off:min(off+len(buf), len(all))]
		if n != len(want) || !bytes.Equal(buf[:n], want) || (n < len(buf) && !errors.Is(err, io.EOF)) {
			t.Fatal("cross-track read", off, n, err)
		}
	}
}

func BenchmarkProgressiveRangeLayout(b *testing.B) {
	m := rangeMovie()
	tr := m.Tracks[0]
	m.Tracks = m.Tracks[:1]
	tr.Samples = make([]media.Sample, 30000)
	for i := range tr.Samples {
		tr.Samples[i] = media.Sample{DTS: int64(i * 1024), PTS: int64(i * 1024), Duration: 1024, Size: 100, Keyframe: true}
	}
	tr.Duration = 30000 * 1024
	m.Duration = tr.Duration
	b.ReportAllocs()
	for b.Loop() {
		r, err := ProgressiveReader(m)
		if err != nil || r.Size() == 0 {
			b.Fatal(err)
		}
	}
}

func TestProgressiveReaderCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ProgressiveReaderContext(ctx, rangeMovie()); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation", err)
	}
}
