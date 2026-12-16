package services

import (
	"bytes"
	"go-vod/internal/config"
	"go-vod/internal/mapping"
	"go-vod/internal/media"
	"go-vod/internal/packager/mp4"
	"testing"
)

// 8 seconds of picture at 25 fps, with a 5 second hole at 4s. The
// presentation jump precedes the decode jump by two reordered samples.
func gapFixture(t *testing.T, video bool, audio string) []byte {
	t.Helper()
	m := &media.Movie{Timescale: 1000, Duration: 13000}
	add := func(tr *media.Track, dts, pts, duration int64, key bool, marker byte) {
		tr.Samples = append(tr.Samples, media.Sample{DTS: dts, PTS: pts, Duration: uint32(duration), Keyframe: key, Size: 6, Payload: &media.SamplePayload{Data: []byte{0, 0, 0, 2, 0x65, marker}}})
	}
	if video {
		v := &media.Track{ID: 1, Index: 1, Type: "video", Codec: "avc1", Timescale: 1000, Duration: 13000, Width: 320, Height: 180, CodecConfig: mp4.Box("avcC", []byte{1, 66, 0, 30, 255, 224, 0})}
		for i := int64(0); i < 200; i++ {
			d, p, delta := i*40, i*40+80, int64(40)
			if i == 101 {
				delta += 5000
			}
			if i >= 102 {
				d += 5000
			}
			if i >= 100 {
				p += 5000
			}
			if i == 101 {
				p += 40
			}
			if i == 102 {
				p -= 40
			}
			add(v, d, p, delta, i%25 == 0, byte(i))
		}
		m.Tracks = append(m.Tracks, v)
	}
	if audio != "" {
		a := &media.Track{ID: 2, Index: 1, Type: "audio", Codec: "mp4a", Timescale: 48000, Duration: 624000, SampleRate: 48000, Channels: 2, CodecConfig: mp4.Box("esds", []byte{0, 0, 0, 0})}
		if audio == "compact" {
			a.Duration = 384000
		}
		if audio == "ambiguous" {
			a.Duration = 480000
		}
		for d := int64(0); d < a.Duration; {
			delta := min(int64(1024), a.Duration-d)
			if audio == "shared" && d == 191488 {
				delta += 240000
			}
			add(a, d, d, delta, true, byte(d/1024))
			d += delta
		}
		m.Tracks = append(m.Tracks, a)
	}
	b, err := mp4.Progressive(t.Context(), m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestGapPlaybackKeepsReorderedFramesAndOriginalIndex(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "g.mp4", gapFixture(t, true, ""))
	writeMapping(t, dir, mapping.Set{Sequences: []mapping.Sequence{{Clips: []mapping.Clip{sourceClip("g.mp4")}}}})
	e := engineFor(t, dir, func(c *config.Config) {
		c.HLSSkipGaps = true
		c.AlignKeyframes = true
		c.ManifestDurations = "accurate"
	})
	get := func(path string, want int64) *media.Track {
		r, err := e.ResolvePlayback(t.Context(), requestFor(t, path))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(r.Close)
		tr := r.Set.Sequences[0].Movie.Tracks[0]
		if tr.Duration != want || len(tr.Samples) != 200 {
			t.Fatalf("%s duration=%d, frames=%d, wanted %d/200", path, tr.Duration, len(tr.Samples), want)
		}
		if end := r.Segments[0][len(r.Segments[0])-1].EndMS; end != want {
			t.Fatalf("%s end=%d", path, end)
		}
		return tr
	}
	get("/dash/list.json/manifest.mpd", 13000)
	tr := get("/hls/list.json/index-v1.m3u8", 8000)
	init, initErr := mp4.Init(&media.Movie{Tracks: []*media.Track{tr}, Timescale: 1000, Duration: 8000})
	if initErr != nil || !bytes.Contains(init, []byte("elst")) || tr.InitialPTSDelay != 80 {
		t.Error("fMP4 presentation must compensate the 80 ms reorder delay on the compacted timeline")
	}
	for i, want := range []int64{4040, 4080, 4160, 4120, 4200} {
		s := tr.Samples[99+i]
		if s.DTS != int64(99+i)*40 || s.PTS != want || s.Duration != 40 {
			t.Fatalf("at %d %+v", 99+i, s)
		}
		data, err := tr.ReadSample(s)
		if err != nil || !bytes.Equal(data, []byte{0, 0, 0, 2, 0x65, byte(99 + i)}) {
			t.Fatalf("payload %d %v", i, err)
		}
	}
	again := get("/hls/list.json/seg-5-v1.ts", 8000)
	if &tr.Samples[0] != &again.Samples[0] {
		t.Fatal("corrected source index not shared")
	}
	get("/dash/list.json/manifest.mpd", 13000)
	e.Config.HLSGapThresholdMS = 5100
	get("/hls/list.json/index-v1.m3u8", 13000)
	e.Config.HLSSkipGaps = false
	get("/hls/list.json/index-v1.m3u8", 13000)
}

func TestGapAudioUsesVideoTimelineBeforeSelection(t *testing.T) {
	for _, audio := range []string{"continuous", "shared", "compact", "ambiguous"} {
		for _, split := range []bool{false, true} {
			name := audio
			if split {
				name += "-split"
			}
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				set := mapping.Set{Sequences: []mapping.Sequence{{Clips: []mapping.Clip{sourceClip("g.mp4")}}}}
				vsel, asel := "v1", "a1"
				if split {
					writeTestFile(t, dir, "g.mp4", gapFixture(t, true, ""))
					writeTestFile(t, dir, "a.mp4", gapFixture(t, false, audio))
					set.Sequences = append([]mapping.Sequence{{Clips: []mapping.Clip{sourceClip("a.mp4")}}}, set.Sequences...)
					vsel, asel = "f2-v1", "f1-a1"
				} else {
					writeTestFile(t, dir, "g.mp4", gapFixture(t, true, audio))
				}
				writeMapping(t, dir, set)
				e := engineFor(t, dir, func(c *config.Config) {
					c.HLSSkipGaps = true
					c.AlignKeyframes = true
					c.ManifestDurations = "accurate"
				})
				for _, sel := range []string{asel, vsel, asel} {
					r, err := e.ResolvePlayback(t.Context(), requestFor(t, "/hls/list.json/index-"+sel+".m3u8"))
					if err != nil {
						t.Fatal(err)
					}
					defer r.Close()
					tr := r.Set.Sequences[0].Movie.Tracks[0]
					want := int64(8000)
					if audio == "ambiguous" {
						want = 13000
						if sel == asel {
							want = 10000
						}
					}
					end := media.RescaleRound(tr.Duration, tr.Timescale, 1000)
					if abs64(end-want) > 11 {
						t.Fatalf("%s duration %d want %d", sel, end, want)
					}
					if sel == asel && audio != "ambiguous" {
						for i := 1; i < len(tr.Samples); i++ {
							prev, cur := tr.Samples[i-1], tr.Samples[i]
							if cur.DTS-prev.DTS != 1024 || prev.Duration != 1024 {
								t.Fatalf("at %d audio step %d duration %d", i, cur.DTS-prev.DTS, prev.Duration)
							}
						}
						if audio == "continuous" && len(tr.Samples) != 376 {
							t.Fatalf("need 610 - 234 AAC packets, got %d", len(tr.Samples))
						}
					}
				}
			})
		}
	}
}

