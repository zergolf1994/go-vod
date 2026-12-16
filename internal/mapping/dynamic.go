package mapping

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// DecodeDynamicMapping parses the compact value emitted by nginx-vod's
// $vod_dynamic_mapping. Source tokens are resolved mapped URIs, not clip IDs
// that should be sent through the source-mapping hook again. The caller must
// apply this only to segment requests and reject unknown dynamic clip IDs.
func DecodeDynamicMapping(value string) (map[string]Clip, error) {
	result := make(map[string]Clip)
	if value == "none" || value == "" {
		return result, nil
	}
	if len(value) > 1<<20 {
		return nil, errors.New("dynamic mapping exceeds 1 MiB")
	}
	// No escaping exists in the C token format: '-' cannot occur inside an ID
	// or URI. A final delimiter is accepted by the original decoder.
	parts := strings.Split(strings.TrimSuffix(value, "-"), "-")
	pos := 0
	token := func() (string, error) {
		if pos >= len(parts) || parts[pos] == "" || strings.IndexByte(parts[pos], 0) >= 0 {
			return "", errors.New("missing dynamic mapping token")
		}
		s := parts[pos]
		pos++
		return s, nil
	}
	number := func() (uint64, error) {
		s, err := token()
		if err != nil {
			return 0, err
		}
		for _, c := range s {
			if c < '0' || c > '9' {
				return 0, errors.New("dynamic mapping requires unsigned decimal integers")
			}
		}
		return strconv.ParseUint(s, 10, 32)
	}
	for pos < len(parts) {
		id, err := token()
		if err != nil {
			return nil, err
		}
		if _, exists := result[id]; exists {
			return nil, fmt.Errorf("duplicate dynamic clip %q", id)
		}
		count, err := number()
		if err != nil || count < 1 || count > 128 {
			return nil, errors.New("dynamic clip source count must be 1..128")
		}
		offset, err := number()
		if err != nil {
			return nil, fmt.Errorf("dynamic clip offset: %w", err)
		}
		clip := Clip{Type: "concat", Offset: int64(offset)}
		cursor := offset
		for i := uint64(0); i < count; i++ {
			path, err := token()
			if err != nil {
				return nil, err
			}
			duration, err := number()
			if err != nil || duration == 0 || duration > math.MaxUint32-cursor {
				return nil, errors.New("invalid dynamic source duration or offset overflow")
			}
			clip.Paths = append(clip.Paths, path)
			clip.Durations = append(clip.Durations, int64(duration))
			cursor += duration
		}
		result[id] = clip
	}
	return result, nil
}
