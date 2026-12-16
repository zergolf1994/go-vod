package transform

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"go-vod/internal/media"
)

type FilterOptions struct {
	Rate                          float64  // 0 means 1; supported range 0.5..2, at most two decimals
	Gain                          *float64 // linear multiplier; nil means 1; zero explicitly mutes
	Mix                           bool
	Gains                         []float64 // optional per-source linear multipliers
	DurationMS                    int64     // optional output cap; required when Silence is true
	SampleRate, Channels, Bitrate int
	Silence                       bool
}

func filterRate(rate float64) (int64, int64, error) {
	if rate == 0 {
		rate = 1
	}
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0.5 || rate > 2 || math.Abs(rate*100-math.Round(rate*100)) > 1e-8 {
		return 0, 0, fmt.Errorf("%w: rate must be 0.5..2 with at most two decimals", ErrInvalid)
	}
	n, d := int64(math.Round(rate*100)), int64(100)
	if n%10 == 0 {
		n /= 10
		d /= 10
	}
	return n, d, nil
}
func validGain(g float64) bool {
	return !math.IsNaN(g) && !math.IsInf(g, 0) && g >= 0 && g <= 1_000_000
}

func scaleTrack(t *media.Track, n, d int64, durationMS int64) (*media.Track, error) {
	if n == d {
		n, d = 1, 1
	}
	if uint64(t.Timescale)*uint64(n) > math.MaxUint32 {
		return nil, ErrLimit
	}
	cp := *t
	if t.Duration > math.MaxInt64/d || t.Duration < math.MinInt64/d {
		return nil, ErrLimit
	}
	cp.Timescale = uint32(int64(t.Timescale) * n)
	cp.Duration = t.Duration * d
	for _, ticks := range []int64{t.InitialPTSDelay, t.DecodeTimeShift, t.EditShift} {
		if ticks > math.MaxInt64/d || ticks < math.MinInt64/d {
			return nil, ErrLimit
		}
	}
	cp.InitialPTSDelay *= d
	cp.DecodeTimeShift *= d
	cp.EditShift *= d
	cp.Samples = make([]media.Sample, 0, len(t.Samples))
	for _, s := range t.Samples {
		if int64(s.Duration)*d > math.MaxUint32 || s.DTS > math.MaxInt64/d || s.PTS > math.MaxInt64/d || s.DTS < math.MinInt64/d || s.PTS < math.MinInt64/d {
			return nil, ErrLimit
		}
		s.DTS *= d
		s.PTS *= d
		s.Duration = uint32(int64(s.Duration) * d)
		if durationMS > 0 && media.Rescale(s.DTS, cp.Timescale, 1000) >= durationMS {
			break
		}
		cp.Samples = append(cp.Samples, s)
	}
	if durationMS > 0 && media.Rescale(cp.Duration, cp.Timescale, 1000) > durationMS {
		cp.Duration = media.Rescale(durationMS, 1000, cp.Timescale)
	}
	cp.Bitrate = uint64(float64(cp.Bitrate) * float64(n) / float64(d))
	cp.AverageBitrate = uint64(float64(cp.AverageBitrate) * float64(n) / float64(d))
	return &cp, nil
}

