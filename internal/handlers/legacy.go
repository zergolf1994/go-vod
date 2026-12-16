package handlers

import (
	"context"
	"fmt"
	"go-vod/internal/drm"
	"go-vod/internal/mapping"
	"go-vod/internal/media"
	"go-vod/internal/packager"
	"go-vod/internal/packager/hds"
	"go-vod/internal/packager/mss"
	"go-vod/internal/services"
	"go-vod/internal/subtitles"
	"os"
	"regexp"
	"strconv"
	"strings"
)

var hdsRE = regexp.MustCompile(`^frag(?:-f(\d+))?(?:-v(\d+))?(?:-a(\d+))?-Seg(\d+)-Frag(\d+)$`)
var mssRE = regexp.MustCompile(`^QualityLevels\((\d+)\)/Fragments\((video|audio|text)=(\d+)\)$`)

func (s *Server) hds(ctx context.Context, req mapping.Request, res *services.Result, m *media.Movie, base string) ([]byte, string, error) {
	opts := hds.Options{BaseURL: base, Live: res.Set.Live, EndList: res.Set.PresentationEnd, GenerateMoof: s.Engine.Config.HDSGenerateMoof, TrackSegments: func(sequence int, t *media.Track) ([]media.Segment, error) {
		return trackSegments(res, sequence, t, true)
	}}
	if s.Engine.Config.DRMURL != "" {
		if err := s.Engine.ResolveDRM(ctx, req, res); err != nil {
			return nil, "", err
		}
		info := res.DRMInfos[0]
		opts.SequenceDRMMetadata = map[int][]byte{}
		for i, seqInfo := range res.DRMInfos {
			if len(seqInfo.PSSH) != 1 {
				return nil, "", fmt.Errorf("HDS requires exactly one DRM metadata entry per sequence")
			}
			opts.SequenceDRMMetadata[i] = seqInfo.PSSH[0].Data
		}
		opts.Key = info.Key
		opts.IV = info.IV
		if len(info.PSSH) > 0 {
			opts.DRMMetadata = info.PSSH[0].Data
		}
	}
	if strings.HasPrefix(req.File, "manifest") {
		b, e := hds.Manifest(res.Set, res.ManifestSegments, opts)
		return b, "video/f4m", e
	}
	if strings.HasSuffix(req.File, ".abst") {
		b, e := hds.Bootstrap(res.ManifestSegments[0], res.Set.Live, res.Set.PresentationEnd)
		return b, "video/abst", e
	}
	if req.Base != "frag" || req.Segment < 1 {
		return nil, "", os.ErrNotExist
	}
	if len(res.Set.Sequences) > 1 {
		if differentDRMKeys(res.DRMInfos) {
			return nil, "", fmt.Errorf("HDS multiplexed fragments require one key")
		}
		m = combine(res.Set)
	}
	for _, seg := range res.Segments[0] {
		if seg.Index == req.Segment {
			var e error
			m, seg, e = packager.PrepareSegment(m, seg, false)
			if e != nil {
				return nil, "", e
			}
			if e = media.ValidateSegment(m, seg, s.Engine.Config.SegmentMaxFrames); e != nil {
				return nil, "", e
			}
			b, e := hds.Fragment(ctx, m, seg, opts)
			return b, "video/f4f", e
		}
	}
	return nil, "", os.ErrNotExist
}
func (s *Server) mss(ctx context.Context, req mapping.Request, res *services.Result, m *media.Movie) ([]byte, string, error) {
	opts := mss.Options{BaseURL: s.Engine.Config.BaseURL, Live: res.Set.Live, EndList: res.Set.PresentationEnd, TrackSegments: func(sequence int, t *media.Track) ([]media.Segment, error) {
		return trackSegments(res, sequence, t, true)
	}}
	if req.DirectURL != "" {
		opts.BaseURL = ""
	}
	opts.DuplicateBitrateThreshold = s.Engine.Config.MSSDuplicateBitrateThreshold
	var info drm.Info
	protected := s.Engine.Config.DRMURL != ""
	if protected {
		if err := s.Engine.ResolveDRM(ctx, req, res); err != nil {
			return nil, "", err
		}
		info = res.DRMInfos[0]
		for _, p := range info.PSSH {
			if strings.EqualFold(p.UUID, "9a04f079-9840-4286-ab92-e65be0885f95") {
				opts.ProtectionHeader = p.Data
				opts.ProtectionSystemID = p.UUID
				break
			}
		}
		if len(opts.ProtectionHeader) == 0 {
			return nil, "", fmt.Errorf("DRM upstream did not return PlayReady data")
		}
	}
	if strings.EqualFold(req.Base, "manifest") || strings.HasSuffix(req.File, ".ismc") {
		if protected && differentDRMKeys(res.DRMInfos) {
			return nil, "", fmt.Errorf("MSS requires the same DRM key for all renditions")
		}
		b, e := mss.Manifest(res.Set, res.ManifestSegments, opts)
		return b, "text/xml", e
	}
	if req.Base == "seg" {
		if len(m.Tracks) != 1 {
			return nil, "", fmt.Errorf("MSS fragment requires one selected track")
		}
		for _, seg := range res.Segments[0] {
			if seg.Index != req.Segment {
				continue
			}
			target := m
			var err error
			target, seg, err = packager.PrepareSegment(target, seg, false)
			if err != nil {
				return nil, "", err
			}
			if err = media.ValidateSegment(target, seg, s.Engine.Config.SegmentMaxFrames); err != nil {
				return nil, "", err
			}
			if protected {
				target, err = drm.EncryptSegmentWithNALThreshold(ctx, target, seg, info, "cenc", s.Engine.Config.NALThreshold)
				if err != nil {
					return nil, "", err
				}
			}
			out, err := mss.Fragment(ctx, target, seg)
			return out, "video/mp4", err
		}
		return nil, "", os.ErrNotExist
	}
	seq, target, seg, err := mssTarget(req, res)
	if err != nil {
		return nil, "", err
	}
	target, seg, err = packager.PrepareSegment(target, seg, false)
	if err != nil {
		return nil, "", err
	}
	if err = media.ValidateSegment(target, seg, s.Engine.Config.SegmentMaxFrames); err != nil {
		return nil, "", err
	}
	if protected {
		target, err = drm.EncryptSegmentWithNALThreshold(ctx, target, seg, res.DRMInfos[seq], "cenc", s.Engine.Config.NALThreshold)
		if err != nil {
			return nil, "", err
		}
	}
	out, err := mss.Fragment(ctx, target, seg)
	return out, "video/mp4", err
}

