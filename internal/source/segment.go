package source

import (
	"errors"
	"net/http"
	"os"
)

type mediaSpan struct {
	start int64
	data  []byte
}

func limitedRange(err error) bool {
	var upstream *HTTPError
	if errors.As(err, &upstream) {
		switch upstream.Status {
		case http.StatusRequestedRangeNotSatisfiable, http.StatusRequestEntityTooLarge, http.StatusTooManyRequests:
			return true
		}
	}
	return false
}

// Prefetch reads only the contiguous byte range needed by a single segment.
// Sparse tracks and spans above the per-reader budget use ordinary blocks.
func (r *Remote) Prefetch(start, length int64) error {
	if start < 0 || length <= 0 || length > MaxHTTPBufferSize || start > r.size-length || r.blockSize < 256<<10 || !r.Cacheable() {
		return nil
	}
	if start < r.prefix {
		length -= r.prefix - start
		start = r.prefix
		if length <= 0 {
			return nil
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.blocks == nil {
		return os.ErrClosed
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if b := r.blocks[start-(start-r.prefix)%r.blockSize]; len(b) > 0 && (start-r.prefix)%r.blockSize+length <= int64(len(b)) {
		return nil
	}
	data, err := r.fetch(r.ctx, start, start+length-1, nil)
	if err != nil {
		if limitedRange(err) && r.ctx.Err() == nil {
			return nil
		}
		return err
	}
	r.span.Store(&mediaSpan{start: start, data: data})
	return nil
}
