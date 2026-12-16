package config

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	MaxConcurrentRequests int   `json:"max_concurrent_requests"`
	MemoryLimitMiB        int64 `json:"memory_limit_mib"`
	ResponseHeaders
	Pools
	NALThreshold                  int               `json:"vod_min_single_nalu_per_frame_segment"`
	TSAlignFrames                 bool              `json:"hls_mpegts_align_frames"`
	TSInterleaveFrames            bool              `json:"hls_mpegts_interleave_frames"`
	PerfZone                      string            `json:"vod_performance_counters"`
	InitialReadSize               int64             `json:"vod_initial_read_size"`
	CacheBufferSize               int64             `json:"vod_cache_buffer_size"`
	Locations                     []Location        `json:"-"`
	Protocol                      string            `json:"vod"`
	StatusPath                    string            `json:"vod_status"`
	LocationsOnly                 bool              `json:"locations_only"`
	AllowDirectURL                bool              `json:"allow_direct_url"`
	FriendlyURLs                  bool              `json:"friendly_urls"`
	TLSCertFile                   string            `json:"tls_cert_file"`
	TLSKeyFile                    string            `json:"tls_key_file"`
	RedirectSegmentsURL           string            `json:"vod_redirect_segments_url"`
	URLs                          URLConfig         `json:"urls"`
	Mapping                       MappingOptions    `json:"mapping"`
	Listen                        string            `json:"listen"`
	Mode                          string            `json:"mode"`
	MediaRoot                     string            `json:"media_root"`
	MappingURL                    string            `json:"mapping_url"`
	RemoteURL                     string            `json:"remote_url"`
	FallbackURL                   string            `json:"fallback_url"`
	ProxyHeaderName               string            `json:"proxy_header_name"`
	ProxyHeaderValue              string            `json:"proxy_header_value"`
	DynamicMappingURL             string            `json:"dynamic_mapping_url"`
	SourceMappingURL              string            `json:"source_mapping_url"`
	NotificationURL               string            `json:"notification_url"`
	UpstreamHeaders               map[string]string `json:"upstream_headers"`
	UpstreamExtraArgs             string            `json:"upstream_extra_args"`
	SegmentDurationMS             int64             `json:"segment_duration_ms"`
	BootstrapDurationsMS          []int64           `json:"bootstrap_durations_ms"`
	SegmentCountPolicy            string            `json:"segment_count_policy"`
	ManifestDurations             string            `json:"manifest_durations"`
	ManifestDurationPolicy        string            `json:"manifest_duration_policy"`
	AlignKeyframes                bool              `json:"align_keyframes"`
	GOPLookAheadMS                int64             `json:"gop_look_ahead_ms"`
	GOPLookBehindMS               int64             `json:"gop_look_behind_ms"`
	ForceSequenceIndex            bool              `json:"force_sequence_index"`
	ContinuousTimestamps          bool              `json:"continuous_timestamps"`
	ForcePlaylistTypeVOD          bool              `json:"force_playlist_type_vod"`
	IgnoreEditList                bool              `json:"ignore_edit_list"`
	ParseHDLRName                 bool              `json:"parse_hdlr_name"`
	ParseUDTAName                 bool              `json:"parse_udta_name"`
	HLSSkipGaps                   bool              `json:"hls_skip_gaps"`
	HLSGapThresholdMS             int64             `json:"hls_gap_threshold_ms"`
	HLSContainer                  string            `json:"hls_container"`
	HLSForceUnmuxed               bool              `json:"hls_force_unmuxed"`
	HLSEncryptionOutputIV         bool              `json:"hls_encryption_output_iv"`
	HLSMPEGTSOutputID3Timestamps  bool              `json:"hls_mpegts_output_id3_timestamps"`
	HLSMPEGTSID3Data              string            `json:"hls_mpegts_id3_data"`
	HLSMPEGTSAlignPTS             bool              `json:"hls_mpegts_align_pts"`
	DASHSubtitleFormat            string            `json:"dash_subtitle_format"`
	DASHManifestFormat            string            `json:"dash_manifest_format"`
	DASHProfiles                  string            `json:"dash_profiles"`
	DASHInitPSSH                  bool              `json:"dash_init_pssh"`
	DASHDuplicateBitrateThreshold uint64            `json:"dash_duplicate_bitrate_threshold"`
	MSSDuplicateBitrateThreshold  uint64            `json:"mss_duplicate_bitrate_threshold"`
	DASHWritePlayReadyKID         bool              `json:"dash_write_playready_kid"`
	DASHUseBaseURLTag             bool              `json:"dash_use_base_url_tag"`
	HDSGenerateMoof               bool              `json:"hds_generate_moof"`
	IFrames                       bool              `json:"iframes"`
	AccurateThumbnails            bool              `json:"accurate_thumbnails"`
	SpriteColumns                 int               `json:"sprite_columns"`
	SpriteRows                    int               `json:"sprite_rows"`
	SpriteIntervalMS              int64             `json:"sprite_interval_ms"`
	SpriteTileWidth               int               `json:"sprite_tile_width"`
	SpriteTileHeight              int               `json:"sprite_tile_height"`
	VolumeIntervalMS              int64             `json:"volume_interval_ms"`
	LiveWindowMS                  int64             `json:"live_window_ms"`
	BaseURL                       string            `json:"base_url"`
	SegmentsBaseURL               string            `json:"segments_base_url"`
	HTTPTimeoutSeconds            int               `json:"http_timeout_seconds"`
	UpstreamMaxHeadersBytes       int64             `json:"upstream_max_headers_bytes"`
	RequestTimeoutSeconds         int               `json:"request_timeout_seconds"`
	MaxMetadataBytes              int64             `json:"max_metadata_bytes"`
	MaxMappingBytes               int64             `json:"max_mapping_bytes"`
	MaxFrames                     int               `json:"max_frames"`
	MaxIndexBytes                 int64             `json:"max_index_bytes"`
	SegmentMaxFrames              int               `json:"segment_max_frames"`
	CacheBytes                    int64             `json:"cache_bytes"`
	MetadataCacheTTLSeconds       int64             `json:"metadata_cache_ttl_seconds"`
	SourceRevalidateSeconds       int64             `json:"source_revalidate_seconds"`
	MetadataCacheBytes            *int64            `json:"metadata_cache_bytes,omitempty"`
	MappingCacheBytes             *int64            `json:"mapping_cache_bytes,omitempty"`
	LiveMappingCacheBytes         *int64            `json:"live_mapping_cache_bytes,omitempty"`
	LiveMappingTTLSeconds         *int              `json:"live_mapping_ttl_seconds,omitempty"`
	ResponseCacheBytes            *int64            `json:"response_cache_bytes,omitempty"`
	LiveResponseCacheBytes        int64             `json:"live_response_cache_bytes"`
	LiveResponseTTLMS             int64             `json:"live_response_ttl_ms"`
	MappingTTLSeconds             int               `json:"mapping_ttl_seconds"`
	ResponseTTLSeconds            int               `json:"response_ttl_seconds"`
	LogPath                       string            `json:"log_path"`
	LogLevel                      string            `json:"log_level"`
	FFmpegPath                    string            `json:"ffmpeg_path"`
	Transforms                    bool              `json:"transforms"`
	TransformWorkers              int               `json:"transform_workers"`
	TransformTimeoutSeconds       int               `json:"transform_timeout_seconds"`
	AACEncoder                    string            `json:"aac_encoder"`
	TempDir                       string            `json:"temp_dir"`
	EncryptionMethod              string            `json:"encryption_method"`
	SecretKey                     string            `json:"secret_key"`
	EncryptionIVSeed              string            `json:"encryption_iv_seed"`
	EncryptionKeyURI              string            `json:"encryption_key_uri"`
	EncryptionKeyFormat           string            `json:"encryption_key_format"`
	EncryptionKeyFormatVersions   string            `json:"encryption_key_format_versions"`
	DRMURL                        string            `json:"drm_url"`
	DRMSingleKey                  bool              `json:"drm_single_key"`
	DRMCacheBytes                 int64             `json:"drm_cache_bytes"`
	DRMCacheTTLSeconds            int               `json:"drm_cache_ttl_seconds"`
	MaxDRMInfoBytes               int64             `json:"max_drm_info_bytes"`
	ClearLeadSegments             int               `json:"clear_lead_segments"`
	CORSOrigin                    string            `json:"cors_origin"`
	MaxResponseBytes              int64             `json:"max_response_bytes"`
}

