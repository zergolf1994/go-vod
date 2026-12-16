package config

import (
	"encoding/json"
	"testing"
)

func TestOptionalLiveMappingCacheConfig(t *testing.T) {
	c := Defaults()
	if c.LiveMappingCacheBytes != nil || c.LiveMappingTTLSeconds != nil {
		t.Fatal("live mapping cache overrides must be opt-in")
	}
	if err := json.Unmarshal([]byte(`{"live_mapping_cache_bytes":0,"live_mapping_ttl_seconds":0}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.LiveMappingCacheBytes == nil || c.LiveMappingTTLSeconds == nil || c.Validate() != nil {
		t.Fatal("explicit zero must disable live storage")
	}
	*c.LiveMappingCacheBytes = -1
	if c.Validate() == nil {
		t.Fatal("negative live budget accepted")
	}
	*c.LiveMappingCacheBytes = 0
	*c.LiveMappingTTLSeconds = -1
	if c.Validate() == nil {
		t.Fatal("negative live TTL accepted")
	}
}
