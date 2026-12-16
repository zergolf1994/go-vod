package config

import (
	"strings"
	"testing"
)

func TestLocalMappingURLScope(t *testing.T) {
	const local = `"vod_mode":"mapped","mapping_url":"./mappings",`
	const opt = `"mapping":{"allow_any_url":true}`
	c, err := readSettings(t, "{"+local+opt+`,"locations":[
		{"location":"/local/","vod_mode":"local"},
		{"location":"/other/","mapping_url":"./other"},
		{"location":"/api/","mapping":{"url":"https://example.org/map"}},
		{"location":"/inherit/"}
	]}`)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Mapping.AllowAnyURL {
		t.Fatal("local option missing")
	}
	for _, l := range c.Locations {
		if l.Config.Mapping.AllowAnyURL != (l.Prefix == "/inherit/") {
			t.Errorf("wrong mapping policy for %s", l.Prefix)
		}
	}
	for _, raw := range []string{
		opt,
		`"mode":"mapped","mapping_url":"http://example.org/maps",` + opt,
		local + `"mapping":{"url":"https://example.org/","allow_any_url":true}`,
		local + `"mapping":{"trusted_base_url":"http://localhost","allow_any_url":true}`,
		local + `"dynamic_mapping_url":"https://example.org/clip",` + opt,
		local + `"source_mapping_url":"https://example.org/clip",` + opt,
	} {
		if _, err := readSettings(t, "{"+raw+"}"); err == nil || !strings.Contains(err.Error(), "allow_any_url") {
			t.Errorf("expected allow_any_url configuration error for %s, got %v", raw, err)
		}
	}
}
