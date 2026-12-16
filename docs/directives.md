# C directive compatibility inventory

The Go server runs on its own. Use JSON with `locations` for multiple URL prefixes on a single listener. Set both `tls_cert_file` and `tls_key_file` to serve HTTPS. NGINX is optional. The Go loader reads JSON and environment overrides, so migrate any nginx.conf variables, proxy policy, viewer authorization and rate limits separately. See the [Thai JSON guide](json-directives.md).

## Coverage

This table tracks all 124 directive names registered in the reference checkout, including conditional FFmpeg and thread options. The count measures accepted JSON settings. Wire behavior, timing and performance still depend on the implementation and media.

| JSON handling | Count | Scope |
|---|---:|---|
| Alias | 108 | C names translated by [directiveAliases](../internal/config/directives.go) into Go fields. Switches also accept `"on"` and `"off"`. |
| Native | 14 | Protocol, status, HTTP range reads, redirects, expiry and modification headers, CENC threshold, performance counters, output buffers and local open concurrency. |
| Conditional | 1 | `vod_drm_enabled` checks or clears the DRM URL. |
| Excluded | 1 | `vod_max_frames_size` affects a disabled input reader only. |

Sizes are integer bytes. Time values ending in `_ms` are integer milliseconds. HTTP expiry uses seconds or an interval such as `"1h30m"`. Specify each setting once per scope. Use a complete HTTP(S) URL for upstream locations. Go cache budgets apply per engine, with separate TTL settings. Cache names and nginx shared zones are not part of this JSON grammar.

**Implemented** means the described behavior is available in Go. **Partial** indicates a deliberate difference from C or a narrower scope. **Excluded** means the JSON loader rejects that key.


