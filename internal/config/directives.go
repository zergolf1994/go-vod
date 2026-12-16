package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
)

// A slash separates JSON objects. Dots inside names such as hls.master are
// literal map keys. Only register C directives with a matching Go setting.
type directiveKind uint8

const (
	nativeValue directiveKind = iota
	switchValue
	upstreamURL
	bootstrapList
)

type directiveAlias struct {
	name, target string
	kind         directiveKind
}

var directiveAliases = []directiveAlias{
	{"vod_mode", "mode", nativeValue},
	{"vod_multi_uri_suffix", "urls/multi_uri_suffix", nativeValue},
	{"vod_segment_duration", "segment_duration_ms", nativeValue},
	{"vod_live_window_duration", "live_window_ms", nativeValue},
	{"vod_bootstrap_segment_durations", "bootstrap_durations_ms", bootstrapList},
	{"vod_align_segments_to_key_frames", "align_keyframes", switchValue},
	{"vod_gop_look_ahead", "gop_look_ahead_ms", nativeValue},
	{"vod_gop_look_behind", "gop_look_behind_ms", nativeValue},
	{"vod_segment_count_policy", "segment_count_policy", nativeValue},
	{"vod_manifest_duration_policy", "manifest_duration_policy", nativeValue},
	{"vod_manifest_segment_durations_mode", "manifest_durations", nativeValue},
	{"vod_force_playlist_type_vod", "force_playlist_type_vod", switchValue},
	{"vod_force_continuous_timestamps", "continuous_timestamps", switchValue},
	{"vod_force_sequence_index", "force_sequence_index", switchValue},
	{"vod_secret_key", "secret_key", nativeValue},
	{"vod_encryption_iv_seed", "encryption_iv_seed", nativeValue},
	{"vod_base_url", "base_url", nativeValue},
	{"vod_segments_base_url", "segments_base_url", nativeValue},
	{"vod_metadata_cache", "metadata_cache_bytes", nativeValue},
	{"vod_response_cache", "response_cache_bytes", nativeValue},
	{"vod_live_response_cache", "live_response_cache_bytes", nativeValue},
	{"vod_max_metadata_size", "max_metadata_bytes", nativeValue},
	{"vod_max_frame_count", "max_frames", nativeValue},
	{"vod_segment_max_frame_count", "segment_max_frames", nativeValue},
	{"vod_ignore_edit_list", "ignore_edit_list", switchValue},
	{"vod_parse_hdlr_name", "parse_hdlr_name", switchValue},
	{"vod_parse_udta_name", "parse_udta_name", switchValue},
	{"vod_max_upstream_headers_size", "upstream_max_headers_bytes", nativeValue},

	// Mode is normalized first, so this base URL also works in mapped mode.
	{"vod_upstream_location", "remote_url", upstreamURL},
	{"vod_remote_upstream_location", "remote_url", upstreamURL},
	{"vod_upstream_extra_args", "upstream_extra_args", nativeValue},
	{"vod_mapping_cache", "mapping_cache_bytes", nativeValue},
	{"vod_live_mapping_cache", "live_mapping_cache_bytes", nativeValue},
	{"vod_dynamic_mapping_cache", "mapping/dynamic_cache_bytes", nativeValue},
	{"vod_path_response_prefix", "mapping/path_response_prefix", nativeValue},
	{"vod_path_response_postfix", "mapping/path_response_postfix", nativeValue},
	{"vod_max_mapping_response_size", "max_mapping_bytes", nativeValue},
	{"vod_notification_uri", "notification_url", upstreamURL},
	{"vod_dynamic_clip_map_uri", "dynamic_mapping_url", upstreamURL},
	{"vod_source_clip_map_uri", "source_mapping_url", upstreamURL},
	{"vod_media_set_map_uri", "mapping/url", upstreamURL},
	{"vod_apply_dynamic_mapping", "mapping/apply_dynamic_mapping", nativeValue},
	{"vod_media_set_override_json", "mapping/override", nativeValue},
	{"vod_fallback_upstream_location", "fallback_url", upstreamURL},
	{"vod_proxy_header_name", "proxy_header_name", nativeValue},
	{"vod_proxy_header_value", "proxy_header_value", nativeValue},

	{"vod_drm_single_key", "drm_single_key", switchValue},
	{"vod_drm_clear_lead_segment_count", "clear_lead_segments", nativeValue},
	{"vod_drm_max_info_length", "max_drm_info_bytes", nativeValue},
	{"vod_drm_upstream_location", "drm_url", upstreamURL},
	{"vod_drm_info_cache", "drm_cache_bytes", nativeValue},
	{"vod_drm_request_uri", "drm_url", upstreamURL},
	{"vod_clip_to_param_name", "urls/parameters/clipTo", nativeValue},
	{"vod_clip_from_param_name", "urls/parameters/clipFrom", nativeValue},
	{"vod_tracks_param_name", "urls/parameters/tracks", nativeValue},
	{"vod_time_shift_param_name", "urls/parameters/shift", nativeValue},
	{"vod_speed_param_name", "urls/parameters/speed", nativeValue},
	{"vod_lang_param_name", "urls/parameters/lang", nativeValue},

	{"vod_hds_absolute_manifest_urls", "urls/absolute/hds", switchValue},
	{"vod_hds_manifest_file_name_prefix", "urls/names/hds.manifest", nativeValue},
	{"vod_hds_fragment_file_name_prefix", "urls/names/hds.frag", nativeValue},
	{"vod_hds_generate_moof_atom", "hds_generate_moof", switchValue},
	{"vod_dash_absolute_manifest_urls", "urls/absolute/dash", switchValue},
	{"vod_dash_init_mp4_pssh", "dash_init_pssh", switchValue},
	{"vod_dash_manifest_file_name_prefix", "urls/names/dash.manifest", nativeValue},
	{"vod_dash_profiles", "dash_profiles", nativeValue},
	{"vod_dash_init_file_name_prefix", "urls/names/dash.init", nativeValue},
	{"vod_dash_fragment_file_name_prefix", "urls/names/dash.fragment", nativeValue},
	{"vod_dash_subtitle_file_name_prefix", "urls/names/dash.sub", nativeValue},
	{"vod_dash_manifest_format", "dash_manifest_format", nativeValue},
	{"vod_dash_subtitle_format", "dash_subtitle_format", nativeValue},
	{"vod_dash_duplicate_bitrate_threshold", "dash_duplicate_bitrate_threshold", nativeValue},
	{"vod_dash_write_playready_kid", "dash_write_playready_kid", switchValue},
	{"vod_dash_use_base_url_tag", "dash_use_base_url_tag", switchValue},
	{"vod_mss_manifest_file_name_prefix", "urls/names/mss.manifest", nativeValue},
	{"vod_mss_duplicate_bitrate_threshold", "mss_duplicate_bitrate_threshold", nativeValue},

	{"vod_thumb_file_name_prefix", "urls/names/thumb.thumb", nativeValue},
	{"vod_thumb_accurate_positioning", "accurate_thumbnails", switchValue},
	{"vod_sprite_file_name_prefix", "urls/names/sprite.sprite", nativeValue},
	{"vod_sprite_cols", "sprite_columns", nativeValue},
	{"vod_sprite_rows", "sprite_rows", nativeValue},
	{"vod_sprite_interval", "sprite_interval_ms", nativeValue},
	{"vod_sprite_tile_width", "sprite_tile_width", nativeValue},
	{"vod_sprite_tile_height", "sprite_tile_height", nativeValue},
	{"vod_volume_map_file_name_prefix", "urls/names/volume_map.volume_map", nativeValue},
	{"vod_volume_map_interval", "volume_interval_ms", nativeValue},

	{"vod_hls_encryption_method", "encryption_method", nativeValue},
	{"vod_hls_encryption_key_file_name", "urls/names/hls.encryption", nativeValue},
	{"vod_hls_encryption_key_uri", "encryption_key_uri", nativeValue},
	{"vod_hls_encryption_key_format", "encryption_key_format", nativeValue},
	{"vod_hls_encryption_key_format_versions", "encryption_key_format_versions", nativeValue},
	{"vod_hls_encryption_output_iv", "hls_encryption_output_iv", switchValue},
	{"vod_hls_container_format", "hls_container", nativeValue},
	{"vod_hls_absolute_master_urls", "urls/absolute/hls.master", switchValue},
	{"vod_hls_absolute_index_urls", "urls/absolute/hls.index", switchValue},
	{"vod_hls_absolute_iframe_urls", "urls/absolute/hls.iframes", switchValue},
	{"vod_hls_master_file_name_prefix", "urls/names/hls.master", nativeValue},
	{"vod_hls_index_file_name_prefix", "urls/names/hls.index", nativeValue},
	{"vod_hls_output_iframes_playlist", "iframes", switchValue},
	{"vod_hls_iframes_file_name_prefix", "urls/names/hls.iframes", nativeValue},
	{"vod_hls_segment_file_name_prefix", "urls/names/hls.seg", nativeValue},
	{"vod_hls_init_file_name_prefix", "urls/names/hls.init", nativeValue},
	{"vod_hls_mpegts_output_id3_timestamps", "hls_mpegts_output_id3_timestamps", switchValue},
	{"vod_hls_mpegts_id3_data", "hls_mpegts_id3_data", nativeValue},
	{"vod_hls_mpegts_align_pts", "hls_mpegts_align_pts", switchValue},
	{"vod_hls_mpegts_align_frames", "hls_mpegts_align_frames", switchValue},
	{"vod_hls_mpegts_interleave_frames", "hls_mpegts_interleave_frames", switchValue},
	{"vod_hls_force_unmuxed_segments", "hls_force_unmuxed", switchValue},
}

