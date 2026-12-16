package config

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Unset expiry keeps the existing Cache-Control policy. An explicit zero
// requires immediate revalidation and an Expires date equal to the current time.
type ResponseHeaders struct {
	Expires                  *ExpirySeconds `json:"vod_expires,omitempty"`
	ExpiresLive              *ExpirySeconds `json:"vod_expires_live,omitempty"`
	ExpiresLiveTimeDependent *ExpirySeconds `json:"vod_expires_live_time_dependent,omitempty"`
	LastModified             string         `json:"vod_last_modified,omitempty"`
	LastModifiedTypes        MIMETypes      `json:"vod_last_modified_types,omitempty"`
}

type ExpirySeconds int64

const maxExpirySeconds = math.MaxInt64 / int64(time.Second)

func (e *ExpirySeconds) UnmarshalJSON(raw []byte) error {
	s := string(raw)
	if len(raw) > 0 && raw[0] == '"' {
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
	}
	n, ok := parseExpiry(s)
	if !ok {
		return fmt.Errorf("invalid VOD expiry %q, expected nonnegative seconds or an nginx interval such as 1h30m", s)
	}
	*e = ExpirySeconds(n)
	return nil
}

// nginx intervals use descending units. A final number alone denotes seconds.
// In the seconds grammar M is a 30-day month, m is a minute, and ms is invalid.
func parseExpiry(s string) (int64, bool) {
	const units = "yMwdhms"
	scale := [...]int64{365 * 86400, 30 * 86400, 7 * 86400, 86400, 3600, 60, 1}
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	var total int64
	prev := -1
	for len(s) > 0 {
		i := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		n, err := strconv.ParseInt(s[:i], 10, 64)
		if err != nil {
			return 0, false
		}
		s = s[i:]
		unit := len(units) - 1
		if len(s) > 0 {
			unit = strings.IndexByte(units, s[0])
			s = strings.TrimLeft(s[1:], " ")
		}
		if unit <= prev || n > (maxExpirySeconds-total)/scale[unit] {
			return 0, false
		}
		total += n * scale[unit]
		prev = unit
	}
	return total, true
}

type MIMETypes []string

func (types *MIMETypes) UnmarshalJSON(raw []byte) error {
	if len(raw) > 0 && raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		*types = strings.Fields(s)
	} else {
		var items []string
		if err := json.Unmarshal(raw, &items); err != nil {
			return fmt.Errorf("vod_last_modified_types: %w", err)
		}
		*types = items
	}
	if len(*types) == 0 {
		return fmt.Errorf("vod_last_modified_types requires at least one MIME type or *")
	}
	return nil
}

func (h ResponseHeaders) Validate() error {
	for _, expiry := range []*ExpirySeconds{h.Expires, h.ExpiresLive, h.ExpiresLiveTimeDependent} {
		if expiry != nil && (*expiry < 0 || int64(*expiry) > maxExpirySeconds) {
			return fmt.Errorf("VOD expiry outside allowed range 0..%d seconds", maxExpirySeconds)
		}
	}
	if h.LastModified != "" {
		if t, err := http.ParseTime(h.LastModified); err != nil || t.Unix() < 0 {
			return fmt.Errorf("vod_last_modified must be an HTTP date such as Sun, 19 Nov 2000 08:52:00 GMT")
		}
	}
	for _, v := range h.LastModifiedTypes {
		if v == "*" {
			continue
		}
		kind, subtype, _ := strings.Cut(v, "/")
		if !validHeaderName(kind) || !validHeaderName(subtype) || strings.Contains(v, "*") {
			return fmt.Errorf("invalid MIME type %q in vod_last_modified_types", v)
		}
	}
	return nil
}

func (h ResponseHeaders) ModifiedTime(contentType string) time.Time {
	if h.LastModified != "" {
		base, _, _ := strings.Cut(contentType, ";")
		for _, v := range h.LastModifiedTypes {
			if v == "*" || strings.EqualFold(v, strings.TrimSpace(base)) {
				t, _ := http.ParseTime(h.LastModified)
				return t
			}
		}
	}
	return time.Time{}
}
