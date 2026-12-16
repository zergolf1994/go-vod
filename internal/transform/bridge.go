package transform

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"sync"
	"time"

	"go-vod/internal/media"
	"go-vod/internal/packager/mp4"
)

// virtualMP4 is a seekable view of generated MP4 headers and original sample
// ranges. It never stages or loads the complete source file into memory/disk.
type virtualMP4 struct {
	ctx   context.Context
	spans []sourceSpan
	size  int64
}
type sourceSpan struct {
	start, end int64
	data       []byte
	reader     io.ReaderAt
	offset     int64
}

func bridgeOffset(t *media.Track) int64 {
	var offset int64
	for _, s := range t.Samples {
		if s.DTS < 0 && -s.DTS > offset {
			offset = -s.DTS
		}
	}
	return offset
}

// tfdt is unsigned. Move preroll before presentation zero into a positive
// bridge timeline, keeping those keyframes available to the decoder. Image
// and analysis consumers compensate this offset in their timestamp selection.
func bridgeMovie(m *media.Movie) *media.Movie {
	copyMovie := *m
	copyMovie.Tracks = make([]*media.Track, len(m.Tracks))
	var shiftNS int64
	for _, t := range m.Tracks {
		off := bridgeOffset(t)
		if off > 0 {
			ns := media.Rescale(off, t.Timescale, 1_000_000_000)
			if ns > shiftNS {
				shiftNS = ns
			}
		}
	}
	for i, t := range m.Tracks {
		if shiftNS == 0 {
			copyMovie.Tracks[i] = t
			continue
		}
		shift := media.Rescale(shiftNS, 1_000_000_000, t.Timescale)
		if shift < bridgeOffset(t) {
			shift = bridgeOffset(t)
		}
		cp := *t
		cp.DecodeTimeShift = 0 // samples below are physically moved past preroll
		cp.Samples = append([]media.Sample(nil), t.Samples...)
		for j := range cp.Samples {
			cp.Samples[j].DTS += shift
			cp.Samples[j].PTS += shift
		}
		cp.Duration += shift
		copyMovie.Tracks[i] = &cp
	}
	return &copyMovie
}

func (v *virtualMP4) appendBytes(b []byte) {
	if len(b) > 0 {
		v.spans = append(v.spans, sourceSpan{start: v.size, end: v.size + int64(len(b)), data: b})
		v.size += int64(len(b))
	}
}
func (v *virtualMP4) appendSample(ref mp4.SampleRef) error {
	s := ref.Sample
	if s.Size == 0 {
		return nil
	}
	if v.size > math.MaxInt64-int64(s.Size) {
		return ErrLimit
	}
	if s.InlineData() != nil {
		if len(s.InlineData()) != int(s.Size) {
			return fmt.Errorf("%w: sample data size mismatch", ErrInvalid)
		}
		v.appendBytes(s.InlineData())
		return nil
	}
	r := s.Reader
	if r == nil {
		r = ref.Track.Reader
	}
	if r == nil || s.Offset < 0 {
		return fmt.Errorf("%w: missing sample source", ErrInvalid)
	}
	if len(v.spans) > 0 {
		p := &v.spans[len(v.spans)-1]
		if p.data == nil && p.reader != nil && reflect.TypeOf(r).Comparable() && p.reader == r && p.offset+(p.end-p.start) == s.Offset {
			p.end += int64(s.Size)
			v.size += int64(s.Size)
			return nil
		}
	}
	v.spans = append(v.spans, sourceSpan{start: v.size, end: v.size + int64(s.Size), reader: r, offset: s.Offset})
	v.size += int64(s.Size)
	return nil
}

