package handlers

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"go-vod/internal/mapping"
)

// MSS quality-level fragments use a timestamp instead of a segment number.
func isMediaSegment(req mapping.Request) bool {
	return req.Segment > 0 || (req.Protocol == "mss" && strings.HasPrefix(req.File, "QualityLevels("))
}

// These are the C requests with REQUEST_FLAG_TIME_DEPENDENT_ON_LIVE.
func liveTimeDependent(req mapping.Request) bool {
	switch req.Protocol {
	case "hls":
		return req.Base == "index"
	case "dash":
		return req.Base == "manifest"
	case "hds":
		return req.Base == "bootstrap" || strings.HasSuffix(req.File, ".abst")
	case "mss":
		return strings.EqualFold(req.Base, "manifest") || strings.HasSuffix(req.File, ".ismc")
	}
	return false
}

// mediaHeaders overrides the caller's normal cache policy only for configured
// request classes. The returned modification time also drives ServeContent's
// conditional GET and byte-range handling.
func (s *Server) mediaHeaders(w http.ResponseWriter, req mapping.Request, live bool, mime string, size int64) time.Time {
	h := s.Engine.Config.ResponseHeaders
	if h.Expires == nil && h.ExpiresLive == nil && h.ExpiresLiveTimeDependent == nil && h.LastModified == "" {
		return time.Time{}
	}

	now := time.Now().UTC().Truncate(time.Second)
	expires := h.Expires
	var modified time.Time
	if !live || isMediaSegment(req) || req.Protocol == "thumb" || req.Protocol == "mp4" {
		modified = h.ModifiedTime(mime)
	} else {
		modified = now
		expires = h.ExpiresLive
		if liveTimeDependent(req) {
			expires = h.ExpiresLiveTimeDependent
		}
	}

	if expires != nil {
		w.Header().Set("Cache-Control", fmt.Sprintf("max-age=%d", *expires))
		w.Header().Set("Expires", now.Add(time.Duration(*expires)*time.Second).Format(http.TimeFormat))
	}
	if !modified.IsZero() {
		modified = modified.UTC()
		w.Header().Set("Last-Modified", modified.Format(http.TimeFormat))
		w.Header().Set("ETag", fmt.Sprintf(`"%x-%x"`, modified.Unix(), size))
	}
	return modified
}