// Go-only extensions share the same JSON conversion and conflict checks
// but are not directives of the original NGINX module.
var jsonDirectiveAliases = append(directiveAliases,
	directiveAlias{"vod_hls_skip_gaps", "hls_skip_gaps", switchValue},
	directiveAlias{"vod_hls_gap_threshold_ms", "hls_gap_threshold_ms", nativeValue},
)

// Keep the upstream separate from the resolved endpoint. A location can
// replace the request URI without nesting it under the parent's request path.
func inheritDRM(v jsonScope, base, endpoint json.RawMessage) {
	if v["drm_url"] != nil || v["vod_drm_upstream_location"] != nil {
		return
	}
	if raw := v["vod_drm_request_uri"]; raw != nil {
		var uri string
		if json.Unmarshal(raw, &uri) == nil && strings.HasPrefix(uri, "/") && base != nil {
			v["vod_drm_upstream_location"] = base
		}
	} else if enabled, err := directiveSwitch(v["vod_drm_enabled"]); err == nil && string(enabled) == "true" {
		if endpoint != nil && string(endpoint) != "\"\"" {
			v["drm_url"] = endpoint
		} else if base != nil {
			v["vod_drm_upstream_location"] = base
		}
	}
}

func validDRMEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || strings.ContainsAny(u.Host, "$%") || strings.HasSuffix(u.Host, ":") ||
		strings.ContainsAny(raw, "#\\ \r\n\t") || strings.ContainsAny(u.Path, "\\\r\n\x00") {
		return false
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return false
		}
	}
	return true
}

