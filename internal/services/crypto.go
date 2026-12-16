package services

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"go-vod/internal/drm"
	"go-vod/internal/mapping"
	"go-vod/internal/media"
	"go-vod/internal/source"
	"go-vod/internal/subtitles"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func urlEscape(s string) string { return url.QueryEscape(s) }

// Escape identifiers according to their URI component; a slash inside a clip
// id must not become an additional path component or inject query parameters.
func expandHook(raw string, values map[string]string) string {
	p, q, has := strings.Cut(raw, "?")
	for key, value := range values {
		p = strings.ReplaceAll(p, "$"+key, url.PathEscape(value))
		q = strings.ReplaceAll(q, "$"+key, url.QueryEscape(value))
	}
	if has {
		return p + "?" + q
	}
	return p
}
func decryptSource(m *media.Movie, c mapping.Clip) (*media.Movie, error) {
	k, err := base64.StdEncoding.DecodeString(c.EncryptionKey)
	if err != nil {
		return nil, err
	}
	return drm.DecryptMovie(m, k)
}
func (e *Engine) loadSubtitle(rd source.Reader, c mapping.Clip, format string, duration int64) (*media.Movie, error) {
	if rd.Size() > e.Config.MaxMetadataBytes {
		return nil, fmt.Errorf("subtitle exceeds limit")
	}
	b, err := io.ReadAll(io.NewSectionReader(rd, 0, rd.Size()))
	if err != nil {
		return nil, err
	}
	if c.EncryptionKey != "" && c.EncryptionScheme != "aes-cbc" {
		k, x := base64.StdEncoding.DecodeString(c.EncryptionKey)
		if x != nil {
			return nil, x
		}
		iv, x := base64.StdEncoding.DecodeString(c.EncryptionIV)
		if x != nil {
			return nil, x
		}
		b, err = drm.AES128Decrypt(b, k, iv)
		if err != nil {
			return nil, err
		}
	}
	d, err := subtitles.Parse(b, format)
	if err != nil {
		return nil, err
	}
	m := d.Movie("")
	to := c.ClipTo
	if duration > 0 {
		to = minPositive(to, c.ClipFrom+duration)
	}
	if c.ClipFrom > 0 || to > 0 {
		return media.Clip(m, c.ClipFrom, to)
	}
	return m, nil
}

type DRMContext struct {
	Source, SequenceID, SetID string
	SequenceIndex             int
}

func (c DRMContext) variables() map[string]string {
	id := c.SequenceID
	if id == "" {
		id = c.Source
	}
	return map[string]string{"vod_suburi": c.Source, "vod_sequence_id": id, "vod_sequence_index": strconv.Itoa(c.SequenceIndex), "vod_set_id": c.SetID}
}

// FMP4IV supplies the stable whole-segment AES IV needed by encrypted init
// sections when a DRM provider does not supply an explicit IV.
func (e *Engine) FMP4IV(req mapping.Request, r *Result, sequence int) []byte {
	c := r.DRMContexts[sequence]
	if c.Source == "" {
		c.Source = req.Source
	}
	seed := e.Config.EncryptionIVSeed
	if seed == "" {
		seed = e.Config.SecretKey
	}
	if seed == "" {
		seed = c.Source
		if r.Mapping != nil && sequence > 0 && sequence <= len(r.Mapping.Sequences) {
			clips := r.Mapping.Sequences[sequence-1].Clips
			if len(clips) > 0 && clips[0].Type == "source" && clips[0].Path != "" {
				seed = clips[0].Path
			}
		}
	} else {
		for key, value := range c.variables() {
			seed = strings.ReplaceAll(seed, "$"+key, value)
		}
	}
	return drm.DeriveFMP4IV(seed)
}

// ResolveDRM binds licenses to original sequences before response-cache lookup.
// The identity contains only a digest, so rotated keys cannot reuse old output.
func (e *Engine) ResolveDRM(ctx context.Context, req mapping.Request, r *Result) error {
	if e.Config.DRMURL == "" && (e.Config.EncryptionMethod == "" || e.Config.EncryptionMethod == "none") {
		return nil
	}
	if len(r.DRMInfos) == len(r.Set.Sequences) {
		return nil
	}
	infos := make([]drm.Info, len(r.Set.Sequences))
	for i, seq := range r.Set.Sequences {
		index := seq.Index
		if index == 0 {
			index = i + 1
		}
		if e.Config.DRMSingleKey {
			for n := range r.DRMContexts {
				if n < index {
					index = n
				}
			}
		}
		c, ok := r.DRMContexts[index]
		if !ok {
			c = DRMContext{Source: req.Source, SequenceID: seq.ID, SequenceIndex: index}
			if r.Mapping != nil {
				c.SetID = r.Mapping.ID
			}
		}
		info, err := e.drmForContext(ctx, c)
		if err != nil {
			return err
		}
		infos[i] = info
	}
	r.DRMInfos = infos
	r.addIdentity(infos)
	return nil
}
func (e *Engine) DRM(ctx context.Context, req mapping.Request) (drm.Info, error) {
	index := 1
	if len(req.Files) > 0 {
		index = req.Files[0]
	}
	return e.drmForContext(ctx, DRMContext{Source: req.Source, SequenceIndex: index})
}
func (e *Engine) drmForContext(ctx context.Context, c DRMContext) (drm.Info, error) {
	vars := c.variables()
	if e.Config.DRMURL != "" {
		raw := expandHook(e.Config.DRMURL, vars)
		headerData, _ := json.Marshal(e.Config.UpstreamHeaders)
		key := fmt.Sprintf("%x", sha256.Sum256(append([]byte(raw+"\x00"), headerData...)))
		infos, hit := e.DRMCache.Get(key)
		if !hit {
			release, err := e.metadataLock(ctx, "drm:"+key)
			if err != nil {
				return drm.Info{}, err
			}
			defer release()
			infos, hit = e.DRMCache.Get(key)
			if !hit {
				var data json.RawMessage
				if err = e.getJSONLimited(ctx, raw, &data, e.Config.MaxDRMInfoBytes); err != nil {
					return drm.Info{}, err
				}
				infos, err = drm.ParseInfo(data)
				if err != nil {
					return drm.Info{}, fmt.Errorf("%w: DRM response: %v", ErrBadMapping, err)
				}
				if e.Config.DRMCacheTTLSeconds > 0 {
					e.DRMCache.Put(key, infos, int64(len(data)), time.Duration(e.Config.DRMCacheTTLSeconds)*time.Second)
				}
			}
		}
		i := 0
		if len(infos) > 1 {
			i = c.SequenceIndex - 1
			if i < 0 || i >= len(infos) {
				return drm.Info{}, fmt.Errorf("%w: DRM response has no original sequence %d", ErrBadMapping, c.SequenceIndex)
			}
		}
		return infos[i], nil
	}
	expand := func(value string) string {
		for key, v := range vars {
			value = strings.ReplaceAll(value, "$"+key, v)
		}
		return value
	}
	seed := expand(e.Config.SecretKey)
	if seed == "" {
		seed = c.Source
	}
	ivseed := expand(e.Config.EncryptionIVSeed)
	if ivseed == "" {
		ivseed = seed
	}
	return drm.Info{Key: drm.DeriveKey(seed), IV: drm.DeriveFMP4IV(ivseed), KeyID: drm.DeriveKey("kid:" + seed)}, nil
}
