package transform

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"

	"go-vod/internal/media"
)

type VolumeOptions struct{ IntervalMS, ClipStartMS int64 }

type volumeReducer struct {
	interval, clipStart, flushPTS int64
	initialized                   bool
	squares                       float64
	samples                       int64
	out                           *limitBuffer
}

func (v *volumeReducer) frame(pts int64, data []byte) error {
	if len(data)%4 != 0 {
		return fmt.Errorf("invalid float PCM packet")
	}
	var squares float64
	for i := 0; i < len(data); i += 4 {
		sample := float64(math.Float32frombits(binary.LittleEndian.Uint32(data[i:])))
		if math.IsInf(sample, 0) || math.IsNaN(sample) {
			return fmt.Errorf("invalid decoded audio sample")
		}
		squares += sample * sample
	}
	pts += v.clipStart
	// Legacy C assigns each entire decoded frame according to its start PTS.
	// The row uses the triggering next frame's PTS, omits silent windows, and
	// intentionally does not flush the final incomplete interval at EOF.
	if v.initialized && pts < v.flushPTS {
		v.squares += squares
		v.samples += int64(len(data) / 4)
		return nil
	}
	if v.samples > 0 && v.squares > 0 {
		level := int64(math.Log10(v.squares/float64(v.samples)) * 1000) // C truncates toward zero.
		sign := ""
		if level < 0 {
			sign = "-"
			level = -level
		}
		if _, err := fmt.Fprintf(v.out, "%d,%s%d.%02d\n", pts, sign, level/100, level%100); err != nil {
			return err
		}
	}
	if !v.initialized {
		v.flushPTS = pts + v.interval
		v.initialized = true
	} else {
		v.flushPTS += v.interval
		if v.flushPTS < pts {
			v.flushPTS = pts + v.interval
		}
	}
	v.squares = squares
	v.samples = int64(len(data) / 4)
	return nil
}

func (b *Backend) VolumeMap(ctx context.Context, m *media.Movie, o VolumeOptions) ([]byte, error) {
	if o.IntervalMS == 0 {
		o.IntervalMS = 1000
	}
	if o.IntervalMS < 1 || o.IntervalMS > b.cfg.MaxDurationMS {
		return nil, ErrInvalid
	}
	t, err := firstTrack(m, "audio")
	if err != nil {
		return nil, err
	}
	if t.Codec != "mp4a" {
		return nil, fmt.Errorf("volume map supports AAC source audio")
	}
	// nginx-vod clamps negative edit-list offsets before decoding analysis
	// audio; retain its AAC priming packet and unshifted source timestamps.
	if len(t.SourcePreroll) > 0 && t.EditShift > 0 {
		copyTrack := *t
		copyTrack.Samples = append([]media.Sample(nil), t.SourcePreroll...)
		for _, s := range t.Samples {
			s.DTS += t.EditShift
			s.PTS += t.EditShift
			copyTrack.Samples = append(copyTrack.Samples, s)
		}
		copyTrack.Duration += t.EditShift
		copyTrack.DecodeTimeShift = 0
		t = &copyTrack
	}
	ctx, done, err := b.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	bridge, err := newBridge(ctx, []*media.Movie{trackMovie(t)}, b.cfg.MaxDurationMS)
	if err != nil {
		return nil, err
	}
	defer bridge.Close()
	args := append(baseArgs(), "-copyts")
	args = append(args, inputArgs(bridge.urls[0])...)
	args = append(args, "-filter_complex", "[0:a:0]aformat=sample_fmts=flt,asplit[pcm][timing]")
	for _, spec := range []struct{ label, format, out string }{{"[pcm]", "f32le", "pipe:1"}, {"[timing]", "framehash", "pipe:2"}} {
		args = append(args, "-map", spec.label, "-vn", "-c:a", "pcm_f32le", "-f", spec.format, spec.out)
	}
	var out limitBuffer
	out.max = b.cfg.MaxOutputBytes
	_, _ = out.Write([]byte("pts,rms_level\n"))
	reducer := volumeReducer{interval: o.IntervalMS, clipStart: o.ClipStartMS, out: &out}
	shiftMS := media.Rescale(bridgeOffset(t), t.Timescale, 1000)
	err = b.frames(ctx, args, 8<<20, func(f decodedFrame, data []byte) error {
		value := f.PTS * f.TimeNum * 1000
		pts := int64(0)
		if value >= 0 {
			pts = (value + f.TimeDen/2) / f.TimeDen
		} else {
			pts = -((-value + f.TimeDen/2) / f.TimeDen)
		}
		pts -= shiftMS
		return reducer.frame(pts, data)
	})
	if err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
