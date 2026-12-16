package handlers

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"

	"go-vod/internal/config"
	"go-vod/internal/mapping"
	"go-vod/internal/media"
	"go-vod/internal/services"
)

// Resolve the segment before notifying or redirecting. Never send bearer
// tokens used by the direct-source flow to a downstream server.
func (s *Server) redirectSegment(ctx context.Context, w http.ResponseWriter, r *http.Request, req mapping.Request, res *services.Result) bool {
	template := s.Engine.Config.RedirectSegmentsURL
	if template == "" || req.DirectURL != "" || res.Request.DirectURL != "" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return false
	}
	seq, seg, ok := s.redirectTarget(req, res)
	if !ok {
		return false
	}
	values := redirectValues(req, res, seq, seg.Index)
	if strings.Contains(template, "$vod_dynamic_mapping") || strings.Contains(template, "${vod_dynamic_mapping}") {
		compact, err := mapping.EncodeDynamicMapping(res.ResolvedDynamic)
		if err != nil {
			s.fail(w, r, fmt.Errorf("%w: %v", services.ErrBadMapping, err))
			return true
		}
		values["vod_dynamic_mapping"] = compact
	}
	target, err := config.ExpandRedirectURL(template, r.URL, values)
	if err != nil {
		s.fail(w, r, fmt.Errorf("%w: %v", services.ErrBadRequest, err))
		return true
	}
	if r.Method == http.MethodGet {
		if err := s.Engine.Notify(ctx, res, seg); err != nil {
			s.Log.Warn("notification failed before redirect")
		}
	}
	if err := ctx.Err(); err != nil {
		s.fail(w, r, err)
		return true
	}
	w.Header().Set("Location", target)
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusFound)
	return true
}

func (s *Server) redirectTarget(req mapping.Request, res *services.Result) (int, media.Segment, bool) {
	var empty media.Segment
	if req.Protocol == "mss" && strings.HasPrefix(req.File, "QualityLevels(") {
		seq, _, seg, err := mssTarget(req, res)
		return seq, seg, err == nil
	}
	if req.Segment < 1 || len(res.Segments) == 0 {
		return 0, empty, false
	}
	switch req.Protocol + "/" + req.Base + path.Ext(req.File) {
	case "hls/seg.ts", "hls/seg.m4s", "hls/seg.vtt",
		"dash/fragment.m4s", "dash/fragment.webm", "dash/fragment.vtt", "dash/seg.m4s", "dash/seg.webm",
		"mss/seg.mp4", "mss/seg.m4s", "hds/frag":
	case "hls/iframe.m4s":
		if !s.Engine.Config.IFrames {
			return 0, empty, false
		}
		// I-frame URIs count keyframes independently from media segments.
		for i, seq := range res.Set.Sequences {
			for _, track := range seq.Movie.Tracks {
				if track.Type != "video" {
					continue
				}
				index := 0
				for _, sample := range track.Samples {
					if !sample.Keyframe {
						continue
					}
					index++
					if index == req.Segment {
						start := media.Rescale(sample.DTS, track.Timescale, 1000)
						end := media.Rescale(sample.DTS+int64(sample.Duration), track.Timescale, 1000) + 1
						return i, media.Segment{Index: index, StartMS: start, EndMS: end}, true
					}
				}
			}
		}
		return 0, empty, false
	default:
		return 0, empty, false
	}
	for _, seg := range res.Segments[0] {
		if seg.Index == req.Segment {
			return 0, seg, true
		}
	}
	return 0, empty, false
}

func redirectValues(req mapping.Request, res *services.Result, seq int, index int) map[string]string {
	sequence := res.Set.Sequences[seq]
	ordinal := sequence.Index
	if ordinal == 0 {
		ordinal = seq + 1
	}
	source := res.DRMContexts[ordinal].Source
	if source == "" {
		source = req.Source
	}
	id := res.DRMContexts[ordinal].SequenceID
	if id == "" {
		id = sequence.ID
	}
	if id == "" {
		id = source
	}
	setID := res.DRMContexts[ordinal].SetID
	if setID == "" && res.Mapping != nil {
		setID = res.Mapping.ID
	}
	return map[string]string{
		"vod_suburi":         source,
		"vod_sequence_id":    id,
		"vod_sequence_index": strconv.Itoa(ordinal),
		"vod_set_id":         setID,
		"vod_request_params": redirectRequestParams(req, index),
	}
}

func redirectRequestParams(req mapping.Request, index int) string {
	var b strings.Builder
	b.WriteString(strconv.Itoa(index))
	writeTracks := func(selection mapping.Selection) {
		if !selection.Explicit {
			b.WriteString("-v1-a1")
			return
		}
		for _, n := range selection.Video {
			fmt.Fprintf(&b, "-v%d", n)
		}
		for _, n := range selection.Audio {
			fmt.Fprintf(&b, "-a%d", n)
		}
	}
	files := slices.Clone(req.Files)
	slices.Sort(files)
	for _, n := range slices.Compact(files) {
		fmt.Fprintf(&b, "-f%d", n)
		if len(req.FileSelections) > 0 {
			writeTracks(req.FileSelections[n])
		}
	}
	if len(req.FileSelections) == 0 {
		writeTracks(req.Selection)
	}
	return b.String()
}
