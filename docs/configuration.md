# Configuration and migration

Start with `config.json` next to the binary. See the [Thai guide](manual.th.md) and [C directive matrix](directives.md). JSON values override
defaults, process environment overrides JSON, and `.env` supplies only missing
environment values. Explicit location modes, roots and source URLs take priority over inherited settings. `--check` validates configuration and all enabled FFmpeg
encoders, filters, demuxers and muxers. It does not contact your mapping/DRM
servers or prove access to every source. `transforms:false` leaves ordinary
packaging independent of FFmpeg.

## Remote clips in mapped mode

An HTTP mapping API and local JSON files can both return clips using the original
`/http/host/path` or `/https/host/path` proxy convention. Public destinations use
standard ports and the restricted range reader. To permit a private media subtree,
set `mapping.trusted_base_url` in that mapped location. This does not turn bare
relative file paths into HTTP requests. The shorthand uses no upstream credentials
or redirects. Explicit `sourceType: file` keeps a path local. Full HTTP URLs and
trusted mapping files retain their existing behavior by default.

For an operator-controlled local mapping directory, `"mapping":{"allow_any_url":true}`
permits arbitrary HTTP(S) hosts and ports in both full and shorthand clip URLs.
Both forms then use a separate client with no redirects, proxies, userinfo or
upstream credentials. Keep write access to the mapping directory private. This
setting grants access to internal services. It is disabled by default, cannot be
combined with `trusted_base_url`, remote mapping APIs or dynamic/source hooks,
and has no effect on player-supplied URLs. See the [Thai examples](manual.th.md).

## VOD cache settings

Set `metadata_cache_ttl_seconds` per location for idle expiration in RAM. The default is 21600 seconds. Use 31536000 for a year or zero for size-based LRU alone. A new source version uses a new key regardless of the idle interval. A process restart clears this index.

Go-VOD serves media, subtitle fragments and initialization segments on demand. They bypass both response caches, including live playback. Only the current request uses the source range buffer. A repeat request for a remote media segment reads its bytes from the origin again. Cache-Control headers still apply to downstream clients and CDNs.

Remove `prefetch_segments`, `segment_disk_cache_dir`, `segment_disk_cache_bytes` and `segment_disk_cache_ttl_seconds` from older configuration files before upgrading. The server leaves existing disk files alone.

For static HLS file mappings, `source_revalidate_seconds` sets a fixed window for reusing the initial version probe. It defaults to zero. A version change may take up to this interval to appear in cached metadata or playlists. Payload range reads still check the source version.

## Selected advanced settings

This example changes URL spelling, mapping behavior and cache allocation. Merge
only the settings you need into your deployment configuration:

```json
{
  "mode":"mapped",
  "urls": {
    "names": {"hls.master":"video", "hls.index":"playlist", "hls.seg":"chunk"},
    "parameters": {"clipFrom":"from", "clipTo":"to"},
    "multi_uri_suffix":".urlset",
    "absolute": {"hls.master":true, "hls.index":true, "hls.iframes":false, "dash":true, "hds":false}
  },
  "mapping": {
    "url":"http://127.0.0.1:8888/lookup?source=$vod_suburi",
    "override":{"cache":true},
    "dynamic_cache_bytes":8388608,
    "dynamic_ttl_seconds":60
  },
  "metadata_cache_bytes":67108864,
  "mapping_cache_bytes":16777216,
  "response_cache_bytes":50331648,
  "live_mapping_cache_bytes":8388608,
  "live_mapping_ttl_seconds":1,
  "live_response_cache_bytes":8388608,
  "live_response_ttl_ms":500,
  "log_level":"info"
}
```

All URL name keys are `protocol.canonical-prefix`; see `internal/config/urls.go`
and the directive table for accepted keys. Aliases apply both to requests and generated
manifest links. Public NGINX `video.m3u8`/`v-N.jpeg` rewrites can remain unchanged
when retaining canonical internal URLs. Configuring an explicit encryption-key
URI does not rename that external URI.

