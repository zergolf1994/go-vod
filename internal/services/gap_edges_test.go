package services

import (
	"context"
	"go-vod/internal/media"
	"testing"
)

func TestGapRepeatedCutsDoNotAccumulateAudioError(t *testing.T) {
	// 40 gaps at 25 fps. Each 503 ms skip requires 21.66 AAC frames
	// at 44.1 kHz, rounding each independently would lose 14 frames.
	v := &media.Track{Type: "video", Timescale: 1000, SortedDTS: true, Duration: 41000 + 40*503}
	for i := 0; i < 1025; i++ {
		d := int64(i*40 + i/25*503)
		dur := uint32(40)
		if i%25 == 24 && i < 1000 {
			dur += 503
		}
		v.Samples = append(v.Samples, media.Sample{DTS: d, PTS: d, Duration: dur, Keyframe: i%25 == 0})
	}
	a := &media.Track{Type: "audio", Codec: "mp4a", SampleRate: 44100, Timescale: 44100, Duration: 2695392, SortedDTS: true}
	for n := int64(0); n < a.Duration; n += 1024 {
		a.Samples = append(a.Samples, media.Sample{DTS: n, PTS: n, Duration: uint32(min(int64(1024), a.Duration-n)), Offset: n})
	}
	m := &media.Movie{Tracks: []*media.Track{a, v}, Timescale: 1000}
	if err := compactTimeline(t.Context(), []sourceView{{movie: m}}, 500, true); err != nil {
		t.Fatal(err)
	}
	if v.Duration != 41000 || v.Samples[1000].PTS != 40000 {
		t.Fatalf("repeated gaps left on video timeline %d", v.Duration)
	}
	if abs64(a.Duration-1808100) > 512 {
		t.Fatalf("AAC drift %d samples", a.Duration-1808100)
	}
	for i, s := range a.Samples {
		if s.DTS != int64(i)*1024 || s.PTS != s.DTS {
			t.Fatalf("AAC clock at %d: %+v", i, s)
		}
		if i > 0 && s.Offset-a.Samples[i-1].Offset > 1024 {
			elapsed := (s.Offset*10 + 20000) / 662823 // 1.503 seconds per original interval
			if abs64((s.Offset-s.DTS)*10-elapsed*221823) > 5120 {
				t.Fatalf("rounding drift after cut %d, offset %d, DTS %d", elapsed, s.Offset, s.DTS)
			}
		}
	}
}

func TestGapRejectUnprovenCuts(t *testing.T) {
	for _, scenario := range []string{"lowFPS", "vfr", "ptsOnly", "dtsOnly", "subtitle", "alternateVideo", "audioOnly", "canceled"} {
		t.Run(scenario, func(t *testing.T) {
			v := &media.Track{Type: "video", Timescale: 1000, SortedDTS: true}
			var d int64
			for n := 0; n < 50; n++ {
				step := int64(40)
				if n == 25 {
					step += 5000
				}
				if scenario == "lowFPS" {
					step = 1000
				}
				if scenario == "vfr" && n >= 26 {
					step = 80
				}
				p := d
				if scenario == "dtsOnly" && n <= 25 {
					p += 5000
				}
				if scenario == "ptsOnly" {
					step = 40
					if n > 25 {
						p += 5000
					}
				}
				v.Samples = append(v.Samples, media.Sample{DTS: d, PTS: p, Duration: uint32(step)})
				d += step
			}
			v.Duration = d
			m := &media.Movie{Timescale: 1000, Duration: d, Tracks: []*media.Track{v}}
			switch scenario {
			case "subtitle":
				m.Tracks = append(m.Tracks, &media.Track{Type: "subtitle"})
			case "alternateVideo":
				m.Tracks = append(m.Tracks, &media.Track{Type: "video"})
			case "audioOnly":
				v.Type = "audio"
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if scenario == "canceled" {
				cancel()
			}
			err := compactTimeline(ctx, []sourceView{{movie: m}}, 500, true)
			if err != ctx.Err() || v.Duration != d {
				t.Fatalf("%s duration changed from %d to %d, err %v", scenario, d, v.Duration, err)
			}
		})
	}
}
