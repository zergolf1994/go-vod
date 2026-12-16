package config

import (
	"encoding/json"
	"testing"
)

func TestResponseExpiry(t *testing.T) {
	for raw, want := range map[string]int64{
		"0": 0, "60": 60, `"90"`: 90, `"1h"`: 3600,
		`"1h30m"`: 5400, `"1y 1M1w1d1h1m1s"`: (365+30+7+1)*86400 + 3661,
		`"1m15"`: 75, `"9223372036s"`: maxExpirySeconds,
	} {
		var h ResponseHeaders
		if err := json.Unmarshal([]byte(`{"vod_expires":`+raw+`}`), &h); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if h.Expires == nil || int64(*h.Expires) != want || h.ExpiresLive != nil || h.ExpiresLiveTimeDependent != nil {
			t.Errorf("%s: unexpected expiry %+v", raw, h)
		}
	}
}

func TestInvalidResponseHeaders(t *testing.T) {
	for _, raw := range []string{
		`{"vod_expires":-1}`, `{"vod_expires_live":1.5}`, `{"vod_expires":true}`,
		`{"vod_expires_live_time_dependent":"1ms"}`, `{"vod_expires":"1m2h"}`,
		`{"vod_expires":"1h2h"}`, `{"vod_expires":"1x"}`, `{"vod_expires":"1s2"}`,
		`{"vod_expires":"off"}`, `{"vod_expires":""}`, `{"vod_expires":"-1h"}`,
		`{"vod_expires":"9223372037s"}`, `{"vod_expires":"9223372036854775807y"}`,
		`{"vod_last_modified":"2026-11-06"}`, `{"vod_last_modified_types":[]}`,
		`{"vod_last_modified_types":["video/*"]}`, `{"vod_last_modified_types":["not-a-mime"]}`,
	} {
		var h ResponseHeaders
		if json.Unmarshal([]byte(raw), &h) == nil && h.Validate() == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestResponseModifiedTypes(t *testing.T) {
	const date = "Sun, 19 Nov 2000 08:52:00 GMT"
	for raw, match := range map[string]bool{
		`"*"`: true, `["video/mp4","text/vtt"]`: true, `"video/mp4 text/vtt"`: true, `["video/mp2t"]`: false,
	} {
		h := ResponseHeaders{LastModified: date}
		if err := json.Unmarshal([]byte(raw), &h.LastModifiedTypes); err != nil {
			t.Fatal(err)
		}
		if err := h.Validate(); err != nil {
			t.Fatal(err)
		}
		if got := !h.ModifiedTime("Video/MP4; codecs=avc1").IsZero(); got != match {
			t.Errorf("matching %s: got %v", raw, got)
		}
	}
	if h := (ResponseHeaders{LastModified: date}); !h.ModifiedTime("video/mp4").IsZero() {
		t.Error("no MIME types selected")
	}
}
