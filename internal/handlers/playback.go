package handlers

import (
	"context"
	"errors"
	"go-vod/internal/mapping"
	"go-vod/internal/media"
	"go-vod/internal/services"
	"go-vod/internal/source"
	"net/http"
	"strings"
	"time"
)

func (s *Server) response(ctx context.Context, r *http.Request, req mapping.Request, res *services.Result) (services.Response, bool, error) {
	// Only reuse non-segment responses. The HTTP policy for CDNs is independent.
	memory, ttl := s.responseCache(res)
	useMemory := res.Cacheable && ttl > 0 && !isMediaSegment(req) && req.Base != "init" && !strings.HasSuffix(req.File, ".key")
	var key string
	if useMemory {
		key = res.Identity
		if req.DirectURL == "" || req.Protocol == "dash" {
			key += "|" + r.URL.EscapedPath() + "|" + r.Host
		}
		if v, hit := memory.Get(key); hit {
			return v, true, nil
		}
	}
	var measured time.Time
	if s.perf != nil {
		measured = time.Now()
	}
	v, err := s.render(ctx, r, req, res)
	if s.perf != nil {
		s.perf.render.observe(measured)
	}
	if err != nil {
		return services.Response{}, false, err
	}
	v = s.rewriteResponse(req, v)
	if req.Friendly && strings.Contains(v.ContentType, "mpegurl") {
		v.Body = friendlyPlaylist(v.Body)
	}
	if int64(len(v.Body)) > s.Engine.Config.MaxResponseBytes {
		return services.Response{}, false, errors.New("response exceeds configured limit")
	}
	if err = ctx.Err(); err != nil {
		return services.Response{}, false, err
	}
	if useMemory {
		memory.Put(key, v, int64(256+len(key)+len(v.ContentType)+cap(v.Body)), ttl)
	}
	return v, false, nil
}

// Coalesce source reads for the current request only.
type segmentSpan struct{ start, end, bytes int64 }

func addSpan(spans map[*source.Remote]segmentSpan, t *media.Track, v media.Sample) {
	if v.InlineData() != nil || v.Size == 0 {
		return
	}
	rd := v.Reader
	if rd == nil {
		rd = t.Reader
	}
	remote, ok := rd.(*source.Remote)
	if !ok || v.Offset < 0 || v.Offset > remote.Size()-int64(v.Size) {
		return
	}
	s := spans[remote]
	if s.bytes == 0 || s.start > v.Offset {
		s.start = v.Offset
	}
	s.end = max(s.end, v.Offset+int64(v.Size))
	s.bytes += int64(v.Size)
	spans[remote] = s
}
