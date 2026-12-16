package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go-vod/internal/source"
	"io"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
)

// A Location is an immutable, fully resolved mount. Prefix includes the trailing
// slash. An empty protocol retains the first component of the public path.
type Location struct {
	Prefix string
	Config Config
}

var mountPrefix = regexp.MustCompile(`^/(?:[A-Za-z0-9._~-]+/)*$`)

func (c Config) validateServer() error {
	if c.InitialReadSize < 1 || c.InitialReadSize > source.MaxHTTPBufferSize || c.CacheBufferSize < 1 || c.CacheBufferSize > source.MaxHTTPBufferSize {
		return fmt.Errorf("vod_initial_read_size and vod_cache_buffer_size must each be 1..%d bytes", source.MaxHTTPBufferSize)
	}
	if err := c.Pools.Validate(); err != nil {
		return err
	}
	if c.NALThreshold < 0 {
		return errors.New("vod_min_single_nalu_per_frame_segment must be nonnegative")
	}
	if c.PerfZone != "" && !safeURLName.MatchString(c.PerfZone) {
		return errors.New("vod_performance_counters expects a zone name or off")
	}
	if err := c.ResponseHeaders.Validate(); err != nil {
		return err
	}
	if err := ValidateRedirectURL(c.RedirectSegmentsURL); err != nil {
		return err
	}
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		return errors.New("tls_cert_file and tls_key_file must be provided together")
	}
	if c.StatusPath != "" && (!strings.HasPrefix(c.StatusPath, "/") || c.StatusPath == "/" || c.StatusPath == "/health" || c.StatusPath == "/healthz" || path.Clean(c.StatusPath) != c.StatusPath || strings.ContainsAny(c.StatusPath, "?#\\ \r\n")) {
		return errors.New("vod_status must be an absolute endpoint path or an empty string")
	}
	switch c.Protocol {
	case "", "none", "mp4", "pd", "hls", "dash", "hds", "mss", "thumb", "sprite", "volume_map":
	default:
		return fmt.Errorf("unsupported vod protocol %q", c.Protocol)
	}
	if c.FriendlyURLs && (c.Mode != "mapped" || c.Protocol != "" || len(c.URLs.Names) != 0) {
		return errors.New("friendly_urls requires mapped mode, standard names and no fixed vod protocol")
	}
	if c.RemoteURL != "" && !isUpstreamURL(c.RemoteURL) {
		return errors.New("remote_url must be an HTTP(S) URL without userinfo or fragment")
	}
	if c.Mode == "mapped" && strings.Contains(c.MappingURL, "://") && !isUpstreamURL(c.MappingURL) {
		return errors.New("mapping_url must be a directory or HTTP(S) URL")
	}
	if err := c.ValidateMappingAccess(); err != nil {
		return err
	}
	if c.AllowDirectURL && c.RemoteURL != "" {
		u, _ := url.Parse(c.RemoteURL)
		if u.RawQuery != "" {
			return errors.New("allow_direct_url requires a remote_url without query credentials")
		}
	}
	return nil
}

type jsonScope map[string]json.RawMessage

// encoding/json normally keeps only the last duplicate. Duplicate settings can
// change source routing, so reject them before resolving aliases and inheritance.
func parseScope(raw []byte) (jsonScope, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, e := d.Token(); e != nil || t != json.Delim('{') {
		return nil, errors.New("expected one JSON object")
	}
	fields := jsonScope{}
	for d.More() {
		t, e := d.Token()
		if e != nil {
			return nil, e
		}
		key := t.(string)
		if key != strings.ToLower(key) {
			return nil, fmt.Errorf("use lower-case setting names, got %q", key)
		}
		if _, ok := fields[key]; ok {
			return nil, fmt.Errorf("duplicate setting %q", key)
		}
		var v json.RawMessage
		if e = d.Decode(&v); e != nil {
			return nil, e
		}
		fields[key] = v
	}
	if _, e := d.Token(); e != nil {
		return nil, e
	}
	if _, e := d.Token(); e != io.EOF {
		return nil, errors.New("expected one JSON object")
	}
	return fields, nil
}

func (v jsonScope) normalize() error {
	if raw, ok := v["alias"]; ok {
		if err := setDirective(v, "media_root", raw); err != nil {
			return fmt.Errorf("alias: %w", err)
		}
		delete(v, "alias")
	}
	return normalizeDirectives(v)
}

func (v jsonScope) apply(c *Config) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(c)
}

