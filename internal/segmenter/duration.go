package segmenter

import (
	"errors"
	"go-vod/internal/media"
)

// ApplyDurationPolicy returns a shallow view with the selected source-track
// duration policy. Explicit mapping/clip timelines are not changed.
func ApplyDurationPolicy(m *media.Movie, policy string) (*media.Movie, error) {
	if m == nil {
		return nil, errors.New("nil movie")
	}
	if policy != "" && policy != "max" && policy != "min" {
		return nil, errors.New("invalid manifest duration policy")
	}
	if m.DurationExplicit || len(m.Parts) > 0 {
		return m, nil
	}
	var chosen int64
	for _, t := range m.Tracks {
		d := media.RescaleRound(t.Duration, t.Timescale, m.Timescale)
		if d <= 0 {
			continue
		}
		if chosen == 0 || (policy == "min" && d < chosen) || (policy != "min" && d > chosen) {
			chosen = d
		}
	}
	if chosen == 0 {
		return m, nil
	}
	view := *m
	view.Duration = chosen
	return &view, nil
}