// The redirect and muxing paths resolve the same QualityLevels fragment.
func mssTarget(req mapping.Request, res *services.Result) (int, *media.Movie, media.Segment, error) {
	p := mssRE.FindStringSubmatch(req.File)
	if p == nil {
		return 0, nil, media.Segment{}, os.ErrNotExist
	}
	b, e := strconv.ParseUint(p[1], 10, 64)
	if e != nil {
		return 0, nil, media.Segment{}, e
	}
	sequenceIndex, trackIndex := mss.DecodeBitrate(b)
	seq := -1
	for i, sequence := range res.Set.Sequences {
		index := sequence.Index - 1
		if sequence.Index == 0 {
			index = i
		}
		if index == sequenceIndex {
			seq = i
			break
		}
	}
	if seq < 0 {
		return 0, nil, media.Segment{}, os.ErrNotExist
	}
	m := res.Set.Sequences[seq].Movie
	kind := p[2]
	if kind == "text" {
		kind = "subtitle"
	}
	count := 0
	var selected *media.Track
	for _, t := range m.Tracks {
		if t.Type == kind {
			index := count
			if t.Index > 0 {
				index = int(t.Index) - 1
			}
			if index == trackIndex {
				selected = t
				break
			}
			count++
		}
	}
	if selected == nil {
		return 0, nil, media.Segment{}, os.ErrNotExist
	}
	mm := *m
	mm.Tracks = []*media.Track{selected}
	ts, e := strconv.ParseInt(p[3], 10, 64)
	if e != nil {
		return 0, nil, media.Segment{}, e
	}
	plan, e := trackSegments(res, seq, selected, false)
	if e != nil {
		return 0, nil, media.Segment{}, e
	}
	for _, seg := range plan {
		if mssStart(seg) == ts || mssStart(seg)+1 == ts {
			return seq, &mm, seg, nil
		}
	}
	return 0, nil, media.Segment{}, fmt.Errorf("%w: fragment time", os.ErrNotExist)
}

func subtitlesForMovie(m *media.Movie, seg media.Segment) ([]byte, error) {
	return subtitles.WebVTT(m, seg)
}

func mssStart(seg media.Segment) int64 {
	if seg.Timescale > 0 {
		return media.Rescale(seg.Start, seg.Timescale, 10000000)
	}
	return seg.StartMS * 10000
}
