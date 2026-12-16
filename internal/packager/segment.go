package packager

import "go-vod/internal/media"

// PrepareSegment resolves a stitched movie to the source clip's actual codec
// configuration before sample encryption or muxing. The C HLS/HDS/DASH/MSS
// timelines retain global clip times even at discontinuities, so callers pass
// localTimestamps=false for those protocols.
func PrepareSegment(m *media.Movie, seg media.Segment, localTimestamps bool) (*media.Movie, media.Segment, error) {
	selected, err := media.ForSegment(m, seg)
	if err != nil {
		return nil, seg, err
	}
	if !localTimestamps || len(m.Parts) == 0 {
		return selected, seg, nil
	}
	part, ok := media.PartAt(m, seg.StartMS)
	if !ok || part.StartMS == 0 {
		return selected, seg, nil
	}
	out := *selected
	out.Tracks = make([]*media.Track, len(selected.Tracks))
	for i, t := range selected.Tracks {
		track := *t
		delta := media.RescaleRound(part.StartMS, 1000, t.Timescale)
		track.Samples = append([]media.Sample(nil), t.Samples...)
		for j := range track.Samples {
			track.Samples[j].DTS -= delta
			track.Samples[j].PTS -= delta
		}
		track.Duration -= delta
		out.Tracks[i] = &track
	}
	out.Duration = media.RescaleRound(part.EndMS-part.StartMS, 1000, out.Timescale)
	seg.StartMS -= part.StartMS
	seg.EndMS -= part.StartMS
	if seg.ReadEndMS != 0 {
		seg.ReadEndMS -= part.StartMS
	}
	if seg.Timescale > 0 {
		seg.Start -= media.RescaleRound(part.StartMS, 1000, seg.Timescale)
	}
	return &out, seg, nil
}