`mapping.path_response_prefix` and `mapping.path_response_postfix` support legacy
path wrappers. For example `"PATH["` and `"]"` accept `PATH[movie.mp4]`.
Overrides follow C's recursive object merge: arrays of objects merge by index,
retaining untouched entries; scalar arrays replace completely. Integers retain
their precision. `mapping.apply_dynamic_mapping` accepts C's compact serialized
dynamic mapping on media requests; manifest requests reject nonempty mappings.
Use `dynamic_mapping_url` / `source_mapping_url` for ordinary dynamic JSON hooks.

Omitted `metadata_cache_bytes`, `mapping_cache_bytes`, and `response_cache_bytes`
inherit 1/2, 1/8, and 3/8 of `cache_bytes`; explicit zero disables their storage.
Live response caching has its own budget and defaults disabled through a zero
`live_response_ttl_ms`; enabled TTL is capped to the segment duration. Omitted
`live_mapping_cache_bytes` shares the ordinary mapping store; an explicit value
creates a separate budget, including zero to disable live mapping storage.
Omitted `live_mapping_ttl_seconds` inherits `mapping_ttl_seconds` capped at one
second. An explicit live TTL overrides that cap, and zero disables stores.

## DRM and transforms

`drm_url` consumes the existing key service; supported substitutions include
`$vod_suburi`, `$vod_sequence_id`, `$vod_sequence_index`, and `$vod_set_id`.
They refer to the original requested source, mapping sequence ID (falling back
to the source), original one-based sequence index, and media-set JSON `id`.
`$vod_set_id` is empty when the mapping has no ID. Values are escaped for their
path or query component in `drm_url`.

`drm_single_key:false` preserves per-sequence keys. `true` deliberately reuses
the original first sequence's key. MSS requires a shared key across renditions,
as in C. Routine request logs omit DRM key material. Cache identities include a
digest so a newly resolved key cannot reuse an old encrypted body. DRM cache lifetime is explicit
(`drm_cache_ttl_seconds`); use zero for immediate upstream revalidation.

For HLS derived-key encryption, `secret_key` is an input to C-compatible MD5 key
derivation, not a hexadecimal raw AES key. Supply secrets through `VOD_SECRET_KEY`.
`encryption_iv_seed`, `encryption_key_uri`, key format and format versions retain
their separate meanings. `hls_encryption_output_iv` defaults false; explicit
sequence IVs are emitted per segment when enabled. AES fMP4 advertises an auto-derived stable
IV even when this option is false, and encrypts its initialization too. When a
DRM provider supplies an explicit IV, enable `hls_encryption_output_iv` to include
that IV in the playlist. `dash_init_pssh` defaults true.

`aac_encoder` selects `aac` or `libfdk_aac`. `ffmpeg_path` names an executable,
not a shell command. `transform_workers`, deadlines, byte/pixel limits and
temporary output limits bound jobs. Thumbnail sizing honors VUI sample aspect
ratio and container pasp fallback; sprite geometry retains the original C rules.

## Fallback and deployment

`fallback_url` is another VOD server, not a raw media bucket. Missing local or
mapped sources forward the original URI, query, GET/HEAD method and Range header
to that server; remote mode does not use fallback. The default
`X-Kaltura-Proxy: dumpApiRequest` header prevents proxy loops;
`proxy_header_name`/`proxy_header_value` can match an existing deployment.

Set `tls_cert_file` plus `tls_key_file` for HTTPS. Configure `vod_redirect_segments_url`,
`vod_expires` and `vod_last_modified` with `vod_last_modified_types` as needed.
Access control and rate limits need a separate deployment policy.
`base_url` should contain the externally correct origin/path when the internal
request Host does not represent the public URL. Forwarded headers are not
implicitly trusted to rewrite origins.

Run Go on a spare loopback port first. Compare the same mapping IDs, playlists,
seek behavior and encrypted player sessions. After validation, stop only the old
VOD listener and bind Go to its port. A mapping API is only needed when explicitly configured. Rollback consists
of stopping Go and restarting that listener. This implementation task does not
modify the running production proxy or listeners.

On Linux, `install.sh` installs a systemd unit. On Windows and macOS, the binary
runs directly in the foreground; use Task Scheduler or launchd if required.
Send Ctrl+C/SIGTERM for graceful shutdown. JSON logs include request elapsed
time and response size/cache hits for buffered packaging requests, plus failures;
`log_level` accepts debug/info/warn/error. Progressive and fallback responses
contribute status counters without emitting the same successful-request log.
