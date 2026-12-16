package transform

import (
	"errors"
	"go-vod/internal/media"
	"math"
	"testing"
)

func TestThumbnailGOPWindow(t *testing.T) {
	tr := &media.Track{Timescale: 1000, LegacyTiming: true, Samples: []media.Sample{{DTS: 0, Keyframe: true}, {DTS: 500}, {DTS: 1000, Keyframe: true}, {DTS: 1500}, {DTS: 2000, Keyframe: true}, {DTS: 2500}}}
	v, err := thumbnailWindow(tr, 1400, 200, 500)
	if err != nil || len(v.Samples) != 2 || v.Samples[0].DTS != 1000 {
		t.Fatalf("window %+v %v", v, err)
	}
	if _, err = thumbnailWindow(tr, 1400, 200, 100); !errors.Is(err, ErrNotFound) {
		t.Fatalf("accepted window without random access: %v", err)
	}
	if _, err = thumbnailWindow(tr, math.MaxInt64, 1, 1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accepted overflow: %v", err)
	}
	if len(tr.Samples) != 6 {
		t.Fatal("source index mutated")
	}
}