func Defaults() Config {
	return Config{
		MaxConcurrentRequests: 8, MemoryLimitMiB: 1024, LogLevel: "info", StatusPath: "/vod_status", TSAlignFrames: true, HLSMPEGTSAlignPTS: true, InitialReadSize: 4096, CacheBufferSize: 256 << 10,
		Mapping:         MappingOptions{DynamicCacheBytes: 8 << 20},
		ProxyHeaderName: "X-Kaltura-Proxy", ProxyHeaderValue: "dumpApiRequest",
		Listen: "127.0.0.1:8889", Mode: "local", MediaRoot: ".", SegmentDurationMS: 10000,
		SegmentCountPolicy: "last_short", ManifestDurations: "estimate", ManifestDurationPolicy: "max", HLSContainer: "auto", HLSGapThresholdMS: 500, IFrames: true,
		DASHSubtitleFormat: "webvtt", DASHManifestFormat: "segmenttimeline", DASHProfiles: "urn:mpeg:dash:profile:isoff-main:2011", HDSGenerateMoof: true,
		DASHInitPSSH:       true,
		AccurateThumbnails: true, LiveWindowMS: 30000, HTTPTimeoutSeconds: 30, RequestTimeoutSeconds: 300,
		SpriteColumns: 6, SpriteRows: 6, SpriteIntervalMS: 1000, SpriteTileHeight: 160, VolumeIntervalMS: 1000,
		MaxMetadataBytes: 128 << 20, MaxMappingBytes: 1 << 20, MaxFrames: 4_000_000, MaxIndexBytes: 768 << 20, CacheBytes: 128 << 20,
		MetadataCacheTTLSeconds: 21600, MappingTTLSeconds: 60, ResponseTTLSeconds: 60, FFmpegPath: "ffmpeg", TransformWorkers: 2,
		TransformTimeoutSeconds: 120, AACEncoder: "aac", ClearLeadSegments: 1, MaxResponseBytes: 128 << 20,
		DRMCacheBytes: 8 << 20, DRMCacheTTLSeconds: 60, MaxDRMInfoBytes: 4096,
		GOPLookAheadMS: 1000, GOPLookBehindMS: 10000, SegmentMaxFrames: 65536,
		DASHDuplicateBitrateThreshold: 4096, MSSDuplicateBitrateThreshold: 4096,
		UpstreamMaxHeadersBytes: 4096,
		LiveResponseCacheBytes:  8 << 20,
	}
}

