package config

import (
	"strings"
	"testing"
)

func TestHLSGapOptions(t *testing.T) {
	def := Defaults()
	if def.HLSSkipGaps || def.HLSGapThresholdMS != 500 {
		t.Fatalf("gap defaults %v %d", def.HLSSkipGaps, def.HLSGapThresholdMS)
	}
	c, err := readSettings(t, `{
  "vod_hls_skip_gaps": "on",
  "vod_hls_gap_threshold_ms": 100,
  "locations": [
    {"location": "/inherit/"},
    {"location": "/off/", "vod_hls_skip_gaps":false, "vod_hls_gap_threshold_ms":60000}
  ]
 }`)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Locations) != 2 {
		t.Fatalf("got %d locations", len(c.Locations))
	}
	if !c.HLSSkipGaps || c.HLSGapThresholdMS != 100 {
		t.Fatalf("root values %v %d", c.HLSSkipGaps, c.HLSGapThresholdMS)
	}
	for _, loc := range c.Locations {
		got := loc.Config
		if loc.Prefix == "/inherit/" {
			if !got.HLSSkipGaps || got.HLSGapThresholdMS != 100 {
				t.Error("location did not inherit both gap settings")
			}
		} else if got.HLSSkipGaps || got.HLSGapThresholdMS != 60000 {
			t.Error("location override ignored")
		}
	}
}

func TestHLSGapInvalidOptions(t *testing.T) {
	for _, raw := range []string{
		`{"vod_hls_skip_gaps":"yes"}`,
		`{"vod_hls_skip_gaps":null}`,
		`{"vod_hls_gap_threshold_ms":null}`,
		`{"vod_hls_gap_threshold_ms":99}`,
		`{"locations":[{"location":"/bad/","vod_hls_gap_threshold_ms":60001}]}`,
		`{"vod_hls_skip_gaps":true,"hls_skip_gaps":false}`,
		`{"vod_hls_gap_threshold_ms":500,"hls_gap_threshold_ms":700}`,
	} {
		if _, err := readSettings(t, raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestHLSGapInvalidEnvironment(t *testing.T) {
	for _, key := range []string{"VOD_HLS_SKIP_GAPS", "VOD_HLS_GAP_THRESHOLD_MS"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "invalid")
			if _, err := readSettings(t, `{}`); err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("invalid %s error = %v", key, err)
			}
		})
	}
}

func TestHLSGapEnvironment(t *testing.T) {
	t.Setenv("VOD_HLS_SKIP_GAPS", "true")
	t.Setenv("VOD_HLS_GAP_THRESHOLD_MS", "1750")
	c, err := readSettings(t, `{"vod_hls_skip_gaps":false,"vod_hls_gap_threshold_ms":1000,"locations":[{"location":"/m/"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range []Config{c, c.Locations[0].Config} {
		if !scope.HLSSkipGaps || scope.HLSGapThresholdMS != 1750 {
			t.Errorf("environment did not override %v %d", scope.HLSSkipGaps, scope.HLSGapThresholdMS)
		}
	}
}
