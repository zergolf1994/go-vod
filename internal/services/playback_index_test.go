package services

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go-vod/internal/config"
	"go-vod/internal/mapping"
	"go-vod/internal/media"
	"go-vod/internal/segmenter"
)

func TestPlaybackReadOnlyMetadata(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "film.mp4", fixtureMP4(t, 1, 0x31))
	writeMapping(t, dir, mapping.Set{Sequences: []mapping.Sequence{{Clips: []mapping.Clip{sourceClip("film.mp4")}}}})
	e := engineFor(t, dir, func(c *config.Config) { c.ManifestDurations = "accurate"; c.AlignKeyframes = true })
	req := requestFor(t, "/hls/list.json/seg-1-v1.ts")
	read := func(r mapping.Request) *media.Track {
		t.Helper()
		result, err := e.ResolvePlayback(t.Context(), r)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(result.Close)
		tr := result.Set.Sequences[0].Movie.Tracks[0]
		if s, err := tr.ReadSample(tr.Samples[0]); err != nil || s[len(s)-1] != 0x31 {
			t.Fatalf("reader %x %v", s, err)
		}
		return tr
	}
	first := read(req)
	first.Label = "only on this request"
	another := read(req)
	if first == another || first.Reader == another.Reader || first.Label == another.Label ||
		&first.Samples[0] != &another.Samples[0] || cap(another.Samples) != len(another.Samples) {
		t.Fatal("only the immutable sample table should be reused on playback")
	}
	shifted := read(requestFor(t, "/hls/shift/v120/list.json/seg-1-v1.ts"))
	if &shifted.Samples[0] == &first.Samples[0] || first.Samples[0].DTS != 0 {
		t.Fatal("shift modified cached sample table")
	}
	mutable, err := e.Resolve(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer mutable.Close()
	mutable.Set.Sequences[0].Movie.Tracks[0].Samples[0].DTS = 222
	if read(req).Samples[0].DTS != 0 || e.Metadata.Stats().StoreOK != 1 {
		t.Fatal("mutable result changed cached read-only index")
	}
}

func testIndex(n int) *indexedMovie {
	t := &media.Track{Type: "video", Timescale: 1000, Duration: int64(n) * 40, ID: 1, LegacyTiming: true, Samples: make([]media.Sample, n)}
	for i := range t.Samples {
		t.Samples[i] = media.Sample{DTS: int64(i * 40), PTS: int64(i * 40), Duration: 40, Keyframe: i%25 == 0}
	}
	m := &media.Movie{Duration: t.Duration, Timescale: t.Timescale, Tracks: []*media.Track{t}}
	return &indexedMovie{Movie: m, cutBudget: metadataBytes(m) / 64}
}

func TestPlaybackCutsBoundAndIsolation(t *testing.T) {
	idx := testIndex(500)
	o := segmenter.Options{DurationMS: 4000, AlignToKeyframes: true, Accurate: true, StartIndex: 1, Now: time.Now()}
	start, err := idx.cuts(idx.Movie, o)
	if err != nil || len(start) != 5 {
		t.Fatalf("unexpected cuts %v %v", start, err)
	}
	o.Now = o.Now.Add(24 * time.Hour)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			next, err := idx.cuts(bindMovie(idx.Movie, nil, true), o)
			if err != nil || len(next) != 5 || &start[0] != &next[0] {
				t.Error("playback did not reuse static source boundaries")
			}
		})
	}
	wg.Wait()
	moved := bindMovie(idx.Movie, nil, false)
	moved.Tracks[0].Samples[100].Keyframe = false
	other, err := idx.cuts(moved, o)
	if err != nil || len(other) == 0 || other[0].EndMS != 5000 {
		t.Fatal("reused cuts on a changed sample index", err)
	}
	o.StartIndex = 3
	other, err = idx.cuts(idx.Movie, o)
	if err != nil || len(other) == 0 || other[0].Index != 3 {
		t.Fatal("reused cuts for another start index", err)
	}
	idx.cutBudget = 1
	o.StartIndex = 4
	if _, err = idx.cuts(idx.Movie, o); err != nil || idx.cutTimes[0].Index != 3 {
		t.Fatal("oversize cut list retained")
	}
}

type largeProbe struct{ *metadataInput }

func (r largeProbe) Size() int64 { return 1 << 30 }

func TestColdLargeParseGateCancellation(t *testing.T) {
	e := engineFor(t, t.TempDir(), nil)
	data := fixtureMP4(t, 1, 0x31)
	small := &metadataInput{bytes.NewReader(data)}
	large := largeProbe{small}
	if _, _, err := e.metadataView(t.Context(), small, "warm", true, true); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		e.largeParse = make(chan struct{}, 1) // queue belongs to the synctest bubble
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		e.largeParse <- struct{}{}
		result := make(chan error, 1)
		go func() {
			_, _, err := e.metadataView(ctx, large, "cold", true, true)
			result <- err
		}()
		synctest.Wait()
		select {
		case err := <-result:
			t.Fatalf("large file skipped gate %v", err)
		default:
		}
		// Cache hits and tiny sources must remain available.
		if _, _, err := e.metadataView(ctx, large, "warm", true, true); err != nil {
			t.Fatal(err)
		}
		if _, _, err := e.metadataView(ctx, small, "small", true, true); err != nil {
			t.Fatal(err)
		}
		cancel()
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		<-e.largeParse
		if len(e.gates) != 0 {
			t.Fatal("canceled wait leaked source gate")
		}
	})
}

func TestMetadataChargeAccountsForAuxiliaryIndex(t *testing.T) {
	m := &media.Movie{Tracks: []*media.Track{{Samples: make([]media.Sample, 1, 8)}}}
	base := metadataBytes(m)
	if base < 8*media.SampleIndexBytes {
		t.Fatal("ignored spare sample capacity")
	}
	m.Tracks[0].Encryption = &media.Encryption{IVSize: 8}
	m.Tracks[0].Samples[0].Encryption = &media.SampleEncryption{IV: make([]byte, 8), Subsamples: make([]media.Subsample, 64)}
	if metadataBytes(m) < base+8+64*8 {
		t.Fatal("ignored auxiliary encryption bytes")
	}
}

// Compare full writable copies with the HTTP playback path for a 20 minute,
// 25 fps source. Both variants use the same sample representation.
func BenchmarkPlaybackIndex(b *testing.B) {
	idx := testIndex(30000)
	o := segmenter.Options{DurationMS: 4000, AlignToKeyframes: true, Accurate: true, StartIndex: 1}
	for _, tc := range []struct {
		name   string
		shared bool
	}{{"mutable", false}, {"playback", true}} {
		b.Run(tc.name, func(b *testing.B) {
			if _, err := idx.cuts(idx.Movie, o); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				view := bindMovie(idx.Movie, nil, tc.shared)
				if _, err := idx.cuts(view, o); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