// Filter transforms decoded audio and scales compressed video timestamps without
// re-encoding video. The returned cleanup MUST outlive readers of the movie.
// Input movies remain owned by the caller and are never closed or mutated.
func (b *Backend) Filter(ctx context.Context, movies []*media.Movie, o FilterOptions) (result *media.Movie, cleanup func(), err error) {
	n, d, err := filterRate(o.Rate)
	if err != nil {
		return nil, nil, err
	}
	if o.Gain != nil && !validGain(*o.Gain) {
		return nil, nil, ErrInvalid
	}
	for _, g := range o.Gains {
		if !validGain(g) {
			return nil, nil, ErrInvalid
		}
	}
	if o.DurationMS < 0 || o.DurationMS > b.cfg.MaxDurationMS || o.SampleRate < 0 || o.SampleRate > 192000 || o.Channels < 0 || o.Channels > 8 || o.Bitrate < 0 || o.Bitrate > 8_000_000 {
		return nil, nil, ErrInvalid
	}
	if (!o.Silence && len(movies) == 0) || (!o.Mix && len(movies) > 1) || len(movies) > 64 || (o.Silence && (len(movies) != 0 || o.DurationMS <= 0)) {
		return nil, nil, ErrInvalid
	}
	if len(o.Gains) > 0 && len(o.Gains) != len(movies) {
		return nil, nil, ErrInvalid
	}
	result = &media.Movie{Timescale: 1000}
	var audio []*media.Track
	var sources []*media.Movie
	var sourceIndexes []int
	var videoFound bool
	for sourceIndex, m := range movies {
		if m == nil {
			return nil, nil, ErrInvalid
		}
		var ats []*media.Track
		for _, t := range m.Tracks {
			if t.Type == "audio" {
				ats = append(ats, t)
				audio = append(audio, t)
			}
		}
		if len(ats) > 0 {
			sources = append(sources, &media.Movie{Timescale: m.Timescale, Duration: m.Duration, Tracks: ats})
			sourceIndexes = append(sourceIndexes, sourceIndex)
		}
		if !videoFound {
			for _, t := range m.Tracks {
				if t.Type != "audio" {
					cp, e := scaleTrack(t, n, d, o.DurationMS)
					if e != nil {
						return nil, nil, e
					}
					result.Tracks = append(result.Tracks, cp)
					if t.Type == "video" {
						videoFound = true
					}
				}
			}
		}
	}
	if len(audio) == 0 && !o.Silence {
		if len(result.Tracks) == 0 {
			return nil, nil, ErrInvalid
		}
		updateDuration(result)
		return result, func() {}, nil
	}
	ctx, done, err := b.begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer done()
	args := append(baseArgs(), "-copyts")
	privateURL := ""
	if o.Silence {
		if o.SampleRate == 0 {
			o.SampleRate = 48000
		}
		if o.Channels == 0 {
			o.Channels = 2
		}
		layout := map[int]string{1: "mono", 2: "stereo", 3: "2.1", 4: "quad", 5: "5.0", 6: "5.1", 7: "6.1", 8: "7.1"}[o.Channels]
		args = append(args, "-f", "lavfi", "-i", fmt.Sprintf("anullsrc=r=%d:cl=%s:d=%s", o.SampleRate, layout, seconds(o.DurationMS)))
	} else {
		bridge, e := newBridge(ctx, sources, b.cfg.MaxDurationMS)
		if e != nil {
			return nil, nil, e
		}
		defer bridge.Close()
		privateURL = bridge.base
		for _, uri := range bridge.urls {
			args = append(args, inputArgs(uri)...)
		}
		if o.SampleRate == 0 {
			o.SampleRate = int(audio[0].SampleRate)
		}
		if o.Channels == 0 {
			o.Channels = int(audio[0].Channels)
		}
	}
	if o.SampleRate == 0 {
		o.SampleRate = 48000
	}
	if o.Channels == 0 {
		o.Channels = 2
	}
	if o.Bitrate == 0 {
		o.Bitrate = 128000
		if len(audio) > 0 && audio[0].Bitrate > 0 && audio[0].Bitrate <= 8_000_000 {
			o.Bitrate = int(audio[0].Bitrate)
		}
	}
	var graph strings.Builder
	var labels []string
	var outputOriginals []*media.Track
	if o.Silence {
		graph.WriteString("[0:a:0]anull[a0]")
		labels = []string{"a0"}
	} else {
		idx := 0
		for i, m := range sources {
			for j, t := range m.Tracks {
				if graph.Len() > 0 {
					graph.WriteByte(';')
				}
				fmt.Fprintf(&graph, "[%d:a:%d]anull", i, j)
				if n != d {
					fmt.Fprintf(&graph, ",atempo=%.2f", float64(n)/float64(d))
				}
				gain := 1.0
				if o.Gain != nil {
					gain = *o.Gain
				}
				if len(o.Gains) > 0 {
					gain *= o.Gains[sourceIndexes[i]]
				}
				if gain != 1 {
					fmt.Fprintf(&graph, ",volume=%s", strconv.FormatFloat(gain, 'g', -1, 64))
				}
				label := fmt.Sprintf("a%d", idx)
				fmt.Fprintf(&graph, "[%s]", label)
				labels = append(labels, label)
				outputOriginals = append(outputOriginals, t)
				idx++
			}
		}
	}
	if o.Mix && len(labels) > 1 {
		graph.WriteByte(';')
		for _, label := range labels {
			fmt.Fprintf(&graph, "[%s]", label)
		}
		fmt.Fprintf(&graph, "amix=inputs=%d:duration=longest:dropout_transition=2:normalize=1[mix]", len(labels))
		labels = []string{"mix"}
	}
	// libavcodec's legacy path expects signed 16-bit filter output. The native
	// AAC encoder only accepts float-planar, so explicitly quantize first and
	// then convert to fltp. libfdk consumes s16 directly when selected.
	for i, label := range labels {
		fmt.Fprintf(&graph, ";[%s]aformat=sample_fmts=s16", label)
		if b.cfg.AACEncoder == "aac" {
			graph.WriteString(",aformat=sample_fmts=fltp")
		}
		fmt.Fprintf(&graph, "[out%d]", i)
	}
	args = append(args, "-filter_complex", graph.String())
	for i := range labels {
		args = append(args, "-map", fmt.Sprintf("[out%d]", i))
	}
	args = append(args, "-vn", "-sn", "-c:a", b.cfg.AACEncoder, "-threads:a", "1", "-b:a", strconv.Itoa(o.Bitrate), "-ar", strconv.Itoa(o.SampleRate), "-ac", strconv.Itoa(o.Channels))
	if o.DurationMS > 0 {
		args = append(args, "-t", seconds(o.DurationMS))
	}
	dir, err := os.MkdirTemp(b.cfg.TempDir, "go-vod-transform-")
	if err != nil {
		return nil, nil, err
	}
	var file *os.File
	var once sync.Once
	clean := func() {
		once.Do(func() {
			if file != nil {
				_ = file.Close()
			}
			_ = os.RemoveAll(dir)
		})
	}
	cleanup = clean
	success := false
	defer func() {
		if !success {
			clean()
		}
	}()
	output := filepath.Join(dir, "audio.mp4")
	args = append(args, "-fs", strconv.FormatInt(b.cfg.MaxTempBytes, 10), "-movflags", "+faststart", "-f", "mp4", "-y", output)
	if err = b.run(ctx, args, nil, privateURL); err != nil {
		return nil, nil, err
	}
	file, err = os.Open(output)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if info.Size() >= b.cfg.MaxTempBytes {
		return nil, nil, ErrLimit
	}
	encoded, err := b.cfg.Parse(file, info.Size())
	if err != nil {
		return nil, nil, fmt.Errorf("parse transformed audio: %w", err)
	}
	var nextID uint32 = 1
	for _, t := range result.Tracks {
		if t.ID >= nextID {
			nextID = t.ID + 1
		}
	}
	for i, t := range encoded.Tracks {
		t.ID = nextID
		nextID++
		if i < len(outputOriginals) {
			original := outputOriginals[i]
			t.Language = original.Language
			t.Label = original.Label
			t.Default = original.Default
		}
		result.Tracks = append(result.Tracks, t)
	}
	if len(encoded.Tracks) == 0 {
		return nil, nil, fmt.Errorf("FFmpeg produced no audio tracks")
	}
	updateDuration(result)
	success = true
	return result, cleanup, nil
}

func updateDuration(m *media.Movie) {
	m.Timescale = 1000
	for _, t := range m.Tracks {
		d := media.Rescale(t.Duration, t.Timescale, 1000)
		if d > m.Duration {
			m.Duration = d
		}
	}
}
