package mp4

import (
	"context"
	"encoding/binary"
	"fmt"
	"go-vod/internal/media"
	"io"
	"math"
	"sort"
)

// Reader provides a seekable view over a generated header and the original
// source samples. It is safe for concurrent range requests when the source
// ReaderAt implementations are safe for concurrent reads.
type Reader struct {
	header []byte
	refs   []SampleRef
	ends   []int64
	size   int64
	tracks []progressiveTrack
}

// Progressive payload is track-major with one chunk per sample. The generated
// header's co64 is already a complete seek index; don't copy the source samples.
type progressiveTrack struct {
	track   *media.Track
	offsets []byte
	end     int64
}

func (t progressiveTrack) start(i int) int64 {
	return int64(binary.BigEndian.Uint64(t.offsets[i*8:]))
}

func NewReader(header []byte, refs []SampleRef) (*Reader, error) {
	r := &Reader{header: header, refs: refs, size: int64(len(header)), ends: make([]int64, len(refs))}
	for i, ref := range refs {
		if ref.Track == nil {
			return nil, fmt.Errorf("nil sample track")
		}
		n := int64(ref.Sample.Size)
		if ref.Sample.InlineData() != nil {
			n = int64(len(ref.Sample.InlineData()))
		}
		if n > math.MaxInt64-r.size {
			return nil, fmt.Errorf("MP4 length overflow")
		}
		r.size += n
		r.ends[i] = r.size
	}
	return r, nil
}

func ProgressiveReader(m *media.Movie) (*Reader, error) {
	return ProgressiveReaderContext(context.Background(), m)
}

// ProgressiveReaderContext stops preparing the seekable header on cancellation.
// Keep the movie's source tracks and sample slices immutable for its lifetime.
func ProgressiveReaderContext(ctx context.Context, m *media.Movie) (*Reader, error) {
	header, tracks, err := progressiveHeader(ctx, m)
	if err != nil {
		return nil, err
	}
	return &Reader{header: header, tracks: tracks, size: tracks[len(tracks)-1].end}, nil
}

func (r *Reader) Size() int64 { return r.size }

func (r *Reader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fmt.Errorf("negative MP4 offset")
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off >= r.size {
		return 0, io.EOF
	}
	read := 0
	if off < int64(len(r.header)) {
		n := copy(p, r.header[off:])
		read += n
		off += int64(n)
		p = p[n:]
	}
	if len(p) == 0 {
		return read, nil
	}
	var track, index int
	if len(r.tracks) > 0 {
		track = sort.Search(len(r.tracks), func(i int) bool { return r.tracks[i].end > off })
		if track < len(r.tracks) {
			t := r.tracks[track]
			index = sort.Search(len(t.track.Samples), func(i int) bool { return t.start(i) > off }) - 1
		}
	} else {
		index = sort.Search(len(r.ends), func(i int) bool { return r.ends[i] > off })
	}
	for len(p) > 0 && off < r.size {
		var ref SampleRef
		var start, end int64
		if len(r.tracks) > 0 {
			for track < len(r.tracks) && off >= r.tracks[track].end {
				track++
				index = 0
			}
			if track >= len(r.tracks) || index < 0 {
				return read, io.ErrUnexpectedEOF
			}
			t := r.tracks[track]
			start, end = t.start(index), t.end
			if index+1 < len(t.track.Samples) {
				end = t.start(index + 1)
			}
			ref = SampleRef{t.track, t.track.Samples[index]}
		} else {
			start = int64(len(r.header))
			if index > 0 {
				start = r.ends[index-1]
			}
			end = r.ends[index]
			ref = r.refs[index]
		}
		count := min(int64(len(p)), end-off)
		if count == 0 {
			index++
			continue
		}
		within := off - start
		var n int
		var err error
		if ref.Sample.InlineData() != nil {
			n = copy(p[:count], ref.Sample.InlineData()[within:within+count])
		} else {
			source := ref.Sample.Reader
			if source == nil {
				source = ref.Track.Reader
			}
			if source == nil {
				return read, fmt.Errorf("sample has no source reader")
			}
			n, err = source.ReadAt(p[:count], ref.Sample.Offset+within)
		}
		read += n
		off += int64(n)
		p = p[n:]
		if int64(n) != count {
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			return read, err
		}
		if err != nil && err != io.EOF {
			return read, err
		}
		index++
	}
	if len(p) > 0 {
		return read, io.EOF
	}
	return read, nil
}
