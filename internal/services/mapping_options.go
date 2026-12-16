package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go-vod/internal/mapping"
	"go-vod/internal/source"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

var ErrBadMapping = errors.New("bad mapping")
var ErrBadData = errors.New("bad media data")
var ErrBadRequest = errors.New("bad request")

func (e *Engine) fetchBytes(ctx context.Context, raw string, limit int64) ([]byte, error) {
	q, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range e.Config.UpstreamHeaders {
		q.Header.Set(k, v)
	}
	p, err := e.Client.Do(q)
	if err != nil {
		return nil, err
	}
	defer p.Body.Close()
	if p.StatusCode != http.StatusOK {
		return nil, &source.HTTPError{Status: p.StatusCode}
	}
	if p.ContentLength > limit {
		return nil, fmt.Errorf("%w: upstream body exceeds limit", &source.HTTPError{Status: 502})
	}
	data, err := io.ReadAll(io.LimitReader(p.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: upstream body exceeds limit", &source.HTTPError{Status: 502})
	}
	return data, nil
}

// Allow a private media subtree without changing how local relative paths resolve.
func (e *Engine) mappingBase() string {
	if base := e.Config.Mapping.TrustedBaseURL; base != "" {
		return base
	}
	return e.Config.RemoteURL
}

// mappedProxyPath replaces the sample nginx /proxy/<scheme>/<host>/...
// rewrite. Preserve the original escaping and signed query byte for byte.
// The caller uses the restricted media client for recognized paths.
func mappedProxyPath(name, trustedBase string, localAnyURL bool) (string, bool, error) {
	scheme, rest, ok := strings.Cut(strings.TrimPrefix(name, "/"), "/")
	raw := name
	if strings.HasPrefix(name, "/") && ok && (scheme == "http" || scheme == "https") {
		raw = scheme + "://" + rest
	} else if !localAnyURL || !(strings.HasPrefix(name, "http://") || strings.HasPrefix(name, "https://")) {
		return name, false, nil
	}
	var err error
	if localAnyURL {
		err = source.ValidateLocalMappingURL(raw)
	} else {
		err = source.ValidateDirectURL(raw, trustedBase)
	}
	if err != nil {
		return "", true, fmt.Errorf("%w: invalid or disallowed remote clip path", ErrBadMapping)
	}
	return raw, true, nil
}

func (e *Engine) decodeMapping(data []byte) (mapping.Set, error) {
	var s mapping.Set
	prefix, postfix := e.Config.Mapping.PathWrapper()
	raw := string(data)
	if len(raw) >= len(prefix)+len(postfix) && strings.HasPrefix(raw, prefix) && strings.HasSuffix(raw, postfix) {
		encoded := raw[len(prefix) : len(raw)-len(postfix)]
		// C's fast path permits JSON escapes but no raw quote inside the path.
		if !strings.Contains(encoded, `"`) {
			var p string
			if err := json.Unmarshal([]byte(`"`+encoded+`"`), &p); err != nil {
				return s, fmt.Errorf("%w: path wrapper", ErrBadMapping)
			}
			if p == "" {
				return s, os.ErrNotExist
			}
			data, _ = json.Marshal(mapping.Set{Sequences: []mapping.Sequence{{Clips: []mapping.Clip{{Type: "source", Path: p}}}}})
		}
	}
	if len(e.Config.Mapping.Override) > 0 {
		var err error
		data, err = mapping.Overlay(data, e.Config.Mapping.Override)
		if err != nil {
			return s, fmt.Errorf("%w: %v", ErrBadMapping, err)
		}
	}
	if int64(len(data)) > e.Config.MaxMappingBytes {
		return s, fmt.Errorf("%w: mapping exceeds limit", ErrBadMapping)
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("%w: %v", ErrBadMapping, err)
	}
	return s, nil
}

func (e *Engine) getHookJSON(ctx context.Context, raw string, out any) error {
	if e.Config.Mapping.DynamicTTLSeconds > 0 {
		if data, ok := e.DynamicMappings.Get(raw); ok {
			return json.Unmarshal(data, out)
		}
	}
	data, err := e.fetchBytes(ctx, raw, e.Config.MaxMappingBytes)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%w: %v", ErrBadMapping, err)
	}
	if e.Config.Mapping.DynamicTTLSeconds > 0 {
		e.DynamicMappings.Put(raw, data, int64(len(data)), time.Duration(e.Config.Mapping.DynamicTTLSeconds)*time.Second)
	}
	return nil
}
