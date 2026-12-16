package handlers

import (
	"context"
	"io"
	"net/http"
	"time"

	"go-vod/internal/packager/mp4"
	"go-vod/internal/services"
)

type contextReaderAt struct {
	ctx context.Context
	r   io.ReaderAt
}

func (r contextReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.ReadAt(p, off)
}

type countedResponse struct {
	http.ResponseWriter
	n int64
}

func (w *countedResponse) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.n += int64(n)
	return n, err
}

// Progressive output streams selected source extents. HTTP Range never forces
// materialization of the complete movie, including files larger than 4 GiB.
func (s *Server) progressive(ctx context.Context, w http.ResponseWriter, r *http.Request, res *services.Result) error {
	m := res.Set.Sequences[0].Movie
	if len(res.Set.Sequences) > 1 {
		m = combine(res.Set)
	}
	reader, err := mp4.ProgressiveReaderContext(ctx, m)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	var modtime time.Time
	if res.Request.DirectURL != "" {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
	} else {
		modtime = s.mediaHeaders(w, res.Request, false, "video/mp4", reader.Size())
	}
	counter := &countedResponse{ResponseWriter: w}
	http.ServeContent(s.outputPool.wrap(counter), r, "clip.mp4", modtime, io.NewSectionReader(contextReaderAt{ctx, reader}, 0, reader.Size()))
	s.bytes.Add(uint64(counter.n))
	return nil
}
