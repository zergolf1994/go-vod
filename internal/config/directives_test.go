package config

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func decodeDirectiveJSON(raw string) (Config, error) {
	c := Defaults()
	var values map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return c, err
	}
	if err := normalizeDirectives(values); err != nil {
		return c, err
	}
	data, err := json.Marshal(values)
	if err != nil {
		return c, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return c, err
	}
	return c, c.Validate()
}

func TestJSONDirectivesRemote(t *testing.T) {
	c, err := decodeDirectiveJSON(`{
        "vod_upstream_location":"http://127.0.0.1:8896/api/files",
        "vod_mode":"remote",
        "vod_segment_duration":4000,
        "vod_segment_count_policy":"last_rounded",
        "vod_bootstrap_segment_durations":[1000,2000],
        "vod_manifest_segment_durations_mode":"accurate",
        "vod_hls_container_format":"fmp4",
        "vod_hls_output_iframes_playlist":"off",
        "vod_align_segments_to_key_frames":"on",
        "vod_force_continuous_timestamps":true,
        "vod_hls_absolute_master_urls":false,
        "vod_hls_absolute_index_urls":"OFF",
        "vod_dash_absolute_manifest_urls":true,
        "vod_hls_master_file_name_prefix":"playlist",
        "vod_clip_from_param_name":"start",
        "vod_time_shift_param_name":"offset",
        "vod_multi_uri_suffix":".set",
        "vod_metadata_cache":0,
        "vod_max_metadata_size":67108864,
        "urls":{"names":{"dash.init":"begin"},"absolute":{"hds":true}}
    }`)
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != "remote" || c.RemoteURL != "http://127.0.0.1:8896/api/files" || c.MappingURL != "" || c.SegmentDurationMS != 4000 || c.SegmentCountPolicy != "last_rounded" || c.ManifestDurations != "accurate" || !slices.Equal(c.BootstrapDurationsMS, []int64{1000, 2000}) {
		t.Fatal("remote settings or segment durations were lost")
	}
	if c.HLSContainer != "fmp4" || c.IFrames || !c.AlignKeyframes || !c.ContinuousTimestamps || c.URLs.IsAbsolute("hls", "master") || c.URLs.IsAbsolute("hls", "index") || !c.URLs.IsAbsolute("dash", "manifest") || !c.URLs.IsAbsolute("hds", "manifest") {
		t.Fatal("incorrect switch or container", c.URLs)
	}
	if c.URLs.Name("hls", "master") != "playlist" || c.URLs.Name("dash", "init") != "begin" || c.URLs.MultiURISuffix != ".set" || c.URLs.Parameters["clipFrom"] != "start" || c.URLs.Parameters["shift"] != "offset" {
		t.Fatal(c.URLs)
	}
	if c.MetadataCacheBytes == nil || *c.MetadataCacheBytes != 0 || c.MaxMetadataBytes != 67108864 {
		t.Fatal("wrong byte budget")
	}
}

func TestJSONDirectivesMapped(t *testing.T) {
	c, err := decodeDirectiveJSON(`{
        "mode":"mapped",
        "vod_upstream_location":"http://127.0.0.1:8888",
        "vod_remote_upstream_location":"https://media.example.test/files",
        "vod_bootstrap_segment_durations":2000,
        "vod_path_response_prefix":"[",
        "vod_path_response_postfix":"]",
        "vod_media_set_override_json":{"id":9007199254740993},
        "vod_dynamic_mapping_cache":8388608,
        "mapping":{"dynamic_ttl_seconds":60},
        "vod_drm_enabled":"on",
        "vod_drm_request_uri":"https://drm.example.test/key?id=$vod_sequence_id",
        "vod_drm_single_key":"off"
    }`)
	if err != nil {
		t.Fatal(err)
	}
	if c.MappingURL != "http://127.0.0.1:8888" || c.RemoteURL != "https://media.example.test/files" || !slices.Equal(c.BootstrapDurationsMS, []int64{2000}) {
		t.Fatal("incorrect mapped mode or bootstrap settings")
	}
	prefix, postfix := c.Mapping.PathWrapper()
	if prefix != "[" || postfix != "]" || c.Mapping.DynamicCacheBytes != 8388608 || c.Mapping.DynamicTTLSeconds != 60 || string(c.Mapping.Override) != `{"id":9007199254740993}` {
		t.Fatal("mapping options or integer precision changed")
	}
	if c.DRMSingleKey || c.DRMURL != "https://drm.example.test/key?id=$vod_sequence_id" {
		t.Fatal("DRM settings were lost")
	}
	values := map[string]json.RawMessage{"vod_drm_enabled": json.RawMessage("false")}
	if err := normalizeDirectives(values); err != nil || string(values["drm_url"]) != `""` {
		t.Fatal("DRM off must clear inherited URL", err)
	}
}

