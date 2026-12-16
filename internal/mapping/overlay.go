package mapping

import (
	"bytes"
	"encoding/json"
	"errors"
)

// Overlay follows vod_json_replace: objects merge recursively, arrays of
// objects merge by index retaining the original tail, all other values replace.
// RawMessage retains integer precision and explicit null/false/zero values.
func Overlay(original, override []byte) ([]byte, error) {
	if !json.Valid(original) || !json.Valid(override) {
		return nil, errors.New("invalid mapping overlay JSON")
	}
	return overlayValue(bytes.TrimSpace(original), bytes.TrimSpace(override), 0)
}
func overlayValue(a, b json.RawMessage, depth int) (json.RawMessage, error) {
	if depth > 32 {
		return nil, errors.New("mapping overlay nesting limit")
	}
	a = bytes.TrimSpace(a)
	b = bytes.TrimSpace(b)
	if len(a) == 0 || len(b) == 0 {
		return nil, errors.New("empty JSON value")
	}
	if a[0] == '{' && b[0] == '{' {
		var x, y map[string]json.RawMessage
		if err := json.Unmarshal(a, &x); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &y); err != nil {
			return nil, err
		}
		for key, value := range y {
			if old, ok := x[key]; ok {
				v, err := overlayValue(old, value, depth+1)
				if err != nil {
					return nil, err
				}
				x[key] = v
			} else {
				x[key] = value
			}
		}
		return json.Marshal(x)
	}
	if a[0] == '[' && b[0] == '[' {
		var x, y []json.RawMessage
		if err := json.Unmarshal(a, &x); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &y); err != nil {
			return nil, err
		}
		objects := func(v []json.RawMessage) bool {
			if len(v) == 0 {
				return false
			}
			for _, r := range v {
				if bytes.TrimSpace(r)[0] != '{' {
					return false
				}
			}
			return true
		}
		if objects(x) && objects(y) {
			for i, value := range y {
				if i < len(x) {
					v, err := overlayValue(x[i], value, depth+1)
					if err != nil {
						return nil, err
					}
					x[i] = v
				} else {
					x = append(x, value)
				}
			}
			return json.Marshal(x)
		}
	}
	return b, nil
}
