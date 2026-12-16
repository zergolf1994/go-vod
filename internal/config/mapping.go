package config

import (
	"encoding/json"
	"errors"
	"go-vod/internal/mapping"
	"go-vod/internal/source"
	"net/url"
	"strings"
)

// MappingOptions replaces C mapping templates with explicit JSON configuration.
type MappingOptions struct {
	AllowAnyURL         bool            `json:"allow_any_url"`
	TrustedBaseURL      string          `json:"trusted_base_url"`
	URL                 string          `json:"url"`
	PathResponsePrefix  *string         `json:"path_response_prefix"`
	PathResponsePostfix *string         `json:"path_response_postfix"`
	Override            json.RawMessage `json:"override"`
	ApplyDynamicMapping string          `json:"apply_dynamic_mapping"`
	DynamicCacheBytes   int64           `json:"dynamic_cache_bytes"`
	DynamicTTLSeconds   int             `json:"dynamic_ttl_seconds"`
}

// ValidateMappingAccess confines arbitrary media hosts to operator-owned files.
// Remote mapping APIs and clip hooks can supply paths independently of those files.
func (c Config) ValidateMappingAccess() error {
	if !c.Mapping.AllowAnyURL {
		return nil
	}
	if c.Mode != "mapped" || c.MappingURL == "" || strings.Contains(c.MappingURL, "://") || c.Mapping.URL != "" ||
		c.DynamicMappingURL != "" || c.SourceMappingURL != "" {
		return errors.New("mapping.allow_any_url requires a local mapping_url directory in mapped mode without remote mapping or clip hooks")
	}
	if c.Mapping.TrustedBaseURL != "" {
		return errors.New("mapping.allow_any_url and mapping.trusted_base_url cannot be combined")
	}
	return nil
}

func (c MappingOptions) Validate() error {
	if c.TrustedBaseURL != "" {
		u, err := url.Parse(c.TrustedBaseURL)
		if err != nil || u.ForceQuery || u.RawQuery != "" || source.ValidateDirectURL(c.TrustedBaseURL, c.TrustedBaseURL) != nil {
			return errors.New("mapping.trusted_base_url must be an HTTP(S) origin and optional path, without credentials, query or fragment")
		}
	}
	if c.URL != "" {
		u, err := url.Parse(c.URL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
			return errors.New("mapping.url must be a full HTTP(S) URL without userinfo")
		}
	}
	if _, err := mapping.DecodeDynamicMapping(c.ApplyDynamicMapping); err != nil {
		return err
	}
	if c.DynamicCacheBytes < 0 || c.DynamicTTLSeconds < 0 {
		return errors.New("dynamic mapping cache limits cannot be negative")
	}
	if len(c.Override) > 0 {
		var value map[string]json.RawMessage
		if err := json.Unmarshal(c.Override, &value); err != nil || value == nil {
			return errors.New("mapping override must be a JSON object")
		}
	}
	return nil
}
func (c MappingOptions) PathWrapper() (string, string) {
	prefix := `{"sequences":[{"clips":[{"type":"source","path":"`
	postfix := `"}]}]}`
	if c.PathResponsePrefix != nil {
		prefix = *c.PathResponsePrefix
	}
	if c.PathResponsePostfix != nil {
		postfix = *c.PathResponsePostfix
	}
	return prefix, postfix
}