func newVirtualMP4(ctx context.Context, m *media.Movie, maxDuration int64) (*virtualMP4, error) {
	if m == nil || len(m.Tracks) == 0 {
		return nil, fmt.Errorf("%w: empty movie", ErrInvalid)
	}
	for _, t := range m.Tracks {
		if t == nil || t.Timescale == 0 {
			return nil, ErrInvalid
		}
		limit := media.Rescale(maxDuration+60000, 1000, t.Timescale)
		for _, s := range t.Samples {
			if s.DTS < -limit || s.DTS > limit || s.PTS < -limit || s.PTS > limit {
				return nil, ErrLimit
			}
		}
	}
	m = bridgeMovie(m)
	var duration int64
	for _, t := range m.Tracks {
		if t == nil || t.Timescale == 0 {
			return nil, fmt.Errorf("%w: invalid track", ErrInvalid)
		}
		for _, s := range t.Samples {
			end := media.Rescale(s.DTS+int64(s.Duration), t.Timescale, 1000) + 1
			if end > duration {
				duration = end
			}
		}
	}
	if duration <= 0 {
		return nil, ErrNotFound
	}
	if duration > maxDuration+60001 {
		return nil, ErrLimit
	}
	v := &virtualMP4{ctx: ctx}
	init, err := mp4.Init(m)
	if err != nil {
		return nil, err
	}
	v.appendBytes(init)
	// Limit each fragment to one minute. Binary sample slicing avoids repeatedly
	// walking millions of samples when producing a long movie's logical index.
	for start, index := int64(0), 1; start < duration; start, index = start+60000, index+1 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		seg := media.Segment{Index: index, StartMS: start, EndMS: start + 60000}
		part := &media.Movie{Timescale: m.Timescale, Duration: m.Duration}
		for _, t := range m.Tracks {
			lo := sort.Search(len(t.Samples), func(i int) bool { return media.Rescale(t.Samples[i].DTS, t.Timescale, 1000) >= seg.StartMS })
			hi := sort.Search(len(t.Samples), func(i int) bool { return media.Rescale(t.Samples[i].DTS, t.Timescale, 1000) >= seg.EndMS })
			if hi > lo {
				cp := *t
				cp.Samples = t.Samples[lo:hi]
				part.Tracks = append(part.Tracks, &cp)
			}
		}
		if len(part.Tracks) == 0 {
			continue
		}
		header, refs, err := mp4.FragmentLayout(part, seg)
		if err != nil {
			return nil, err
		}
		v.appendBytes(header)
		for _, ref := range refs {
			if err := v.appendSample(ref); err != nil {
				return nil, err
			}
		}
		if len(v.spans) > 5_000_000 {
			return nil, ErrLimit
		}
	}
	return v, nil
}

func (v *virtualMP4) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fmt.Errorf("negative offset")
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off >= v.size {
		return 0, io.EOF
	}
	n := 0
	i := sort.Search(len(v.spans), func(i int) bool { return v.spans[i].end > off })
	for len(p) > 0 && i < len(v.spans) {
		if err := v.ctx.Err(); err != nil {
			return n, err
		}
		s := v.spans[i]
		count := int64(len(p))
		if count > s.end-off {
			count = s.end - off
		}
		var k int
		var err error
		if s.data != nil {
			k = copy(p[:count], s.data[off-s.start:off-s.start+count])
		} else {
			k, err = s.reader.ReadAt(p[:count], s.offset+off-s.start)
		}
		n += k
		off += int64(k)
		p = p[k:]
		if int64(k) != count {
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			return n, err
		}
		if err != nil && err != io.EOF {
			return n, err
		}
		i++
	}
	if len(p) > 0 {
		return n, io.EOF
	}
	return n, nil
}

type sourceBridge struct {
	base     string
	urls     []string
	server   *http.Server
	listener net.Listener
	once     sync.Once
	done     chan struct{}
}

func newBridge(ctx context.Context, movies []*media.Movie, maxDuration int64) (*sourceBridge, error) {
	sources := make([]*virtualMP4, len(movies))
	for i, m := range movies {
		v, err := newVirtualMP4(ctx, m, maxDuration)
		if err != nil {
			return nil, err
		}
		sources[i] = v
	}
	var token [24]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	prefix := "/" + hex.EncodeToString(token[:]) + "/"
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	b := &sourceBridge{listener: ln, done: make(chan struct{})}
	b.base = "http://" + ln.Addr().String() + prefix
	for i := range movies {
		b.urls = append(b.urls, b.base+strconv.Itoa(i)+".mp4")
	}
	mux := http.NewServeMux()
	for i, v := range sources {
		mux.HandleFunc(prefix+strconv.Itoa(i)+".mp4", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.RawQuery != "" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Cache-Control", "no-store")
			http.ServeContent(w, r, "source.mp4", time.Time{}, io.NewSectionReader(v, 0, v.size))
		})
	}
	b.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 16 << 10}
	go func() { defer close(b.done); _ = b.server.Serve(ln) }()
	go func() {
		select {
		case <-ctx.Done():
			b.Close()
		case <-b.done:
		}
	}()
	return b, nil
}

func (b *sourceBridge) Close() { b.once.Do(func() { _ = b.server.Close() }); <-b.done }