func TestJSONDirectivesInvalid(t *testing.T) {
	for _, input := range []string{
		`{"vod_mode":"local","mode":"local"}`,
		`{"vod_align_segments_to_key_frames":"yes"}`,
		`{"vod_segment_duration":null}`,
		`{"vod_segment_duration":"4000"}`,
		`{"vod_upstream_location":"https://example.test"}`,
		`{"mode":"remote","vod_upstream_location":"/media_proxy"}`,
		`{"mode":"remote","vod_upstream_location":"https://example.test","remote_url":"http://other.test"}`,
		`{"mode":"mapped","vod_upstream_location":"https://example.test","mapping_url":"http://other.test"}`,
		`{"vod_mode":"remote","vod_upstream_location":"https://example.test","vod_remote_upstream_location":"https://other.test"}`,
		`{"vod_hls_absolute_index_urls":"off","urls":{"absolute":{"hls.index":true}}}`,
		`{"vod_multi_uri_suffix":".x","urls":null}`,
		`{"vod_tracks_param_name":"track","urls":{"parameters":true}}`,
		`{"vod_path_response_prefix":"[","mapping":{"path_response_prefix":""}}`,
		`{"vod_hls_segment_file_name_prefix":"seg","urls":{"names":{"hls.seg":"chunk"}}}`,
		`{"vod_metadata_cache":"metadata 128m"}`,
		`{"vod_drm_enabled":"on"}`,
		`{"vod_drm_enabled":false,"drm_url":"https://example.test/key"}`,
		`{"vod_drm_request_uri":"https://example.test/key","vod_drm_upstream_location":"https://example.test/key"}`,
		`{"vod_drm_upstream_location":"https://user@example.test/key"}`,
		`{"vod_hls_unknown_thing":true}`,
	} {
		if _, err := decodeDirectiveJSON(input); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
}

func TestJSONDirectiveTargets(t *testing.T) {
	// A renamed Go JSON field or a misspelled protocol key must fail this
	// test even for modules which aren't enabled in the example profiles.
	seen := make(map[string]bool)
	for _, alias := range jsonDirectiveAliases {
		if seen[alias.name] {
			t.Errorf("duplicate %s", alias.name)
		}
		seen[alias.name] = true
		current := reflect.TypeOf(Config{})
		for _, key := range strings.Split(alias.target, "/") {
			if current.Kind() == reflect.Map {
				c := URLConfig{}
				switch {
				case strings.HasPrefix(alias.target, "urls/absolute/"):
					c.Absolute = map[string]bool{key: true}
				case strings.HasPrefix(alias.target, "urls/names/"):
					c.Names = map[string]string{key: "custom"}
				case strings.HasPrefix(alias.target, "urls/parameters/"):
					c.Parameters = map[string]string{key: "custom"}
				}
				if err := c.Validate(); err != nil {
					t.Errorf("%s: %v", alias.name, err)
				}
				current = current.Elem()
				continue
			}
			fields := reflect.VisibleFields(current)
			n := slices.IndexFunc(fields, func(f reflect.StructField) bool {
				name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				return name == key
			})
			if n < 0 {
				t.Fatalf("%s has invalid target %s", alias.name, alias.target)
			}
			current = fields[n].Type
		}
		if (alias.kind == switchValue) != (current.Kind() == reflect.Bool) {
			t.Errorf("%s has wrong switch conversion", alias.name)
		}
	}
}

func TestDRMPairedURL(t *testing.T) {
	for _, tc := range []struct{ cfg, want string }{
		{`{"vod_drm_enabled":"on","vod_drm_upstream_location":"https://keys.example.test/service/","vod_drm_request_uri":"/key/$vod_sequence_id?source=$vod_suburi&custom=a%2Fb"}`, "https://keys.example.test/service/key/$vod_sequence_id?source=$vod_suburi&custom=a%2Fb"},
		{`{"vod_drm_upstream_location":"http://[::1]:8443","vod_drm_request_uri":"/key?source=$vod_suburi"}`, "http://[::1]:8443/key?source=$vod_suburi"},
		{`{"vod_drm_upstream_location":"https://keys.example.test/$vod_sequence_id?id=$vod_set_id"}`, "https://keys.example.test/$vod_sequence_id?id=$vod_set_id"},
		{`{"vod_drm_enabled":true,"drm_url":"https://keys.example.test/$vod_sequence_id"}`, "https://keys.example.test/$vod_sequence_id"},
	} {
		c, err := decodeDirectiveJSON(tc.cfg)
		if err != nil || c.DRMURL != tc.want {
			t.Errorf("%s: got %q, %v", tc.cfg, c.DRMURL, err)
		}
	}
}

func TestDRMInheritedURL(t *testing.T) {
	c, err := readSettings(t, `{
		"vod_drm_upstream_location":"https://keys.example.test/api",
		"vod_drm_request_uri":"/default?id=$vod_set_id",
		"locations":[
			{"location":"/inherit/","vod_drm_enabled":"on"},
			{"location":"/change/","vod_drm_request_uri":"/new?id=$vod_suburi"},
			{"location":"/clear/","vod_drm_enabled":"off"},
			{"location":"/other/","vod_drm_request_uri":"https://other.example.test/key"}
		]
	}`)
	if err != nil {
		t.Fatal(err)
	}
	if c.DRMURL != "https://keys.example.test/api/default?id=$vod_set_id" || len(c.Locations) != 4 {
		t.Fatal("parent DRM template changed")
	}
	want := map[string]string{
		"/inherit/": c.DRMURL,
		"/change/":  "https://keys.example.test/api/new?id=$vod_suburi",
		"/clear/":   "",
		"/other/":   "https://other.example.test/key",
	}
	for _, l := range c.Locations {
		if l.Config.DRMURL != want[l.Prefix] {
			t.Errorf("%s got %q, want %q", l.Prefix, l.Config.DRMURL, want[l.Prefix])
		}
	}
	c, err = readSettings(t, `{
		"vod_drm_enabled":false,
		"vod_drm_upstream_location":"https://keys.example.test",
		"locations":[{"location":"/protected/","vod_drm_enabled":true,"vod_drm_request_uri":"/key"}]
	}`)
	if err != nil || c.DRMURL != "" || len(c.Locations) != 1 || c.Locations[0].Config.DRMURL != "https://keys.example.test/key" {
		t.Fatalf("inactive base inheritance: %v", err)
	}
}

func TestDRMRejectAmbiguousOrigin(t *testing.T) {
	for _, uri := range []string{"//other.example.test/key", "https://other.example.test/key", "/\\evil", "/%5Cevil", "/%2Fother", "/a/../b", "/%2e%2e/key", "/key#frag", "key"} {
		raw, err := json.Marshal(map[string]string{"vod_drm_upstream_location": "https://keys.example.test", "vod_drm_request_uri": uri})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodeDirectiveJSON(string(raw)); err == nil {
			t.Errorf("accepted invalid request path %q", uri)
		}
	}
	for _, cfg := range []string{
		`{"vod_drm_request_uri":"/key"}`,
		`{"vod_drm_upstream_location":"https://$vod_suburi.example.test","vod_drm_request_uri":"/key"}`,
		`{"vod_drm_upstream_location":"https://example.test/base?admin=1","vod_drm_request_uri":"/key"}`,
		`{"vod_drm_upstream_location":"https://example.test/$vod_suburi","vod_drm_request_uri":"/key"}`,
		`{"vod_drm_request_uri":"https://$vod_set_id.example.test/key"}`,
		`{"drm_url":"https://user@example.test/key"}`,
		`{"vod_drm_upstream_location":"https://example.test:65536"}`,
		`{"drm_url":"https://example.test/a","vod_drm_upstream_location":"https://example.test","vod_drm_request_uri":"/b"}`,
		`{"vod_drm_upstream_location":"https://keys.example.test","locations":[{"location":"/x/","vod_drm_request_uri":"//evil.example.test/"}]}`,
	} {
		if _, err := readSettings(t, cfg); err == nil {
			t.Errorf("accepted invalid DRM config %s", cfg)
		}
	}
}