func loadFile(filename string) (Config, error) {
	var empty Config
	f, err := os.Open(filename)
	if err != nil {
		return empty, err
	}
	defer f.Close()
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return empty, err
	}
	if len(raw) > limit {
		return empty, errors.New("configuration exceeds 1 MiB")
	}
	root, err := parseScope(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}))
	if err != nil {
		return empty, fmt.Errorf("%s: %w", filename, err)
	}
	var blocks []json.RawMessage
	if v, ok := root["locations"]; ok {
		if err := json.Unmarshal(v, &blocks); err != nil || blocks == nil || len(blocks) > 128 {
			return empty, errors.New("locations must be an array of at most 128 entries")
		}
		delete(root, "locations")
	}
	drmBase := root["vod_drm_upstream_location"]
	if err := root.normalize(); err != nil {
		return empty, fmt.Errorf("%s: %w", filename, err)
	}
	c := Defaults()
	if err := root.apply(&c); err != nil {
		return empty, fmt.Errorf("%s: %w", filename, err)
	}
	if c, err = applyEnvironment(c); err != nil {
		return empty, fmt.Errorf("%s: %w", filename, err)
	}
	if c.LocationsOnly && len(blocks) == 0 {
		return empty, errors.New("locations_only requires at least one location")
	}
	seen := map[string]bool{}
	for i, raw := range blocks {
		loc, err := loadLocation(root, raw, drmBase)
		if err != nil {
			return empty, fmt.Errorf("%s locations[%d]: %w", filename, i, err)
		}
		if seen[loc.Prefix] {
			return empty, fmt.Errorf("duplicate location %q", loc.Prefix)
		}
		seen[loc.Prefix] = true
		c.Locations = append(c.Locations, loc)
	}
	sort.Slice(c.Locations, func(i, j int) bool { return len(c.Locations[i].Prefix) > len(c.Locations[j].Prefix) })
	return c, nil
}

func loadLocation(root jsonScope, raw []byte, drmBase json.RawMessage) (Location, error) {
	var loc Location
	v, err := parseScope(raw)
	if err != nil {
		return loc, err
	}
	if err := json.Unmarshal(v["location"], &loc.Prefix); err != nil || !mountPrefix.MatchString(loc.Prefix) ||
		loc.Prefix != "/" && path.Clean(loc.Prefix)+"/" != loc.Prefix {
		return loc, errors.New("location requires an absolute directory prefix such as /hls/")
	}
	delete(v, "location")
	for _, k := range []string{"listen", "max_concurrent_requests", "memory_limit_mib", "log_path", "log_level", "tls_cert_file", "tls_key_file", "vod_status", "locations", "locations_only"} {
		if _, ok := v[k]; ok {
			return loc, fmt.Errorf("%s is a server-only setting", k)
		}
	}
	if v["vod_upstream_location"] != nil && v["mode"] == nil && v["vod_mode"] == nil && root["mode"] != nil {
		v["mode"] = root["mode"]
	}
	inheritDRM(v, drmBase, root["drm_url"])
	if err := v.normalize(); err != nil {
		return loc, err
	}
	// Decode the parent afresh. Pointers and nested maps must not alias a sibling.
	child := Defaults()
	if err := root.apply(&child); err != nil {
		return loc, err
	}
	child.Protocol = ""
	child.LocationsOnly = false
	child.FriendlyURLs = false
	mode := child.Mode
	if raw, ok := v["mode"]; ok {
		if err := json.Unmarshal(raw, &mode); err != nil {
			return loc, err
		}
	}
	if mode != child.Mode {
		child.RemoteURL, child.MappingURL, child.Mapping.URL = "", "", ""
		child.UpstreamHeaders = nil
		child.UpstreamExtraArgs = ""
		child.AllowDirectURL = false
	}
	var nested jsonScope
	if raw := v["mapping"]; raw != nil {
		if err := json.Unmarshal(raw, &nested); err != nil {
			return loc, err
		}
	}
	if mode != child.Mode || v["mapping_url"] != nil || nested["url"] != nil {
		child.Mapping.AllowAnyURL = false
	}
	if v["remote_url"] != nil || v["mapping_url"] != nil || nested["url"] != nil || v["upstream_headers"] != nil {
		child.UpstreamHeaders = nil
		if v["upstream_extra_args"] == nil {
			child.UpstreamExtraArgs = ""
		}
		if v["mapping_url"] != nil {
			child.Mapping.URL = ""
		}
	}
	if err := v.apply(&child); err != nil {
		return loc, err
	}
	loc.Config, err = applyScopeEnvironment(child, v)
	return loc, err
}