// Load applies defaults, an optional JSON file, then process environment. Dotenv
// supplies missing environment keys only; it never overrides process variables.
func Load(path string) (Config, error) {
	c := Defaults()
	if err := loadDotEnv(".env"); err != nil {
		return c, err
	}
	if path == "" {
		return applyEnvironment(c)
	}
	return loadFile(path)
}

func applyEnvironment(c Config) (Config, error) { return applyScopeEnvironment(c, nil) }
func applyScopeEnvironment(c Config, location jsonScope) (Config, error) {
	if mode, ok := os.LookupEnv("VOD_MODE"); ok && location["mode"] == nil {
		c.Mode = mode
	}
	for key, p := range map[string]*string{"LISTEN": &c.Listen, "MEDIA_ROOT": &c.MediaRoot, "MAPPING_URL": &c.MappingURL, "REMOTE_URL": &c.RemoteURL, "FFMPEG_PATH": &c.FFmpegPath, "LOG_PATH": &c.LogPath, "DRM_URL": &c.DRMURL, "VOD_SECRET_KEY": &c.SecretKey, "TEMP_DIR": &c.TempDir, "VOD_PROXY_HEADER_NAME": &c.ProxyHeaderName, "VOD_PROXY_HEADER_VALUE": &c.ProxyHeaderValue} {
		// Never collapse explicit per-location source selections to one
		// environment-provided origin. Environment values still override
		// root settings and fill settings inherited by child locations.
		if location != nil {
			if (key == "MEDIA_ROOT" && location["media_root"] != nil) ||
				(key == "MAPPING_URL" && location["mapping_url"] != nil) ||
				(key == "REMOTE_URL" && (location["remote_url"] != nil || c.Mode == "local" || (c.Mode == "mapped" && location["mode"] != nil))) ||
				(key == "DRM_URL" && location["drm_url"] != nil) {
				continue
			}
		}
		if s, ok := os.LookupEnv(key); ok {
			*p = s
		}
	}
	if value, ok := os.LookupEnv("VOD_MANIFEST_DURATION_POLICY"); ok {
		c.ManifestDurationPolicy = value
	}
	if s := os.Getenv("PORT"); s != "" {
		n, e := strconv.Atoi(s)
		if e != nil || n < 1 || n > 65535 {
			return c, errors.New("invalid PORT")
		}
		c.Listen = fmt.Sprintf("127.0.0.1:%d", n)
	}
	if s := os.Getenv("LOG_LEVEL"); s != "" {
		c.LogLevel = strings.ToLower(s)
	}
	if s := os.Getenv("VOD_TRANSFORMS"); s != "" {
		v, e := strconv.ParseBool(s)
		if e != nil {
			return c, e
		}
		c.Transforms = v
	}
	if s := os.Getenv("VOD_HLS_SKIP_GAPS"); s != "" {
		v, err := strconv.ParseBool(s)
		if err != nil {
			return c, fmt.Errorf("VOD_HLS_SKIP_GAPS: %w", err)
		}
		c.HLSSkipGaps = v
	}
	if s := os.Getenv("VOD_HLS_GAP_THRESHOLD_MS"); s != "" {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return c, fmt.Errorf("VOD_HLS_GAP_THRESHOLD_MS: %w", err)
		}
		c.HLSGapThresholdMS = v
	}
	return c, c.Validate()
}

