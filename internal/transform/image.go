package transform

import (
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"strconv"
	"strings"

	"go-vod/internal/media"
)

type ThumbOptions struct {
	GOPLookAheadMS, GOPLookBehindMS int64
	GOPWindowSet                    bool
	OffsetMS                        int64
	Width, Height                   int
	Accurate                        bool
}
type SpriteOptions struct {
	Page, Columns, Rows, Width, Height int
	IntervalMS                         int64
	ImagePattern                       string
}

func dimensions(t *media.Track, w, h int, even bool) (int, int, error) {
	if w < 0 || h < 0 || w > 16384 || h > 16384 || t.Width == 0 || t.Height == 0 {
		return 0, 0, fmt.Errorf("%w: image dimensions", ErrInvalid)
	}
	if w == 0 && h == 0 {
		w, h = int(t.Width), int(t.Height)
	} else if w == 0 {
		w = int(int64(h) * int64(t.Width) / int64(t.Height))
	} else if h == 0 {
		h = int(int64(w) * int64(t.Height) / int64(t.Width))
	}
	if even {
		w = (w + 1) &^ 1
		h = (h + 1) &^ 1
	}
	if w == 0 || h == 0 {
		return 0, 0, fmt.Errorf("%w: zero dimension", ErrInvalid)
	}
	return w, h, nil
}

// Thumbnail sizing follows the fork's decoded display-aspect fix, including
// nearest rounding. Explicit width+height continue to request an exact size.
func thumbnailDimensions(t *media.Track, w, h int) (int, int, error) {
	if w < 0 || h < 0 || w > 16384 || h > 16384 || t.Width == 0 || t.Height == 0 {
		return 0, 0, ErrInvalid
	}
	num, den := t.PixelAspectRatioNum, t.PixelAspectRatioDen
	if num == 0 || den == 0 {
		num, den = 1, 1
	}
	displayW := float64(t.Width) * float64(num) / float64(den)
	displayH := float64(t.Height)
	switch {
	case w == 0 && h == 0:
		w = int(math.Round(displayW))
		h = int(t.Height)
	case w == 0:
		w = int(math.Round(float64(h) * displayW / displayH))
	case h == 0:
		h = int(math.Round(float64(w) * displayH / displayW))
	}
	if w < 1 || h < 1 || w > 16384 || h > 16384 {
		return 0, 0, ErrInvalid
	}
	return w, h, nil
}

func nearestSample(t *media.Track, offset int64, accurate bool) (media.Sample, error) {
	if offset < 0 || offset > math.MaxInt64/int64(t.Timescale) {
		return media.Sample{}, ErrInvalid
	}
	target := media.Rescale(offset, 1000, t.Timescale) + t.Samples[0].PTS - t.Samples[0].DTS
	var selected media.Sample
	best := int64(math.MaxInt64)
	haveKey := false
	found := false
	for _, s := range t.Samples {
		if s.Keyframe {
			haveKey = true
		}
		if !s.Keyframe && (!accurate || !haveKey) {
			continue
		}
		diff := s.PTS - target
		if diff < 0 {
			diff = -diff
		}
		if diff <= best {
			selected = s
			best = diff
			found = true
		}
	}
	if !found {
		return media.Sample{}, ErrNotFound
	}
	return selected, nil
}

func precedingKeyMS(t *media.Track, pts int64) int64 {
	var best int64
	for _, s := range t.Samples {
		if s.Keyframe && s.PTS <= pts {
			ms := media.Rescale(s.DTS, t.Timescale, 1000)
			if ms > best {
				best = ms
			}
		}
	}
	return best
}