func TestGapGroupBudgetAndVersion(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "v.mp4", gapFixture(t, true, ""))
	writeTestFile(t, dir, "a.mp4", gapFixture(t, false, "continuous"))
	writeMapping(t, dir, mapping.Set{Sequences: []mapping.Sequence{
		{Clips: []mapping.Clip{sourceClip("v.mp4")}},
		{Clips: []mapping.Clip{sourceClip("a.mp4")}},
	}})
	req := requestFor(t, "/hls/list.json/index-f1-v1.m3u8")
	e := engineFor(t, dir, func(c *config.Config) { c.HLSSkipGaps = true; c.AlignKeyframes = true })
	get := func(want int64) {
		r, err := e.ResolvePlayback(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		if got := r.Set.Sequences[0].Movie.Tracks[0].Duration; got != want {
			t.Fatalf("unexpected video duration %d want %d", got, want)
		}
	}
	get(8000)
	writeTestFile(t, dir, "a.mp4", gapFixture(t, false, "ambiguous"))
	get(13000)
	tiny := engineFor(t, dir, func(c *config.Config) { c.HLSSkipGaps = true; c.MaxIndexBytes = 192 * 500 })
	// Each track separately fits, but retaining both in the same cache group
	// cannot exceed the configured index budget.
	if r, err := tiny.ResolvePlayback(t.Context(), req); err == nil {
		r.Close()
		t.Fatal("synchronized sources exceeded the index budget")
	}
}

func TestGapEnabledFragmentKeepsSameOriginOnNormalVideo(t *testing.T) {
	v := &media.Track{Type: "video", Timescale: 90000, Duration: 90000, SortedDTS: true, InitialPTSDelay: 6000, Samples: []media.Sample{{PTS: 6000, DTS: 0, Duration: 3000}}}
	views := []sourceView{{movie: &media.Movie{Tracks: []*media.Track{v}, Timescale: 1000, Duration: 1000}}}
	for _, tc := range []struct {
		align, presentation bool
		want                int64
	}{{true, false, 6000}, {true, true, 0}, {false, false, 0}} {
		v.PresentationEdit = tc.presentation
		v.FragmentEditDelay = 0
		if err := compactTimeline(t.Context(), views, 500, tc.align); err != nil {
			t.Fatal(err)
		}
		if v.FragmentEditDelay != tc.want || v.Samples[0].PTS != 6000 || v.Samples[0].DTS != 0 || v.Duration != 90000 {
			t.Errorf("%+v got edit delay %d", tc, v.FragmentEditDelay)
		}
	}
}