func (c Config) Validate() error {
	if c.MaxConcurrentRequests < 1 || c.MaxConcurrentRequests > 65536 {
		return errors.New("max_concurrent_requests must be 1..65536")
	}
	if c.MemoryLimitMiB < 64 || c.MemoryLimitMiB > 1048576 {
		return errors.New("memory_limit_mib must be 64..1048576")
	}
	if err := c.validateServer(); err != nil {
		return err
	}
	if c.LogLevel != "debug" && c.LogLevel != "info" && c.LogLevel != "warn" && c.LogLevel != "error" {
		return errors.New("log_level must be debug, info, warn or error")
	}
	if !validHeaderName(c.ProxyHeaderName) || !validHeaderValue(c.ProxyHeaderValue) {
		return errors.New("invalid proxy_header_name or proxy_header_value")
	}
	for _, limit := range []*int64{c.MetadataCacheBytes, c.MappingCacheBytes, c.LiveMappingCacheBytes, c.ResponseCacheBytes} {
		if limit != nil && *limit < 0 {
			return errors.New("cache byte overrides cannot be negative")
		}
	}
	const maxTTLSeconds = (1<<63 - 1) / 1_000_000_000
	for name, seconds := range map[string]int64{
		"metadata_cache_ttl_seconds": c.MetadataCacheTTLSeconds,
		"source_revalidate_seconds":  c.SourceRevalidateSeconds,
	} {
		if seconds < 0 || seconds > maxTTLSeconds {
			return fmt.Errorf("%s must be between 0 and %d seconds", name, maxTTLSeconds)
		}
	}
	if c.LiveMappingTTLSeconds != nil && *c.LiveMappingTTLSeconds < 0 {
		return errors.New("live_mapping_ttl_seconds cannot be negative")
	}
	if c.LiveResponseCacheBytes < 0 || c.LiveResponseTTLMS < 0 || c.LiveResponseTTLMS > 600000 {
		return errors.New("invalid live response cache size or TTL")
	}
	if err := c.URLs.Validate(); err != nil {
		return err
	}
	if err := c.Mapping.Validate(); err != nil {
		return err
	}
	if c.UpstreamMaxHeadersBytes < 1 {
		return errors.New("upstream_max_headers_bytes must be positive")
	}
	if c.DRMCacheBytes < 1 || c.DRMCacheTTLSeconds < 0 || c.MaxDRMInfoBytes < 1 || c.MaxDRMInfoBytes > 1<<20 {
		return errors.New("invalid DRM cache or response limits")
	}
	if c.GOPLookAheadMS < 0 || c.GOPLookBehindMS < 0 || c.SegmentMaxFrames < 1 {
		return errors.New("invalid GOP window or segment frame limit")
	}
	_, port, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("invalid listen address: %w", err)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return errors.New("listen port must be 1..65535")
	}
	if c.MappingTTLSeconds < 0 || c.ResponseTTLSeconds < 0 || c.ClearLeadSegments < 0 || c.LiveWindowMS < 0 {
		return errors.New("cache TTLs, clear_lead_segments and live_window_ms cannot be negative")
	}
	if c.DASHSubtitleFormat != "webvtt" && c.DASHSubtitleFormat != "smpte-tt" {
		return errors.New("invalid dash_subtitle_format")
	}
	if c.DASHManifestFormat != "segmenttimeline" && c.DASHManifestFormat != "segmenttemplate" && c.DASHManifestFormat != "segmentlist" {
		return errors.New("invalid dash_manifest_format")
	}
	if c.Mode != "local" && c.Mode != "remote" && c.Mode != "mapped" {
		return errors.New("mode must be local, remote or mapped")
	}
	if c.Mode == "mapped" && c.MappingURL == "" && c.Mapping.URL == "" {
		return errors.New("mapped mode requires mapping_url")
	}
	if c.Mode == "remote" && c.RemoteURL == "" && !c.AllowDirectURL {
		return errors.New("remote mode requires remote_url")
	}
	if c.SegmentDurationMS < 500 || c.SegmentDurationMS > 600000 {
		return errors.New("segment_duration_ms must be 500..600000")
	}
	for _, n := range c.BootstrapDurationsMS {
		if n < 500 || n > 600000 {
			return errors.New("bootstrap durations must be 500..600000")
		}
	}
	if c.SegmentCountPolicy != "last_short" && c.SegmentCountPolicy != "last_long" && c.SegmentCountPolicy != "last_rounded" {
		return errors.New("invalid segment_count_policy")
	}
	if c.ManifestDurations != "estimate" && c.ManifestDurations != "accurate" {
		return errors.New("invalid manifest_durations")
	}
	if c.ManifestDurationPolicy != "min" && c.ManifestDurationPolicy != "max" {
		return errors.New("manifest_duration_policy must be min or max")
	}
	if c.HLSGapThresholdMS < 100 || c.HLSGapThresholdMS > 60000 {
		return errors.New("vod_hls_gap_threshold_ms must be 100..60000")
	}
	if c.HLSContainer != "auto" && c.HLSContainer != "mpegts" && c.HLSContainer != "fmp4" {
		return errors.New("invalid hls_container")
	}
	if c.SpriteColumns < 1 || c.SpriteColumns > 64 || c.SpriteRows < 1 || c.SpriteRows > 64 || c.SpriteIntervalMS < 1 || c.SpriteIntervalMS > 86400000 || c.VolumeIntervalMS < 1 || c.VolumeIntervalMS > 86400000 || c.SpriteTileWidth < 0 || c.SpriteTileHeight < 0 || c.SpriteTileWidth > 16384 || c.SpriteTileHeight > 16384 {
		return errors.New("invalid sprite geometry or transform interval")
	}
	if c.HTTPTimeoutSeconds <= 0 || c.RequestTimeoutSeconds <= 0 || c.TransformTimeoutSeconds <= 0 || c.TransformWorkers < 1 {
		return errors.New("timeouts and transform_workers must be positive")
	}
	if c.HTTPTimeoutSeconds > 86400 || c.RequestTimeoutSeconds > 86400 || c.TransformTimeoutSeconds > 86400 {
		return errors.New("timeouts cannot exceed one day")
	}
	if c.MaxIndexBytes < 192 || c.MaxIndexBytes > 1<<40 {
		return errors.New("max_index_bytes must be 192 bytes through 1 TiB")
	}
	if c.CacheBytes > 1<<40 {
		return errors.New("cache_bytes cannot exceed 1 TiB")
	}
	if c.MaxMetadataBytes < 4096 || c.MaxMappingBytes < 1 || c.MaxFrames < 1 || c.CacheBytes < 1 || c.MaxResponseBytes < 1 {
		return errors.New("resource limits must be positive")
	}
	if c.EncryptionMethod != "" && c.EncryptionMethod != "none" && c.EncryptionMethod != "aes-128" && c.EncryptionMethod != "sample-aes" && c.EncryptionMethod != "sample-aes-cenc" {
		return errors.New("invalid encryption_method")
	}
	if c.EncryptionMethod != "" && c.EncryptionMethod != "none" && c.SecretKey == "" && c.DRMURL == "" {
		return errors.New("encryption requires secret_key or drm_url")
	}
	if c.AACEncoder != "aac" && c.AACEncoder != "libfdk_aac" {
		return errors.New("aac_encoder must be aac or libfdk_aac")
	}
	return nil
}

func loadDotEnv(path string) error {
	f, e := os.Open(path)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return errors.New("invalid .env assignment")
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) > 1 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if _, exists := os.LookupEnv(k); !exists {
			if e = os.Setenv(k, v); e != nil {
				return e
			}
		}
	}
	return s.Err()
}