func (b *Backend) Thumbnail(ctx context.Context, m *media.Movie, o ThumbOptions) ([]byte, error) {
	t, err := firstTrack(m, "video")
	if err != nil {
		return nil, err
	}
	w, h, err := thumbnailDimensions(t, o.Width, o.Height)
	if err != nil {
		return nil, err
	}
	if int64(w)*int64(h) > b.cfg.MaxPixels {
		return nil, ErrLimit
	}
	ahead, behind := o.GOPLookAheadMS, o.GOPLookBehindMS
	if !o.GOPWindowSet {
		ahead, behind = 1000, 10000
	}
	window, err := thumbnailWindow(t, o.OffsetMS, ahead, behind)
	if err != nil {
		return nil, err
	}
	s, err := nearestSample(window, o.OffsetMS, o.Accurate)
	if err != nil {
		return nil, err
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
	args := append(baseArgs(), "-copyts", "-ss", seconds(precedingKeyMS(t, s.PTS)))
	args = append(args, inputArgs(bridge.urls[0])...)
	// C chooses the closest frame (closest keyframe in non-accurate mode),
	// with a later frame winning ties. Decode from its preceding random access.
	threshold := float64(s.PTS+bridgeOffset(t))/float64(t.Timescale) - 0.25/float64(t.Timescale)
	filter := fmt.Sprintf("select=gte(t\\,%s),scale=%d:%d:flags=bicubic", strconv.FormatFloat(threshold, 'f', 12, 64), w, h)
	args = append(args, "-map", "0:v:0", "-an", "-vf", filter, "-frames:v", "1", "-c:v", "mjpeg", "-threads:v", "1", "-q:v", "2", "-f", "image2pipe", "pipe:1")
	var out limitBuffer
	out.max = b.cfg.MaxOutputBytes
	if err = b.run(ctx, args, &out, bridge.base); err != nil {
		return nil, err
	}
	if out.Len() == 0 {
		return nil, ErrNotFound
	}
	return out.Bytes(), nil
}

func spriteOptions(t *media.Track, o SpriteOptions) (SpriteOptions, int64, error) {
	if o.Columns == 0 {
		o.Columns = 6
	}
	if o.Rows == 0 {
		o.Rows = 6
	}
	if o.IntervalMS == 0 {
		o.IntervalMS = 1000
	}
	if o.Page == 0 {
		o.Page = 1
	}
	if o.Width == 0 && o.Height == 0 {
		o.Height = 160
	}
	if o.ImagePattern == "" {
		o.ImagePattern = "sprite-%d.jpg"
	}
	if o.Columns < 1 || o.Columns > 64 || o.Rows < 1 || o.Rows > 64 || o.Page < 1 || o.IntervalMS < 1 || o.IntervalMS > 24*60*60*1000 || strings.ContainsAny(o.ImagePattern, "\r\n") || strings.Count(o.ImagePattern, "%d") != 1 || strings.Contains(strings.Replace(o.ImagePattern, "%d", "", 1), "%") {
		return o, 0, ErrInvalid
	}
	var err error
	o.Width, o.Height, err = dimensions(t, o.Width, o.Height, true)
	if err != nil {
		return o, 0, err
	}
	duration := trackDurationMS(t)
	if duration <= 0 {
		return o, 0, ErrNotFound
	}
	return o, duration, nil
}

func SpriteVTT(m *media.Movie, o SpriteOptions) ([]byte, error) {
	t, err := firstTrack(m, "video")
	if err != nil {
		return nil, err
	}
	o, duration, err := spriteOptions(t, o)
	if err != nil {
		return nil, err
	}
	count := (duration + o.IntervalMS - 1) / o.IntervalMS
	if count > 1_000_000 {
		return nil, ErrLimit
	}
	var out strings.Builder
	out.WriteString("WEBVTT\n\n")
	per := int64(o.Columns * o.Rows)
	for i := int64(0); i < count; i++ {
		start := i * o.IntervalMS
		end := start + o.IntervalMS
		if end > duration {
			end = duration
		}
		fmt.Fprintf(&out, "%s --> %s\n%s#xywh=%d,%d,%d,%d\n\n", vttTime(start), vttTime(end), fmt.Sprintf(o.ImagePattern, i/per+1), int(i%per)%o.Columns*o.Width, int(i%per)/o.Columns*o.Height, o.Width, o.Height)
		if out.Len() > 64<<20 {
			return nil, ErrLimit
		}
	}
	return []byte(out.String()), nil
}

func vttTime(ms int64) string {
	return fmt.Sprintf("%02d:%02d:%02d.%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
}

func (b *Backend) Sprite(ctx context.Context, m *media.Movie, o SpriteOptions) ([]byte, error) {
	t, err := firstTrack(m, "video")
	if err != nil {
		return nil, err
	}
	o, duration, err := spriteOptions(t, o)
	if err != nil {
		return nil, err
	}
	per := int64(o.Columns * o.Rows)
	count := (duration + o.IntervalMS - 1) / o.IntervalMS
	if int64(o.Page-1) > count/per {
		return nil, ErrNotFound
	}
	startTile := int64(o.Page-1) * per
	if startTile >= count {
		return nil, ErrNotFound
	}
	tiles := min(per, count-startTile)
	w, h := o.Columns*o.Width, int((tiles+int64(o.Columns)-1)/int64(o.Columns))*o.Height
	if w > 65535 || h > 65535 || int64(w)*int64(h) > b.cfg.MaxPixels {
		return nil, ErrLimit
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
	startMS := startTile * o.IntervalMS
	shift := bridgeOffset(t)
	endMS := min(duration, (startTile+tiles)*o.IntervalMS) + media.Rescale(shift, t.Timescale, 1000)
	args := append(baseArgs(), "-copyts", "-ss", seconds(precedingKeyMS(t, media.Rescale(startMS, 1000, t.Timescale))))
	args = append(args, inputArgs(bridge.urls[0])...)
	args = append(args, "-filter_complex", fmt.Sprintf("[0:v:0]scale=%d:%d:flags=bicubic,format=rgb24,split[pixels][timing]", o.Width, o.Height))
	for _, spec := range []struct{ label, format, out string }{{"[pixels]", "rawvideo", "pipe:1"}, {"[timing]", "framehash", "pipe:2"}} {
		args = append(args, "-map", spec.label, "-an", "-to", seconds(endMS), "-fps_mode", "passthrough", "-enc_time_base", "1:"+strconv.FormatUint(uint64(t.Timescale), 10), "-c:v", "rawvideo", "-threads:v", "1", "-pix_fmt", "rgb24", "-f", spec.format, spec.out)
	}
	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 3; i < len(canvas.Pix); i += 4 {
		canvas.Pix[i] = 255
	}
	next := int64(0)
	var last []byte
	place := func(data []byte, idx int64) {
		x0 := int(idx) % o.Columns * o.Width
		y0 := int(idx) / o.Columns * o.Height
		for y := 0; y < o.Height; y++ {
			dst := (y0+y)*canvas.Stride + x0*4
			src := y * o.Width * 3
			for x := 0; x < o.Width; x++ {
				copy(canvas.Pix[dst:dst+3], data[src:src+3])
				dst += 4
				src += 3
			}
		}
	}
	err = b.frames(ctx, args, int64(o.Width*o.Height*3), func(f decodedFrame, data []byte) error {
		if len(data) != o.Width*o.Height*3 {
			return fmt.Errorf("invalid decoded image size")
		}
		last = append(last[:0], data...)
		for next < tiles && float64(f.PTS)*float64(f.TimeNum)*1000/float64(f.TimeDen)-float64(shift)*1000/float64(t.Timescale) >= float64(startMS+next*o.IntervalMS) {
			place(data, next)
			next++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if last == nil {
		return nil, ErrNotFound
	}
	for next < tiles {
		place(last, next)
		next++
	}
	var out limitBuffer
	out.max = b.cfg.MaxOutputBytes
	if err = jpeg.Encode(&out, canvas, &jpeg.Options{Quality: 90}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
