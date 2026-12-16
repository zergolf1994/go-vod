package packager

import "go-vod/internal/media"

// DuplicateTracks applies the original DASH/MSS near-bitrate rendition filter.
// Labeled audio/subtitle tracks take precedence over unlabeled duplicates.
func DuplicateTracks(set *media.MediaSet, threshold uint64, compareCodec bool) map[*media.Track]bool {
	dropped := map[*media.Track]bool{}
	var previous []*media.Track
	for _, seq := range set.Sequences {
		if seq.Movie != nil {
			for _, track := range seq.Movie.Tracks {
				for _, older := range previous {
					if dropped[older] || track.Type != older.Type {
						continue
					}
					a, b := Bitrate(track), Bitrate(older)
					if a == 0 || b == 0 || threshold == 0 {
						continue
					}
					delta := a - b
					if a < b {
						delta = b - a
					}
					if delta >= threshold {
						continue
					}
					if compareCodec && CodecString(track) != CodecString(older) {
						continue
					}
					if track.Type == "video" {
						if track.Width != older.Width || track.Height != older.Height {
							continue
						}
					} else if track.Label != "" && older.Label != "" && track.Label != older.Label {
						continue
					}
					if track.Label != "" && older.Label == "" {
						dropped[older] = true
					} else {
						dropped[track] = true
						break
					}
				}
				previous = append(previous, track)
			}
		}
	}
	return dropped
}
