package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readSettings(t *testing.T, raw string) (Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	return loadFile(path)
}

func TestStandaloneConfig(t *testing.T) {
	c, err := loadFile("../../configs/standalone.example.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Locations) != 3 || c.FriendlyURLs || c.Mode != "local" || c.RemoteURL != "" || c.MappingURL != "" || c.Transforms || c.StatusPath != "/vod_status" ||
		c.SegmentDurationMS != 4000 || c.ManifestDurations != "estimate" || c.AlignKeyframes || c.ContinuousTimestamps || c.IgnoreEditList || !c.IFrames || c.HLSContainer != "auto" || c.SegmentCountPolicy != "last_short" || !c.AccurateThumbnails {
		t.Fatal("standalone configuration does not match the installation profile")
	}
	if Defaults().SegmentDurationMS != 10000 || Defaults().HLSSkipGaps {
		t.Fatal("module defaults must be independent of the installation profile")
	}
	if c.Listen != "127.0.0.1:8889" || c.MediaRoot != "./media" || c.HLSSkipGaps {
		t.Fatal("unexpected standalone listener, media path or root gap policy")
	}
	seen := map[string]bool{}
	for _, loc := range c.Locations {
		x := loc.Config
		seen[loc.Prefix] = true
		switch loc.Prefix {
		case "/local/":
			if x.Mode != "local" || x.HLSSkipGaps {
				t.Fatal("unexpected local settings")
			}
		case "/remote/":
			if x.Mode != "remote" || !x.AllowDirectURL || x.HLSSkipGaps {
				t.Fatal("unexpected remote settings")
			}
		case "/mapped/":
			if x.Mode != "mapped" || x.MappingURL != "./mappings" || !x.Mapping.AllowAnyURL ||
				!x.AlignKeyframes || x.ManifestDurations != "accurate" || !x.HLSSkipGaps || x.HLSGapThresholdMS != 500 ||
				x.MetadataCacheBytes == nil || *x.MetadataCacheBytes != 256<<20 || x.MetadataCacheTTLSeconds != 31536000 ||
				x.SourceRevalidateSeconds != 60 {
				t.Fatal("unexpected mapped playback settings")
			}
		}
	}
	if !seen["/local/"] || !seen["/remote/"] || !seen["/mapped/"] {
		t.Fatal("missing standalone locations")
	}
	c, err = readSettings(t, `{
       "vod_mode":"remote","vod_upstream_location":"https://origin.example.test/media",
       "upstream_headers":{"Authorization":"private"},"upstream_extra_args":"tenant=test",
       "vod_segment_duration":4500,"vod_hls_absolute_index_urls":false,
       "vod_hls_segment_file_name_prefix":"chunk","vod_metadata_cache":999,
       "locations":[
         {"location":"/a/","vod":"dash","vod_upstream_location":"https://other.example.test/foo"},
         {"location":"/a/short/","vod":"hls","vod_mode":"local","alias":"video","vod_segment_duration":1000,
          "vod_hls_absolute_index_urls":"on","vod_hls_segment_file_name_prefix":"part","vod_metadata_cache":0},
         {"location":"/b/","vod":"none"},
         {"location":"/m/","vod_mode":"mapped","vod_upstream_location":"http://127.0.0.1:9999"}
       ]}`)
	if err != nil {
		t.Fatal(err)
	}
	short := c.Locations[0]
	if short.Prefix != "/a/short/" || short.Config.Mode != "local" || short.Config.MediaRoot != "video" || short.Config.RemoteURL != "" || short.Config.SegmentDurationMS != 1000 || !short.Config.URLs.IsAbsolute("hls", "index") || *short.Config.MetadataCacheBytes != 0 {
		t.Fatal(short)
	}
	for _, l := range c.Locations[1:] {
		x := l.Config
		if x.SegmentDurationMS != 4500 || x.URLs.Name("hls", "seg") != "chunk" || x.URLs.IsAbsolute("hls", "index") || *x.MetadataCacheBytes != 999 {
			t.Fatal("leaked location settings", l)
		}
		if l.Prefix != "/b/" && (len(x.UpstreamHeaders) > 0 || x.UpstreamExtraArgs != "") {
			t.Fatal("credentials crossed locations")
		}
		if l.Prefix == "/m/" && (x.RemoteURL != "" || x.MappingURL != "http://127.0.0.1:9999") {
			t.Fatal("mixed mapped and remote", x)
		}
	}
	t.Setenv("PORT", "17224")
	c, err = readSettings(t, `{"listen":"127.0.0.1:8900","locations":[{"location":"/a/","vod":"hls"}]}`)
	if err != nil || c.Listen != "127.0.0.1:17224" {
		t.Fatal(c, err)
	}
}

func TestInvalidStandaloneConfig(t *testing.T) {
	for _, data := range []string{
		"null", "[]", "{} {}", `{"vod":"weird"}`, `{"mode":"local","vod_mode":"remote"}`, `{"mode":"local","mode":"remote"}`,
		`{"alias":"x","media_root":"y"}`, `{"locations_only":true}`, `{"vod_status":"//foo"}`,
		`{"locations":null}`, `{"tls_key_file":"key"}`, `{"friendly_urls":true}`, `{"remote_url":"file:///secret"}`,
		`{"locations":[{"location":"/media/../a/"}]}`, `{"locations":[{"location":"/x/","listen":"127.0.0.1:12"}]}`,
		`{"locations":[{"location":"/x/"},{"location":"/x/"}]}`, `{"locations":[{"location":"/x/","bogus":1}]}`,
		`{"locations":[{"location":"/x/","vod_mode":"remote"}]}`, `{"locations":[{"location":"/x/","vod_mode":"mapped"}]}`,
		`{"locations":[{"location":"x","vod":"hls"}]}`, `{"locations":[{"vod":"hls"}]}`,
		`{"mapping":{"trusted_base_url":"http://private.example/files?token=x"}}`, `{"mapping":{"trusted_base_url":"http://user@localhost:8896/"}}`, `{"mapping":{"trusted_base_url":"file:///tmp"}}`, `{"mapping":{"trusted_base_url":"http://localhost/a/../b"}}`,
		`{"allow_direct_url":true,"remote_url":"https://origin.example.test/a?private=1"}`, strings.Repeat(" ", 1<<20) + "{}",
	} {
		if _, err := readSettings(t, data); err == nil {
			t.Fatalf("accepted invalid configuration %.100s", data)
		}
	}
}