func normalizeDRMPair(v jsonScope) error {
	upstream, request := v["vod_drm_upstream_location"], v["vod_drm_request_uri"]
	if upstream == nil || request == nil {
		return nil
	}
	var base, uri string
	if json.Unmarshal(upstream, &base) != nil || !validDRMEndpoint(base) || strings.ContainsAny(base, "$?") {
		return fmt.Errorf("vod_drm_upstream_location must be a fixed HTTP(S) base URL without a query when combined with vod_drm_request_uri")
	}
	if json.Unmarshal(request, &uri) != nil || !strings.HasPrefix(uri, "/") || strings.ContainsAny(uri, "#\\ \r\n\t") {
		return fmt.Errorf("vod_drm_request_uri must start with a single slash when combined with vod_drm_upstream_location")
	}
	u, err := url.ParseRequestURI(uri)
	if err != nil || u.Host != "" || u.IsAbs() || strings.HasPrefix(u.Path, "//") ||
		strings.ContainsAny(u.Path, "%\\\r\n\x00") || strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") ||
		path.Clean(u.Path) != strings.TrimSuffix(u.Path, "/") && u.Path != "/" {
		return fmt.Errorf("invalid path in vod_drm_request_uri")
	}
	// Preserve percent escaping and variables for context-aware expansion by
	// the DRM service. Do not resolve /path against the origin root.
	v["vod_drm_request_uri"], _ = json.Marshal(strings.TrimSuffix(base, "/") + uri)
	delete(v, "vod_drm_upstream_location")
	return nil
}

