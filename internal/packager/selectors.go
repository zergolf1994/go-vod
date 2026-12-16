package packager

import (
	"fmt"
	"go-vod/internal/media"
)

// SequenceSelector retains short IDs only when they fit the filename grammar.
// Other IDs remain available to mapping and DRM; URLs use their original index.
func SequenceSelector(s media.Sequence, position int) string {
	safe := len(s.ID) > 0 && len(s.ID) < 10
	for _, c := range []byte(s.ID) {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '~') {
			safe = false
			break
		}
	}
	if safe {
		return "-s" + s.ID
	}
	if s.Index > 0 {
		return fmt.Sprintf("-f%d", s.Index)
	}
	return fmt.Sprintf("-f%d", position+1)
}
