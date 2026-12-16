package config

import "testing"

func TestPlaybackSettings(t *testing.T) {
	for _, raw := range []string{
		`{"metadata_cache_ttl_seconds":31536000,"source_revalidate_seconds":60}`,
		`{"metadata_cache_ttl_seconds":0}`,
		`{"metadata_cache_ttl_seconds":63072000}`,
	} {
		if _, err := readSettings(t, raw); err != nil {
			t.Fatal(err)
		}
	}
	for _, raw := range []string{
		`{"metadata_cache_ttl_seconds":-1}`,
		`{"metadata_cache_ttl_seconds":9223372036854775807}`,
		`{"segment_disk_cache_dir":"./cache","segment_disk_cache_bytes":1024}`,
		`{"cache_segments":true}`,
		`{"segment_disk_cache_ttl_seconds":3600}`,
		`{"source_revalidate_seconds":-1}`,
		`{"prefetch_segments":2}`,
	} {
		if _, err := readSettings(t, raw); err == nil {
			t.Error("accepted", raw)
		}
	}
}