// normalizeDirectives converts one configuration scope before defaults or
// inherited settings are applied. Keep unmatched keys for strict JSON decoding.
func normalizeDirectives(values map[string]json.RawMessage) error {
	if err := normalizeDRMPair(values); err != nil {
		return err
	}
	// A fixed base can be declared for child locations while DRM is off
	// here. An explicit endpoint and an explicit off remain a conflict.
	if enabled, err := directiveSwitch(values["vod_drm_enabled"]); err == nil && string(enabled) == "false" && values["vod_drm_upstream_location"] != nil {
		var base string
		if json.Unmarshal(values["vod_drm_upstream_location"], &base) != nil || !validDRMEndpoint(base) || strings.ContainsAny(base, "$?") {
			return fmt.Errorf("vod_drm_upstream_location must be a fixed HTTP(S) base URL when DRM is off")
		}
		delete(values, "vod_drm_upstream_location")
	}
	for _, rule := range jsonDirectiveAliases {
		raw, exists := values[rule.name]
		if !exists {
			continue
		}
		target := rule.target
		if rule.name == "vod_upstream_location" {
			var mode string
			if err := json.Unmarshal(values["mode"], &mode); err != nil || (mode != "remote" && mode != "mapped") {
				return fmt.Errorf("%s requires vod_mode or mode set to remote or mapped", rule.name)
			}
			if mode == "mapped" {
				target = "mapping_url"
			}
		}
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 || string(raw) == "null" {
			return fmt.Errorf("%s requires a value", rule.name)
		}
		switch rule.kind {
		case switchValue:
			value, err := directiveSwitch(raw)
			if err != nil {
				return fmt.Errorf("%s: %w", rule.name, err)
			}
			raw = value
		case upstreamURL:
			var s string
			if err := json.Unmarshal(raw, &s); err != nil || !isUpstreamURL(s) {
				return fmt.Errorf("%s requires a full HTTP(S) URL without userinfo or fragment", rule.name)
			}
		case bootstrapList:
			if raw[0] != '[' {
				raw = append(append(json.RawMessage{'['}, raw...), ']')
			}
		}
		if err := setDirective(values, target, raw); err != nil {
			return fmt.Errorf("%s (%s): %w", rule.name, strings.ReplaceAll(target, "/", "."), err)
		}
		delete(values, rule.name)
	}
	if raw, ok := values["drm_url"]; ok {
		var endpoint string
		if json.Unmarshal(raw, &endpoint) != nil || string(raw) == "null" || (endpoint != "" && !validDRMEndpoint(endpoint)) {
			return fmt.Errorf("drm_url requires a fixed HTTP(S) origin without userinfo or fragment")
		}
	}
	if raw, ok := values["vod_drm_enabled"]; ok {
		enabled, err := directiveSwitch(raw)
		if err != nil {
			return fmt.Errorf("vod_drm_enabled: %w", err)
		}
		if string(enabled) == "true" {
			var drmURL string
			if err := json.Unmarshal(values["drm_url"], &drmURL); err != nil || !isUpstreamURL(drmURL) {
				return fmt.Errorf("vod_drm_enabled on requires a configured or inherited DRM URL")
			}
		} else if err := setDirective(values, "drm_url", json.RawMessage("\"\"")); err != nil {
			return fmt.Errorf("vod_drm_enabled off conflicts with drm_url")
		}
		delete(values, "vod_drm_enabled")
	}
	return nil
}

func isUpstreamURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func directiveSwitch(raw json.RawMessage) (json.RawMessage, error) {
	switch strings.ToLower(string(bytes.TrimSpace(raw))) {
	case "true", "\"on\"":
		return json.RawMessage("true"), nil
	case "false", "\"off\"":
		return json.RawMessage("false"), nil
	default:
		return nil, fmt.Errorf("expected true, false, \"on\" or \"off\"")
	}
}

// Unmarshal only the affected branches, preserving siblings including large
// integers in a mapping override. No JSON numbers pass through float64.
func setDirective(values map[string]json.RawMessage, target string, value json.RawMessage) error {
	key, rest, nested := strings.Cut(target, "/")
	for existing := range values {
		if existing != key && strings.EqualFold(existing, key) {
			return fmt.Errorf("conflicting spelling %q", existing)
		}
	}
	if !nested {
		if _, exists := values[key]; exists {
			return fmt.Errorf("setting already specified")
		}
		values[key] = value
		return nil
	}
	child := make(map[string]json.RawMessage)
	if existing, ok := values[key]; ok {
		if err := json.Unmarshal(existing, &child); err != nil || child == nil {
			return fmt.Errorf("%s must be a JSON object", key)
		}
	}
	if err := setDirective(child, rest, value); err != nil {
		return err
	}
	data, err := json.Marshal(child)
	if err != nil {
		return err
	}
	values[key] = data
	return nil
}
