package services

import (
	"go-vod/internal/mapping"
	"strings"
)

// Only reuse version probes for static HLS sources.
func (e *Engine) staticPlayback(req mapping.Request) bool {
	c := e.Config
	return req.Protocol == "hls" && req.DirectURL == "" && len(req.Sources) == 1 && req.Speed == 1 &&
		(c.Mode == "local" || (c.Mode == "mapped" && !strings.Contains(c.MappingURL, "://") && c.Mapping.URL == "" &&
			c.SourceMappingURL == "" && c.DynamicMappingURL == "" && c.Mapping.ApplyDynamicMapping == "")) &&
		c.RedirectSegmentsURL == "" && c.DRMURL == ""
}
