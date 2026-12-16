package mapping

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"slices"
	"strings"
)

// EncodeDynamicMapping is the inverse of DecodeDynamicMapping. Only resolved
// concat clips have a lossless representation. The C format has no escaping
// for the '-' delimiter. Do not copy signed URLs or userinfo into Location.
func EncodeDynamicMapping(clips map[string]Clip) (string, error) {
	if len(clips) == 0 {
		return "none", nil
	}
	var out strings.Builder
	for _, id := range slices.Sorted(maps.Keys(clips)) {
		clip := clips[id]
		if clip.Type != "concat" || len(clip.ClipIDs) > 0 || len(clip.Paths) == 0 || len(clip.Paths) > 128 || len(clip.Paths) != len(clip.Durations) || clip.Offset < 0 || clip.Offset > math.MaxUint32 || id == "" || strings.ContainsAny(id, "-\x00\r\n") {
			return "", errors.New("unsupported compact dynamic mapping clip")
		}
		if out.Len() > 0 {
			out.WriteByte('-')
		}
		fmt.Fprintf(&out, "%s-%d-%d", id, len(clip.Paths), clip.Offset)
		cursor := clip.Offset
		for i, p := range clip.Paths {
			uri := clip.BasePath + p
			d := clip.Durations[i]
			u, err := url.Parse(uri)
			if uri == "" || strings.ContainsAny(uri, "-?#\x00\r\n") || err != nil || u.User != nil || d <= 0 || d > math.MaxUint32-cursor {
				return "", errors.New("unsupported compact dynamic mapping source or duration")
			}
			fmt.Fprintf(&out, "-%s-%d", uri, d)
			if out.Len() > 1<<20 {
				return "", errors.New("dynamic mapping exceeds 1 MiB")
			}
			cursor += d
		}
	}
	return out.String(), nil
}
