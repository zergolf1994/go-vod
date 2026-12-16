package config

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func TestDocumentedModuleDirectives(t *testing.T) {
	data, err := os.ReadFile("../../docs/directives.md")
	if err != nil {
		t.Fatal(err)
	}
	settings := map[string]bool{"vod_drm_enabled": true}
	for _, field := range reflect.VisibleFields(reflect.TypeOf(Config{})) {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "vod" || strings.HasPrefix(name, "vod_") {
			settings[name] = true
		}
	}
	for _, entry := range directiveAliases {
		settings[entry.name] = true
	}
	matches := regexp.MustCompile("(?m)^\\| \\[`(vod[a-z0-9_]*)`\\]").FindAllSubmatch(data, -1)
	if len(matches) != 124 {
		t.Fatalf("expected the complete reference inventory, found %d names", len(matches))
	}
	for _, row := range matches {
		name := string(row[1])
		if name == "vod_max_frames_size" {
			continue
		}
		if !settings[name] {
			t.Errorf("unmapped or repeated C directive %s", name)
		}
		delete(settings, name)
	}
	if len(settings) > 0 {
		t.Error("undocumented settings", settings)
	}
}
func TestScopeSourceOverrides(t *testing.T) {
	t.Setenv("VOD_MODE", "remote")
	t.Setenv("REMOTE_URL", "https://parent.example.test")
	t.Setenv("MEDIA_ROOT", "env")
	c, err := readSettings(t, `{"vod_mode":"local","max_index_bytes":1073741824,"locations":[{"location":"/foo/","vod_mode":"local","alias":"public"},{"location":"/r/","vod_mode":"remote","vod_upstream_location":"https://cdn.example.test"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != "remote" || c.MediaRoot != "env" || c.RemoteURL != "https://parent.example.test" || c.MaxIndexBytes != 1<<30 {
		t.Fatal("missing env override")
	}
	local, remote := c.Locations[0].Config, c.Locations[1].Config
	if local.Mode != "local" || local.MediaRoot != "public" || local.RemoteURL != "" || remote.RemoteURL != "https://cdn.example.test" {
		t.Fatal("a location lost its source settings")
	}
	for _, bad := range []string{`{"max_index_bytes":0}`, `{"max_index_bytes":1099511627777}`} {
		if _, err := readSettings(t, bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