| C directive | Status | Go counterpart / precise limitation |
| --- | --- | --- |
| [`vod`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L852) | Implemented | `vod` selects the protocol for a location. Omit it to select by URL prefix. `none`, `pd` and `mp4` select progressive MP4. The other choices are `hls`, `dash`, `hds`, `mss`, `thumb`, `sprite` and `volume_map`. |
| [`vod_mode`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L859) | Implemented | `mode` accepts `local`, `remote` and `mapped`. Separate `locations` may use different modes on the same port. |
| [`vod_status`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L866) | Implemented | Server-wide status path, default `/vod_status`. An empty string disables it. XML is the default. Use `?format=prom` for Prometheus and `?reset=1` to reset statistics. |
| [`vod_multi_uri_suffix`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L874) | Implemented | `urls.multi_uri_suffix`. Canonical default `.urlset`. |
| [`vod_segment_duration`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L881) | Implemented | `segment_duration_ms`. |
| [`vod_live_window_duration`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L888) | Implemented | `live_window_ms`. |
| [`vod_bootstrap_segment_durations`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L895) | Implemented | `bootstrap_durations_ms`. |
| [`vod_align_segments_to_key_frames`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L902) | Implemented | `align_keyframes`. |
| [`vod_gop_look_ahead`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L909) | Implemented | `gop_look_ahead_ms` / `gop_look_behind_ms`. Thumbnail keyframe search windows, defaults 1000 / 10000 ms. |
| [`vod_gop_look_behind`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L916) | Implemented | `gop_look_ahead_ms` / `gop_look_behind_ms`. Thumbnail keyframe search windows, defaults 1000 / 10000 ms. |
| [`vod_segment_count_policy`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L923) | Implemented | `segment_count_policy`. |
| [`vod_manifest_duration_policy`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L930) | Implemented | `manifest_duration_policy (max/min)`. |
| [`vod_manifest_segment_durations_mode`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L937) | Implemented | `manifest_durations (estimate/accurate)`. |
| [`vod_force_playlist_type_vod`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L944) | Implemented | `force_playlist_type_vod`. |
| [`vod_force_continuous_timestamps`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L951) | Implemented | `continuous_timestamps`. |
| [`vod_force_sequence_index`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L958) | Implemented | `force_sequence_index`. Uses numeric output selectors while original mapping IDs remain available for request selection and DRM context. |
| [`vod_secret_key`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L965) | Implemented | `secret_key`. |
| [`vod_encryption_iv_seed`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L972) | Implemented | `encryption_iv_seed`. |
| [`vod_base_url`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L979) | Implemented | `base_url`. |
| [`vod_segments_base_url`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L986) | Implemented | `segments_base_url`. |
| [`vod_metadata_cache`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L994) | Implemented | `metadata_cache_bytes` optionally overrides the metadata budget. The default is half of `cache_bytes`, explicit zero disables storage. Each engine has a bounded LRU. |
| [`vod_response_cache`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1001) | Implemented | `response_cache_bytes` optionally overrides the VOD response budget. The default is 3/8 of `cache_bytes`, explicit zero disables storage. TTL uses `response_ttl_seconds`. Media and initialization segments bypass storage. Progressive MP4 streams directly. |
| [`vod_live_response_cache`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1008) | Implemented | Separate `live_response_cache_bytes` budget (default 8 MiB), `live_response_ttl_ms` (default zero: opt-in). TTL is capped by segment duration. Mapping/source/DRM/timeline identities prevent stale reuse. Only non-segment responses are eligible. Every segment GET triggers the applicable notifications. |
| [`vod_initial_read_size`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1015) | Partial | First HTTP Range request and retained metadata prefix, default 4096 bytes. Accepts 1 byte through 4 MiB per HTTP reader. Local files use direct ReaderAt access. |
| [`vod_max_metadata_size`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1022) | Implemented | `max_metadata_bytes`. |
| [`vod_max_frames_size`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1029) | Excluded | The C directive is declared, but its only consumer is the [unregistered input](../../vdohide/nginx-vod-module/ngx_http_vod_module.c#L255) for the [Matroska reader](../../vdohide/nginx-vod-module/vod/mkv/mkv_format.c#L2176). Go rejects this key. Use MP4 metadata, sample count and segment limits. |
| [`vod_max_frame_count`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1036) | Implemented | `max_frames`. |
| [`vod_segment_max_frame_count`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1043) | Implemented | `segment_max_frames`, default 65536 per track. Validated before segment muxing/encryption. |
| [`vod_cache_buffer_size`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1050) | Partial | HTTP range block size after the initial prefix, default 256 KiB. Accepts 1 byte through 4 MiB. Retains up to 16 blocks and at most 4 MiB of blocks per reader, in addition to the prefix. Large contiguous reads on versioned sources with blocks ≥256 KiB can bypass the block cache in batches of up to four ranges of max(1 MiB, block size) each. |
| [`vod_ignore_edit_list`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1057) | Implemented | `ignore_edit_list`. |
| [`vod_parse_hdlr_name`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1064) | Implemented | `parse_hdlr_name` / `parse_udta_name`. Source parser flags, default false. |
| [`vod_parse_udta_name`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1071) | Implemented | `parse_hdlr_name` / `parse_udta_name`. Source parser flags, default false. |
| [`vod_max_upstream_headers_size`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1079) | Implemented | `upstream_max_headers_bytes`, default 4096. Bounds HTTP upstream response headers. |
| [`vod_upstream_location`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1086) | Implemented | `mapping_url` in mapped mode. `remote_url` in remote mode. Full HTTP URLs replace nginx internal locations. |
| [`vod_remote_upstream_location`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1093) | Implemented | `remote_url` resolves mapped source paths. Absolute HTTP source paths work directly. |
| [`vod_upstream_extra_args`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1100) | Implemented | `upstream_extra_args`. |
| [`vod_mapping_cache`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1108) | Implemented | `mapping_cache_bytes` optionally overrides the mapping budget. The default is 1/8 of `cache_bytes`, explicit zero disables storage. TTL uses `mapping_ttl_seconds`. Setting `cache:false` bypasses caching. |
| [`vod_live_mapping_cache`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1115) | Implemented | `live_mapping_cache_bytes` optionally creates a separate live/event mapping cache. Explicit zero disables its storage, omission shares the ordinary mapping cache. `live_mapping_ttl_seconds` overrides the inherited one-second-capped TTL. Explicit zero disables stores. Independent status counters use `live_mapping_cache`. |
| [`vod_dynamic_mapping_cache`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1122) | Implemented | `mapping.dynamic_cache_bytes` (default 8 MiB) and `mapping.dynamic_ttl_seconds` (default zero: opt-in) bound a separate dynamic/source hook response cache. |
| [`vod_path_response_prefix`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1129) | Implemented | `mapping.path_response_prefix` / `mapping.path_response_postfix` extract a source path from a wrapped response. Omitted values use the C source-JSON wrapper. |
| [`vod_path_response_postfix`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1136) | Implemented | `mapping.path_response_prefix` / `mapping.path_response_postfix` extract a source path from a wrapped response. Omitted values use the C source-JSON wrapper. |
| [`vod_max_mapping_response_size`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1143) | Implemented | `max_mapping_bytes`. |
| [`vod_notification_uri`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1150) | Implemented | `notification_url`. |
| [`vod_dynamic_clip_map_uri`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1157) | Implemented | `dynamic_mapping_url`. |
| [`vod_source_clip_map_uri`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1164) | Implemented | `source_mapping_url`. |
| [`vod_redirect_segments_url`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1171) | Partial | Valid media segments can return 302 after source resolution and GET notifications. Configure a fixed HTTP(S) origin or an absolute path. Direct URL requests, playlists, init files, keys and progressive downloads bypass redirection. See [template constraints](json-directives.md#redirect). |
| [`vod_media_set_map_uri`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1178) | Implemented | `mapping.url` is a full HTTP(S) mapping URL template. `$vod_suburi` is substituted with URL-context escaping. |
| [`vod_apply_dynamic_mapping`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1185) | Implemented | `mapping.apply_dynamic_mapping` accepts the C compact dynamic-clip mapping grammar for segment requests. Manifests reject this setting, as in C. Supply a string. |
| [`vod_media_set_override_json`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1192) | Implemented | `mapping.override` recursively merges configured JSON objects and array entries into each upstream media set using the C overlay rules. |
| [`vod_fallback_upstream_location`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1200) | Implemented | `fallback_url` proxies the original VOD HTTP request when the primary source is absent. The upstream must serve VOD requests. |
| [`vod_proxy_header_name`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1207) | Implemented | `proxy_header_name` / `proxy_header_value` identify fallback proxy requests and prevent loops. Defaults `X-Kaltura-Proxy` / `dumpApiRequest`. Environment overrides use `VOD_PROXY_HEADER_NAME` / `VOD_PROXY_HEADER_VALUE`. |
| [`vod_proxy_header_value`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1214) | Implemented | `proxy_header_name` / `proxy_header_value` identify fallback proxy requests and prevent loops. Defaults `X-Kaltura-Proxy` / `dumpApiRequest`. Environment overrides use `VOD_PROXY_HEADER_NAME` / `VOD_PROXY_HEADER_VALUE`. |
| [`vod_expires`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1222) | Implemented | Set Expires and Cache-Control max-age for ordinary VOD responses, progressive MP4 and numbered segments including live segments. Direct URL requests and keys retain private, no-store. |
| [`vod_expires_live`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1229) | Implemented | Expiry for live responses outside the segment, progressive, thumbnail and time-dependent classes, including HLS master playlists. |
| [`vod_expires_live_time_dependent`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1236) | Implemented | Expiry for live HLS index, DASH manifest, HDS bootstrap and MSS manifest. An unset value preserves the existing cache policy. |
| [`vod_last_modified`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1244) | Implemented | Set an HTTP date at or after the Unix epoch for matching VOD MIME types, including segments. Live non-segment responses use current time when header policy is active. |
| [`vod_last_modified_types`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1251) | Implemented | Whitespace-separated string or array of MIME types to match `vod_last_modified`. `*` matches all. Set explicitly with the date. |
| [`vod_drm_enabled`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1260) | Partial | An explicit `on` accepts a configured or inherited endpoint. `off` clears the URL and can retain a fixed upstream for child locations. Supplying a URL without a switch still enables DRM. |
| [`vod_drm_single_key`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1267) | Implemented | `drm_single_key` defaults false. Licenses bind to original sequence source/ID. Enabling this option shares the original first sequence's info consistently across rendition requests. MSS retains the C same-key requirement. |
| [`vod_drm_clear_lead_segment_count`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1274) | Implemented | `clear_lead_segments` for DASH. This directive does not add an HDS clear lead in the C implementation. |
| [`vod_drm_max_info_length`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1281) | Implemented | `max_drm_info_bytes`, default 4096, maximum 1 MiB. |
| [`vod_drm_upstream_location`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1288) | Partial | Full HTTP(S) key-service endpoint or fixed base paired with `vod_drm_request_uri`. Child locations can reuse this base. Internal NGINX locations are unsupported. |
| [`vod_drm_info_cache`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1295) | Implemented | `drm_cache_bytes` (default 8 MiB), `drm_cache_ttl_seconds` (default 60, zero disables stores). Key changes invalidate encrypted response identities. No nginx shared-memory zone. |
| [`vod_drm_request_uri`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1302) | Partial | Full endpoint template alone, or a path beginning with a single slash appended to a local or inherited upstream base. The base path is preserved. Supports escaped `$vod_suburi`, `$vod_sequence_id`, `$vod_sequence_index` and `$vod_set_id` variables. See [DRM examples](json-directives.md#drm). |
| [`vod_min_single_nalu_per_frame_segment`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1309) | Partial | Optional one-based AVC CENC fast path for protected DASH and MSS segments at or beyond this number. Default zero keeps full NAL inspection. Payload validation rejects samples that contradict the single-slice assumption. |
| [`vod_clip_to_param_name`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1318) | Implemented | `urls.parameters.clipTo`. |
| [`vod_clip_from_param_name`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1325) | Implemented | `urls.parameters.clipFrom`. |
| [`vod_tracks_param_name`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1332) | Implemented | `urls.parameters.tracks`. |
| [`vod_time_shift_param_name`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1339) | Implemented | `urls.parameters.shift`. |
| [`vod_speed_param_name`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1346) | Implemented | `urls.parameters.speed`. |
| [`vod_lang_param_name`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1353) | Implemented | `urls.parameters.lang`. |
| [`vod_performance_counters`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1360) | Partial | Zone name or `off`. Locations sharing a name aggregate Go `resolve` and `render` timings in this process. Duration sums and maxima use microseconds. Cache hits bypass render. Global request counters remain enabled. |
| [`vod_output_buffer_pool`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1367) | Partial | `{"size":65536,"count":16}` enables lazy reuse for HTTP body copies including ranges. Per engine, size 1..4194304 bytes, count 1..4096, product at most 64 MiB. Both zero disable pooling. Exhaustion falls back to normal copies. This budget excludes muxer and response cache allocations. |
| [`vod_open_file_thread_pool`](../../vdohide/nginx-vod-module/ngx_http_vod_conf.c#L1375) | Partial | Numeric limit 0..4096 on concurrent local media open/stat operations per engine. Zero disables the limit. Queued calls respect cancellation. Active OS opens are synchronous. File handle lifetimes are independent. |
| [`vod_hds_absolute_manifest_urls`](../../vdohide/nginx-vod-module/ngx_http_vod_hds_commands.h#L3) | Implemented | `urls.absolute["hds"]` uses `base_url` or the current request origin when absolute. |
| [`vod_hds_manifest_file_name_prefix`](../../vdohide/nginx-vod-module/ngx_http_vod_hds_commands.h#L10) | Implemented | `urls.names["hds.manifest"]`. Request aliases and generated manifest URLs are rewritten together. |
| [`vod_hds_fragment_file_name_prefix`](../../vdohide/nginx-vod-module/ngx_http_vod_hds_commands.h#L17) | Implemented | `urls.names["hds.frag"]`. Request aliases and generated manifest URLs are rewritten together. |
| [`vod_hds_generate_moof_atom`](../../vdohide/nginx-vod-module/ngx_http_vod_hds_commands.h#L24) | Implemented | `hds_generate_moof`. |
| [`vod_dash_absolute_manifest_urls`](../../vdohide/nginx-vod-module/ngx_http_vod_dash_commands.h#L3) | Implemented | `urls.absolute["dash"]` uses `base_url` or the current request origin when absolute. |
| [`vod_dash_init_mp4_pssh`](../../vdohide/nginx-vod-module/ngx_http_vod_dash_commands.h#L10) | Implemented | `dash_init_pssh`, default true. Disabling it omits PSSH boxes from initialization responses without removing manifest DRM signaling. |
| [`vod_dash_manifest_file_name_prefix`](../../vdohide/nginx-vod-module/ngx_http_vod_dash_commands.h#L17) | Implemented | `urls.names["dash.manifest"]`. Request aliases and generated manifest URLs are rewritten together. |
| [`vod_dash_profiles`](../../vdohide/nginx-vod-module/ngx_http_vod_dash_commands.h#L24) | Implemented | `dash_profiles`. |
| [`vod_dash_init_file_name_prefix`](../../vdohide/nginx-vod-module/ngx_http_vod_dash_commands.h#L31) | Implemented | `urls.names["dash.init"]`. Request aliases and generated manifest URLs are rewritten together. |
| [`vod_dash_fragment_file_name_prefix`](../../vdohide/nginx-vod-module/ngx_http_vod_dash_commands.h#L38) | Implemented | `urls.names["dash.fragment"]`. Request aliases and generated manifest URLs are rewritten together. |
| [`vod_dash_subtitle_file_name_prefix`](../../vdohide/nginx-vod-module/ngx_http_vod_dash_commands.h#L45) | Implemented | `urls.names["dash.sub"]`. Request aliases and generated manifest URLs are rewritten together. |
| [`vod_dash_manifest_format`](../../vdohide/nginx-vod-module/ngx_http_vod_dash_commands.h#L52) | Implemented | `dash_manifest_format`. |
| [`vod_dash_subtitle_format`](../../vdohide/nginx-vod-module/ngx_http_vod_dash_commands.h#L59) | Implemented | `dash_subtitle_format`. |
| [`vod_dash_duplicate_bitrate_threshold`](../../vdohide/nginx-vod-module/ngx_http_vod_dash_commands.h#L66) | Implemented | `dash_duplicate_bitrate_threshold`, default 4096. |
| [`vod_dash_write_playready_kid`](../../vdohide/nginx-vod-module/ngx_http_vod_dash_commands.h#L73) | Implemented | `dash_write_playready_kid`. |
| [`vod_dash_use_base_url_tag`](../../vdohide/nginx-vod-module/ngx_http_vod_dash_commands.h#L80) | Implemented | `dash_use_base_url_tag`. |
| [`vod_thumb_file_name_prefix`](../../vdohide/nginx-vod-module/ngx_http_vod_thumb_commands.h#L3) | Implemented | `urls.names["thumb.thumb"]`. Request aliases and generated manifest URLs are rewritten together. |
| [`vod_thumb_accurate_positioning`](../../vdohide/nginx-vod-module/ngx_http_vod_thumb_commands.h#L10) | Implemented | `accurate_thumbnails`. |
| [`vod_sprite_file_name_prefix`](../../vdohide/nginx-vod-module/ngx_http_vod_sprite_commands.h#L3) | Implemented | `urls.names["sprite.sprite"]`. Request aliases and generated manifest URLs are rewritten together. |
| [`vod_sprite_cols`](../../vdohide/nginx-vod-module/ngx_http_vod_sprite_commands.h#L10) | Implemented | `sprite_columns`. |
| [`vod_sprite_rows`](../../vdohide/nginx-vod-module/ngx_http_vod_sprite_commands.h#L17) | Implemented | `sprite_rows`. |
| [`vod_sprite_interval`](../../vdohide/nginx-vod-module/ngx_http_vod_sprite_commands.h#L24) | Implemented | `sprite_interval_ms`. |
| [`vod_sprite_tile_width`](../../vdohide/nginx-vod-module/ngx_http_vod_sprite_commands.h#L31) | Implemented | `sprite_tile_width`. |
| [`vod_sprite_tile_height`](../../vdohide/nginx-vod-module/ngx_http_vod_sprite_commands.h#L38) | Implemented | `sprite_tile_height`. |
| [`vod_mss_manifest_file_name_prefix`](../../vdohide/nginx-vod-module/ngx_http_vod_mss_commands.h#L3) | Implemented | `urls.names["mss.manifest"]`. Request aliases and generated manifest URLs are rewritten together. |
| [`vod_mss_duplicate_bitrate_threshold`](../../vdohide/nginx-vod-module/ngx_http_vod_mss_commands.h#L10) | Implemented | `mss_duplicate_bitrate_threshold`, default 4096. |
| [`vod_hls_encryption_method`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L4) | Implemented | `encryption_method`. |
| [`vod_hls_encryption_key_file_name`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L11) | Implemented | `urls.names["hls.encryption"]`. Request aliases and generated manifest URLs are rewritten together. |
| [`vod_hls_encryption_key_uri`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L18) | Implemented | `encryption_key_uri`. |
| [`vod_hls_encryption_key_format`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L25) | Implemented | `encryption_key_format`. |
| [`vod_hls_encryption_key_format_versions`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L32) | Implemented | `encryption_key_format_versions`. |
| [`vod_hls_encryption_output_iv`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L39) | Implemented | `hls_encryption_output_iv`, default false. True writes explicit sequence-derived IVs for TS segments. Auto-derived fMP4 AES IVs are always advertised because the encrypted initialization segment requires a stable IV. |
| [`vod_hls_container_format`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L47) | Implemented | `hls_container` accepts `auto`, `mpegts` or `fmp4`. Automatic selection preserves explicit HE-AAC object types 5 and 29 in fMP4 to avoid unsupported ADTS headers. |
| [`vod_hls_absolute_master_urls`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L54) | Implemented | `urls.absolute["hls.master"]` uses `base_url` or the current request origin when absolute. |
| [`vod_hls_absolute_index_urls`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L61) | Implemented | `urls.absolute["hls.index"]` uses `base_url` or the current request origin when absolute. |
| [`vod_hls_absolute_iframe_urls`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L68) | Implemented | `urls.absolute["hls.iframes"]` uses `base_url` or the current request origin when absolute. |
| [`vod_hls_master_file_name_prefix`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L75) | Implemented | `urls.names["hls.master"]`. Request aliases and generated manifest URLs are rewritten together. |
| [`vod_hls_index_file_name_prefix`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L82) | Implemented | `urls.names["hls.index"]`. Request aliases and generated manifest URLs are rewritten together. |
| [`vod_hls_output_iframes_playlist`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L89) | Implemented | `iframes`. |
| [`vod_hls_iframes_file_name_prefix`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L96) | Implemented | `urls.names["hls.iframes"]`. Request aliases and generated manifest URLs are rewritten together. |
| [`vod_hls_segment_file_name_prefix`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L103) | Implemented | `urls.names["hls.seg"]`. Request aliases and generated manifest URLs are rewritten together. |
| [`vod_hls_init_file_name_prefix`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L110) | Implemented | `urls.names["hls.init"]`. Request aliases and generated manifest URLs are rewritten together. |
| [`vod_hls_mpegts_interleave_frames`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L117) | Partial | `hls_mpegts_interleave_frames`, default false. When enabled, TS audio frames can share a PES across DTS-interleaved packets. Grouping respects timestamp discontinuities and tighter PCR spacing for audio-only streams. |
| [`vod_hls_mpegts_align_frames`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L124) | Partial | `hls_mpegts_align_frames`, default true. Aligned output pads audio TS packet tails at frame boundaries. Disabled alignment permits the next audio frame in the group to fill the tail. Video retains the Go muxer's per-sample PES layout. |
| [`vod_hls_mpegts_output_id3_timestamps`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L131) | Implemented | `hls_mpegts_output_id3_timestamps`. ID3 includes source-timeline milliseconds and sequence ID when available. |
| [`vod_hls_mpegts_id3_data`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L138) | Implemented | `hls_mpegts_id3_data`. Supplies custom ID3 payload. |
| [`vod_hls_mpegts_align_pts`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L145) | Implemented | `hls_mpegts_align_pts`. |
| [`vod_hls_force_unmuxed_segments`](../../vdohide/nginx-vod-module/ngx_http_vod_hls_commands.h#L152) | Implemented | `hls_force_unmuxed`. |
| [`vod_volume_map_file_name_prefix`](../../vdohide/nginx-vod-module/ngx_http_vod_volume_map_commands.h#L3) | Implemented | `urls.names["volume_map.volume_map"]`. Request aliases and generated manifest URLs are rewritten together. |
| [`vod_volume_map_interval`](../../vdohide/nginx-vod-module/ngx_http_vod_volume_map_commands.h#L10) | Implemented | `volume_interval_ms`. |

Sprite defaults are 6 columns × 6 rows, 1000 ms, automatic width and 160 px height. URL image dimensions override configured tile dimensions. Volume interval defaults to 1000 ms. HLS force-unmuxed defaults false. `manifest_duration_policy` defaults `max` and accepts `min`. `VOD_MANIFEST_DURATION_POLICY` overrides it. Continuous-timestamp mode requires compatible clip codecs and removes inter-clip discontinuities. Force-VOD exposes the complete timeline and bypasses live availability/expiration.

For details see [configuration](../internal/config/config.go), [mapping/source orchestration](../internal/services/engine.go), [HTTP adapters](../internal/handlers/server.go), [legacy adapters](../internal/handlers/legacy.go), [HLS](../internal/packager/hls/hls.go), [DASH](../internal/packager/dash/dash.go). The C source links target the sibling checkout used for this port.
