package services

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go-vod/internal/cache"
	"go-vod/internal/config"
	"go-vod/internal/drm"
	"go-vod/internal/mapping"
	"go-vod/internal/media"
	"go-vod/internal/segmenter"
	"go-vod/internal/source"
	"go-vod/internal/subtitles"
	"go-vod/internal/transform"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"
)

type Engine struct {
	Config          config.Config
	Client          *http.Client
	directClient    *http.Client
	mappedClient    *http.Client
	openPool        *source.OpenPool
	Probes          *source.ProbeCache
	Transforms      *transform.Backend
	Metadata        *cache.Cache[*indexedMovie]
	largeParse      chan struct{}
	Mappings        *cache.Cache[*mapping.Set]
	LiveMappings    *cache.Cache[*mapping.Set]
	Responses       *cache.Cache[Response]
	LiveResponses   *cache.Cache[Response]
	DRMCache        *cache.Cache[[]drm.Info]
	DynamicMappings *cache.Cache[[]byte]
	gateMu          sync.Mutex
	gates           map[string]*metadataGate
}
type metadataGate struct {
	token chan struct{}
	users int
}
type Response struct {
	Body        []byte
	ContentType string
}
type Result struct {
	DynamicClips     map[string]mapping.Clip
	ResolvedDynamic  map[string]mapping.Clip
	DynamicUsed      map[string]bool
	DRMContexts      map[int]DRMContext
	DRMInfos         []drm.Info // selected sequence order; contains private key material
	Set              *media.MediaSet
	Mapping          *mapping.Set
	Segments         [][]media.Segment
	ManifestSegments [][]media.Segment
	SegmentOptions   []segmenter.Options
	closers          []func()
	readOnly         bool
	sourceIndex      *indexedMovie
	Request          mapping.Request
	Identity         string
	Cacheable        bool
	StaticVOD        bool
	Notifications    []mapping.Notification
}

func (r *Result) Close() {
	for i := len(r.closers) - 1; i >= 0; i-- {
		r.closers[i]()
	}
	r.closers = nil
}
func (r *Result) addIdentity(v any) {
	data, _ := json.Marshal(v)
	sum := sha256.Sum256(data)
	r.Identity += "|" + hex.EncodeToString(sum[:])
}
func New(c config.Config) (*Engine, error) {
	if err := c.ValidateMappingAccess(); err != nil {
		return nil, err
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConns = 128
	t.MaxIdleConnsPerHost = 32
	t.ResponseHeaderTimeout = time.Duration(c.HTTPTimeoutSeconds) * time.Second
	t.DisableCompression = true
	t.MaxResponseHeaderBytes = c.UpstreamMaxHeadersBytes
	budget := func(value *int64, fallback int64) int64 {
		if value != nil {
			return *value
		}
		return fallback
	}
	e := &Engine{Config: c, Client: &http.Client{Transport: t, Timeout: time.Duration(c.HTTPTimeoutSeconds) * time.Second}, largeParse: make(chan struct{}, 1), Metadata: cache.New[*indexedMovie](budget(c.MetadataCacheBytes, c.CacheBytes/2)), Mappings: cache.New[*mapping.Set](budget(c.MappingCacheBytes, c.CacheBytes/8)), Responses: cache.New[Response](budget(c.ResponseCacheBytes, c.CacheBytes*3/8)), LiveResponses: cache.New[Response](c.LiveResponseCacheBytes), DRMCache: cache.New[[]drm.Info](c.DRMCacheBytes), gates: map[string]*metadataGate{}}
	e.openPool = source.NewOpenPool(c.OpenFileWorkers)
	if c.AllowDirectURL {
		e.directClient = source.NewDirectClient(e.Client, c.RemoteURL)
	}
	if c.Mapping.AllowAnyURL {
		e.mappedClient = source.NewLocalMappingClient(e.Client)
	} else if c.Mode == "mapped" {
		e.mappedClient = source.NewDirectClient(e.Client, e.mappingBase())
	}
	e.DynamicMappings = cache.New[[]byte](c.Mapping.DynamicCacheBytes)
	if c.LiveMappingCacheBytes != nil {
		e.LiveMappings = cache.New[*mapping.Set](*c.LiveMappingCacheBytes)
	}
	if c.Transforms {
		b, err := transform.New(transform.Config{FFmpegPath: c.FFmpegPath, TempDir: c.TempDir, AACEncoder: c.AACEncoder, MaxConcurrent: c.TransformWorkers, Timeout: time.Duration(c.TransformTimeoutSeconds) * time.Second, MaxOutputBytes: c.MaxResponseBytes})
		if err != nil {
			return nil, err
		}
		e.Transforms = b
	}
	if c.SourceRevalidateSeconds > 0 {
		e.Probes = source.NewProbeCache(time.Duration(c.SourceRevalidateSeconds)*time.Second, 8<<20)
	}
	return e, nil
}
func (e *Engine) Close() {
	e.Client.CloseIdleConnections()
	if e.mappedClient != nil {
		e.mappedClient.CloseIdleConnections()
	}
	if e.directClient != nil {
		e.directClient.CloseIdleConnections()
	}
}
func (e *Engine) getJSON(ctx context.Context, raw string, out any) error {
	return e.getJSONLimited(ctx, raw, out, e.Config.MaxMappingBytes)
}
func (e *Engine) getJSONLimited(ctx context.Context, raw string, out any, limit int64) error {
	data, err := e.fetchBytes(ctx, raw, limit)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%w: upstream JSON: %v", ErrBadMapping, err)
	}
	return nil
}
func (e *Engine) resolveMapping(ctx context.Context, name string) (*mapping.Set, error) {
	if e.Config.Mode != "mapped" {
		p := name
		kind := "file"
		var err error
		if e.Config.Mode == "local" {
			p, err = source.WithinRoot(e.Config.MediaRoot, name)
		} else {
			kind = "http"
			if e.Config.RemoteURL == "" {
				return nil, fmt.Errorf("%w: this location requires ?url=", ErrBadRequest)
			}
			p, err = source.JoinURL(e.Config.RemoteURL, name, e.Config.UpstreamExtraArgs)
		}
		if err != nil {
			return nil, err
		}
		return &mapping.Set{Sequences: []mapping.Sequence{{Clips: []mapping.Clip{{Type: "source", Path: p, SourceType: kind}}}}}, nil
	}
	remote := e.Config.Mapping.URL != "" || strings.HasPrefix(e.Config.MappingURL, "http://") || strings.HasPrefix(e.Config.MappingURL, "https://")
	key := e.Config.MappingURL + "/" + name + "?" + e.Config.UpstreamExtraArgs
	if e.Config.Mapping.URL != "" {
		key = expandHook(e.Config.Mapping.URL, map[string]string{"vod_suburi": name, "vod_request_params": ""})
	}
	var localPath string
	if !remote {
		var err error
		localPath, err = source.WithinRoot(e.Config.MappingURL, name)
		if err != nil {
			return nil, err
		}
		st, err := os.Stat(localPath)
		if err != nil {
			return nil, err
		}
		key += fmt.Sprintf(":%d:%d", st.Size(), st.ModTime().UnixNano())
	}
	if e.LiveMappings != nil {
		if s, ok := e.LiveMappings.Get(key); ok {
			return s, nil
		}
	}
	if s, ok := e.Mappings.Get(key); ok {
		return s, nil
	}
	var data []byte
	var err error
	if remote {
		u, err := source.JoinURL(e.Config.MappingURL, name, e.Config.UpstreamExtraArgs)
		if e.Config.Mapping.URL != "" {
			u = key
			err = nil
		}
		if err != nil {
			return nil, err
		}
		data, err = e.fetchBytes(ctx, u, e.Config.MaxMappingBytes)
		if err != nil {
			return nil, err
		}
	} else {
		f, err := os.Open(localPath)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		data, err = io.ReadAll(io.LimitReader(f, e.Config.MaxMappingBytes+1))
		if err != nil {
			return nil, err
		}
	}
	s, err := e.decodeMapping(data)
	if err != nil {
		return nil, err
	}
	validation := s
	if e.Config.ForcePlaylistTypeVOD {
		validation.PlaylistType = "vod"
	}
	if err := validation.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadMapping, err)
	}
	if s.Cache == nil || *s.Cache {
		store := e.Mappings
		ttl := time.Duration(e.Config.MappingTTLSeconds) * time.Second
		if s.PlaylistType == "live" || s.PlaylistType == "event" {
			if e.LiveMappings != nil {
				store = e.LiveMappings
			}
			if e.Config.LiveMappingTTLSeconds != nil {
				ttl = time.Duration(*e.Config.LiveMappingTTLSeconds) * time.Second
			} else if ttl > time.Second {
				ttl = time.Second
			}
		}
		raw, _ := json.Marshal(s)
		if ttl > 0 {
			store.Put(key, &s, int64(256+len(key)+len(raw)), ttl)
		}
	}
	return &s, nil
}
func (e *Engine) Resolve(ctx context.Context, req mapping.Request) (*Result, error) {
	return e.resolve(ctx, req, false)
}

// ResolvePlayback gives HTTP renderers their own tracks and readers. The
// sample indices and cut timestamps are immutable. Copy before retiming.
func (e *Engine) ResolvePlayback(ctx context.Context, req mapping.Request) (*Result, error) {
	return e.resolve(ctx, req, true)
}

func (e *Engine) resolve(ctx context.Context, req mapping.Request, readOnly bool) (res *Result, err error) {
	r := &Result{readOnly: readOnly, Set: &media.MediaSet{}, Request: req, Cacheable: true, StaticVOD: e.staticPlayback(req), DRMContexts: map[int]DRMContext{}}
	r.DynamicClips, err = mapping.DecodeDynamicMapping(e.Config.Mapping.ApplyDynamicMapping)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	r.DynamicUsed = map[string]bool{}
	if len(r.DynamicClips) > 0 && isManifest(req) {
		return nil, fmt.Errorf("%w: compact dynamic mapping is only valid for media requests", ErrBadRequest)
	}
	r.Set.DurationPolicy = e.Config.ManifestDurationPolicy
	defer func() {
		if err != nil {
			r.Close()
		}
	}()
	r.addIdentity(req)
	shifts := req.Shift
	if req.Protocol == "hls" {
		shifts, err = playbackShifts(req.Shift)
		if err != nil {
			return nil, err
		}
	}
	index := 0
	if req.Speed == 0 {
		req.Speed = 1
	}
	for _, name := range req.Sources {
		var s *mapping.Set
		var x error
		if req.DirectURL != "" {
			if !e.Config.AllowDirectURL || e.directClient == nil || len(req.Sources) != 1 || source.ValidateDirectURL(req.DirectURL, e.Config.RemoteURL) != nil {
				return nil, ErrBadRequest
			}
			s = &mapping.Set{Sequences: []mapping.Sequence{{Clips: []mapping.Clip{{Type: "source", Path: req.DirectURL, SourceType: "http"}}}}}
		} else {
			s, x = e.resolveMapping(ctx, name)
		}
		if x != nil {
			return nil, x
		}
		if len(req.Sources) > 1 && (len(s.Sequences) != 1 || len(s.Sequences[0].Clips) != 1 || s.Sequences[0].Clips[0].Type != "source") {
			return nil, errors.New("urlset requires simple source mappings")
		}
		r.addIdentity(s)
		if r.Mapping == nil {
			r.Mapping = s
			if e.Config.ForcePlaylistTypeVOD {
				vod := *s
				vod.PlaylistType = "vod"
				r.Mapping = &vod
			}
		}
		if s.Cache != nil && !*s.Cache {
			r.Cacheable = false
		}
		now := time.Now().Add(time.Duration(s.TimeOffset) * time.Second)
		ended := s.PresentationEndTime > 0 && now.UnixMilli() >= s.PresentationEndTime
		if !e.Config.ForcePlaylistTypeVOD && isManifest(req) && s.ExpirationTime > 0 && now.UnixMilli() >= s.ExpirationTime && !ended {
			return nil, os.ErrNotExist
		}
		liveMapping := s.PlaylistType == "live" || s.PlaylistType == "event"
		if liveMapping || !r.Cacheable {
			r.StaticVOD = false
		}
		live := liveMapping && !e.Config.ForcePlaylistTypeVOD
		discontinuous := !e.Config.ContinuousTimestamps && (s.Discontinuity == nil || *s.Discontinuity)
		firstTime := s.FirstClipTime
		if len(s.ClipTimes) > 0 && (discontinuous || firstTime == 0) {
			firstTime = s.ClipTimes[0]
		}
		r.Set.Live = live
		r.Set.PresentationEnd = ended || e.Config.ForcePlaylistTypeVOD
		r.Set.FirstClipTime = firstTime
		r.Set.LiveWindowMS = e.Config.LiveWindowMS
		if s.LiveWindowDuration > 0 && s.LiveWindowDuration <= abs64(e.Config.LiveWindowMS) {
			r.Set.LiveWindowMS = s.LiveWindowDuration
		}
		if s.PlaylistType == "event" {
			r.Set.LiveWindowMS = 0
		}
		prepared, x := e.gapSources(ctx, s, req, r)
		if x != nil {
			return nil, x
		}
		for seqNum, seq := range s.Sequences {
			index++
			r.DRMContexts[index] = DRMContext{Source: name, SequenceID: seq.ID, SequenceIndex: index, SetID: s.ID}
			if !req.IncludesSequence(index, seq.ID) {
				continue
			}
			r.sourceIndex = nil
			var movies []*media.Movie
			var starts, durations, keys []int64
			cursor := int64(0)
			notesStart := len(r.Notifications)
			for j, c := range seq.Clips {
				start := cursor
				if discontinuous && len(s.ClipTimes) > j {
					start = s.ClipTimes[j] - firstTime
				}
				duration := int64(0)
				if len(s.Durations) > j {
					duration = s.Durations[j]
				}
				var m *media.Movie
				if prepared != nil {
					m, r.sourceIndex = prepared[seqNum].movie, prepared[seqNum].index
				} else {
					m, x = e.resolveClip(ctx, c, duration, r, 0, start)
				}
				if x != nil {
					return nil, x
				}
				if duration > 0 && m.DurationMS() > duration {
					m, x = media.Clip(m, 0, duration)
					if x != nil {
						return nil, x
					}
				}
				if duration == 0 {
					duration = m.DurationMS()
				}
				movies = append(movies, m)
				starts = append(starts, start)
				durations = append(durations, duration)
				cursor = start + duration
				if len(c.KeyFrameDurations) > 0 {
					at := start + c.FirstKeyFrameOffset
					keys = append(keys, at)
					for _, d := range c.KeyFrameDurations {
						at += d
						if at < start+duration {
							keys = append(keys, at)
						}
					}
				}
			}
			var m *media.Movie
			if len(movies) == 1 && len(s.Durations) == 0 && starts[0] == 0 {
				m = movies[0]
			} else {
				m, x = media.ConcatAt(movies, durations, starts)
			}
			if x != nil {
				return nil, x
			}
			if !discontinuous && !media.CompatibleCodecs(m) {
				return nil, fmt.Errorf("%w: continuous clips have different codec parameters", ErrBadMapping)
			}
			if !discontinuous && len(m.Parts) > 0 {
				flattened := *m
				flattened.Parts = nil
				m = &flattened
			}
			from, to := max(s.ClipFrom, req.ClipFrom), minPositive(s.ClipTo, req.ClipTo)
			if req.HasClipTo && req.ClipTo == 0 {
				return nil, fmt.Errorf("%w: empty clipping interval", ErrBadRequest)
			}
			if liveMapping {
				if from >= firstTime {
					from -= firstTime
				} else {
					from = 0
				}
				if to >= firstTime {
					to -= firstTime
				} else if to > 0 {
					return nil, os.ErrNotExist
				}
			}
			if to > 0 && to <= from {
				return nil, fmt.Errorf("%w: empty clipping interval", ErrBadRequest)
			}
			if from > 0 || to > 0 {
				m, x = media.Clip(m, from, to)
				if x != nil {
					return nil, x
				}
				from = m.ClipStartMS
			}
			for i := notesStart; i < len(r.Notifications); i++ {
				r.Notifications[i].Offset -= from
			}
			for _, n := range s.Notifications {
				n.Offset -= from
				r.Notifications = append(r.Notifications, n)
			}
			selection := req.Selection
			if v, ok := req.FileSelections[index]; ok {
				selection = v
			}
			if v, ok := req.SequenceSelections[seq.ID]; ok {
				selection = v
			}
			if !selection.Explicit {
				selection = mapping.Selection{Video: []uint32{1}, Audio: []uint32{1}, Subtitle: []uint32{1}, Explicit: true}
				if req.Protocol == "mss" || req.Protocol == "hls" && req.Base == "master" || req.Protocol == "dash" && strings.HasSuffix(req.File, ".mpd") || req.Protocol == "hds" && strings.HasSuffix(req.File, ".f4m") {
					selection.Video = []uint32{0}
					selection.Audio = []uint32{0}
					selection.Subtitle = []uint32{0}
				}
			}
			if req.PathSelection.Explicit {
				selection = intersectSelection(selection, req.PathSelection)
			}
			if req.Protocol == "thumb" || req.Protocol == "sprite" {
				selection.Audio, selection.Subtitle = nil, nil
			} else if req.Protocol == "volume_map" {
				selection.Video, selection.Subtitle = nil, nil
			}
			m = selectMovie(m, selection)
			if len(req.Languages) > 0 {
				m = media.Select(m, nil, nil, req.Languages)
			}
			if len(m.Tracks) == 0 {
				continue
			}
			if len(s.Durations) == 0 && len(movies) == 1 && len(m.Parts) == 0 {
				selectedDuration(m)
			}
			if err := applySequence(m, seq, shifts); err != nil {
				return nil, err
			}
			if req.Protocol == "hls" && !live {
				alignHLSTails(m)
			}
			if req.Speed != 1 {
				if e.Transforms == nil {
					return nil, errors.New("speed requires transforms")
				}
				m, x = e.filter(ctx, []*media.Movie{m}, transform.FilterOptions{Rate: req.Speed}, r)
				if x != nil {
					return nil, x
				}
				for i := notesStart; i < len(r.Notifications); i++ {
					r.Notifications[i].Offset = int64(float64(r.Notifications[i].Offset) / req.Speed)
				}
			}
			m, x = segmenter.ApplyDurationPolicy(m, e.Config.ManifestDurationPolicy)
			if x != nil {
				return nil, x
			}
			var bounds []int64
			if discontinuous {
				for _, p := range m.Parts {
					if p.StartMS > 0 {
						bounds = append(bounds, p.StartMS)
					}
				}
			}
			dur := e.Config.SegmentDurationMS
			if s.SegmentDuration > 0 {
				dur = s.SegmentDuration
			}
			startIndex := s.InitialSegmentIndex
			if startIndex == 0 {
				startIndex = 1
			}
			for i := range keys {
				keys[i] -= from
			}
			options := segmenter.Options{DurationMS: dur, BootstrapMS: e.Config.BootstrapDurationsMS, AlignToKeyframes: e.Config.AlignKeyframes || len(keys) > 0, LastSegmentPolicy: e.Config.SegmentCountPolicy, StartIndex: startIndex, Discontinuities: bounds, Live: live, FirstClipTimeMS: firstTime + from, LiveWindowMS: r.Set.LiveWindowMS, Now: now, PresentationEndMS: s.PresentationEndTime, SegmentBaseTimeMS: s.SegmentBaseTime, FirstClipStartOffsetMS: s.FirstClipStartOffset, KeyframeTimesMS: keys}
			options.Accurate = true
			options.DurationPolicy = e.Config.ManifestDurationPolicy
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			var indexForCuts *indexedMovie
			if r.readOnly && r.Cacheable && !live && len(seq.Clips) == 1 && seq.Clips[0].Type == "source" &&
				len(s.Durations) == 0 && !m.DurationExplicit && len(m.Parts) == 0 &&
				len(req.Shift) == 0 && req.Speed == 1 && seq.Clips[0].EncryptionKey == "" {
				indexForCuts = r.sourceIndex
			}
			segs, x := indexForCuts.cuts(m, options)
			if x != nil {
				return nil, x
			}
			manifestOptions := options
			manifestOptions.Accurate = e.Config.ManifestDurations == "accurate"
			manifestSegments := segs
			if !manifestOptions.Accurate {
				manifestSegments, x = segmenter.BuildManifest(m, manifestOptions)
				if x != nil {
					return nil, x
				}
			}
			if req.Protocol == "dash" && isManifest(req) && (s.ConsistentSequenceMediaInfo == nil || *s.ConsistentSequenceMediaInfo) {
				reference := s.ReferenceClipIndex
				if reference == 0 {
					reference = len(movies)
				}
				copyReferenceInfo(m, movies[reference-1])
			}
			id := seq.ID
			if e.Config.ForceSequenceIndex {
				id = ""
			}
			r.Set.Sequences = append(r.Set.Sequences, media.Sequence{Index: index, ID: id, Language: seq.Language, Label: seq.Label, Default: seq.Default != nil && *seq.Default, Movie: m, Discontinuities: bounds})
			r.Segments = append(r.Segments, segs)
			r.ManifestSegments = append(r.ManifestSegments, manifestSegments)
			r.SegmentOptions = append(r.SegmentOptions, manifestOptions)
		}
	}
	if len(r.Set.Sequences) == 0 {
		return nil, os.ErrNotExist
	}
	for id := range r.DynamicClips {
		if !r.DynamicUsed[id] {
			return nil, fmt.Errorf("%w: unknown dynamic clip %q", ErrBadRequest, id)
		}
	}
	r.sourceIndex = nil
	// Media payloads never enter the response cache. Avoid serializing the
	// complete cut list twice for every seek into a long source.
	if !r.readOnly || req.Segment == 0 {
		r.addIdentity(r.Segments)
		if e.Config.ManifestDurations != "accurate" {
			r.addIdentity(r.ManifestSegments)
		}
	}
	r.addIdentity(struct {
		Live, End bool
		First     int64
	}{r.Set.Live, r.Set.PresentationEnd, r.Set.FirstClipTime})
	return r, nil
}
func isManifest(r mapping.Request) bool {
	return strings.HasSuffix(r.File, ".m3u8") || strings.HasSuffix(r.File, ".mpd") || strings.HasSuffix(r.File, ".f4m") || strings.EqualFold(r.Base, "manifest")
}
func minPositive(a, b int64) int64 {
	if a == 0 {
		return b
	}
	if b == 0 {
		return a
	}
	return min(a, b)
}
func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

func (e *Engine) resolveClip(ctx context.Context, c mapping.Clip, duration int64, r *Result, depth int, start int64) (*media.Movie, error) {
	if depth > 32 {
		return nil, errors.New("mapping recursion exceeds limit")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch c.Type {
	case "source":
		return e.loadSource(ctx, c, duration, r)
	case "dynamic":
		if e.Config.RedirectSegmentsURL != "" && r.ResolvedDynamic == nil {
			r.ResolvedDynamic = make(map[string]mapping.Clip)
		}
		if child, ok := r.DynamicClips[c.ID]; ok {
			if r.ResolvedDynamic != nil {
				r.ResolvedDynamic[c.ID] = child
			}
			r.DynamicUsed[c.ID] = true
			child.Tracks = c.Tracks
			r.addIdentity(child)
			return e.resolveClip(ctx, child, duration, r, depth+1, start)
		}
		if e.Config.DynamicMappingURL == "" {
			if len(r.DynamicClips) > 0 {
				return nil, fmt.Errorf("%w: compact mapping does not resolve dynamic clip %q", ErrBadRequest, c.ID)
			}
			return nil, errors.New("dynamic_mapping_url is required")
		}
		u := expandHook(e.Config.DynamicMappingURL, map[string]string{"vod_clip_id": c.ID, "vod_dynamic_clip_id": c.ID, "vod_suburi": r.Request.Source})
		var child mapping.Clip
		if err := e.getHookJSON(ctx, u, &child); err != nil {
			return nil, err
		}
		if err := mapping.ValidateClip(child, depth+1); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrBadMapping, err)
		}
		r.addIdentity(child)
		if r.ResolvedDynamic != nil && child.Type == "concat" {
			child.ID = c.ID
		}
		m, err := e.resolveClip(ctx, child, duration, r, depth+1, start)
		if err == nil && r.ResolvedDynamic != nil && child.Type != "concat" {
			if child.Type == "source" {
				if duration == 0 {
					duration = m.DurationMS()
				}
				child = mapping.Clip{Type: "concat", Paths: []string{child.Path}, Durations: []int64{duration}}
			}
			r.ResolvedDynamic[c.ID] = child
		}
		return m, err
	case "concat":
		var clips []mapping.Clip
		for _, p := range c.Paths {
			clips = append(clips, mapping.Clip{Type: "source", Path: c.BasePath + p, Tracks: c.Tracks})
		}
		for _, id := range c.ClipIDs {
			if e.Config.SourceMappingURL == "" {
				return nil, errors.New("source_mapping_url is required")
			}
			var child mapping.Clip
			u := expandHook(e.Config.SourceMappingURL, map[string]string{"vod_clip_id": id, "vod_suburi": r.Request.Source})
			if err := e.getHookJSON(ctx, u, &child); err != nil {
				return nil, err
			}
			if child.Type == "" {
				child.Type = "source"
			}
			if child.Type != "source" {
				return nil, fmt.Errorf("%w: source mapping must return a source clip", ErrBadMapping)
			}
			if err := mapping.ValidateClip(child, depth+1); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrBadMapping, err)
			}
			r.addIdentity(child)
			if c.Tracks != "" && child.Tracks == "" {
				child.Tracks = c.Tracks
			}
			child.Path = c.BasePath + child.Path
			clips = append(clips, child)
		}
		if r.ResolvedDynamic != nil && c.ID != "" {
			resolved := mapping.Clip{Type: "concat", Durations: c.Durations, Offset: c.Offset}
			for _, clip := range clips {
				resolved.Paths = append(resolved.Paths, clip.Path)
			}
			r.ResolvedDynamic[c.ID] = resolved
		}
		var movies []*media.Movie
		var starts []int64
		cursor := max(int64(0), c.Offset)
		for i, child := range clips {
			m, err := e.resolveClip(ctx, child, c.Durations[i], r, depth+1, start+cursor)
			if err != nil {
				return nil, err
			}
			if c.Tracks != "" {
				selection, err := mapping.ParseSelection(c.Tracks)
				if err != nil {
					return nil, err
				}
				m = selectMovie(m, selection)
			}
			movies = append(movies, m)
			starts = append(starts, cursor)
			cursor += c.Durations[i]
		}
		m, err := media.ConcatAt(movies, c.Durations, starts)
		if err != nil {
			return nil, err
		}
		if c.Offset < 0 {
			m, err = media.Clip(m, -c.Offset, 0)
			if err != nil {
				return nil, err
			}
		}
		for _, n := range c.Notifications {
			n.Offset += start
			r.Notifications = append(r.Notifications, n)
		}
		if duration > 0 && m.DurationMS() > duration {
			return media.Clip(m, 0, duration)
		}
		return m, nil
	case "rateFilter", "gainFilter":
		noteIndex := len(r.Notifications)
		m, err := e.resolveClip(ctx, *c.Source, 0, r, depth+1, start)
		if err != nil {
			return nil, err
		}
		o := transform.FilterOptions{Rate: 1, Gain: c.Gain}
		if c.Type == "rateFilter" {
			o.Rate = c.Rate
			for i := noteIndex; i < len(r.Notifications); i++ {
				r.Notifications[i].Offset = start + int64(float64(r.Notifications[i].Offset-start)/c.Rate)
			}
		}
		return e.filter(ctx, []*media.Movie{m}, o, r)
	case "mixFilter":
		var movies []*media.Movie
		for _, child := range c.Sources {
			m, err := e.resolveClip(ctx, child, duration, r, depth+1, start)
			if err != nil {
				return nil, err
			}
			movies = append(movies, m)
		}
		return e.filter(ctx, movies, transform.FilterOptions{Mix: true, DurationMS: duration}, r)
	case "silence":
		if duration <= 0 {
			return nil, errors.New("silence requires a clip duration")
		}
		return e.filter(ctx, nil, transform.FilterOptions{Silence: true, DurationMS: duration, SampleRate: 48000, Channels: 2}, r)
	}
	return nil, fmt.Errorf("invalid clip type %q", c.Type)
}
func (e *Engine) filter(ctx context.Context, movies []*media.Movie, o transform.FilterOptions, r *Result) (*media.Movie, error) {
	if e.Transforms == nil {
		return nil, errors.New("this mapping requires transforms=true and FFmpeg")
	}
	m, cleanup, err := e.Transforms.Filter(ctx, movies, o)
	if err != nil {
		return nil, err
	}
	r.closers = append(r.closers, cleanup)
	return m, nil
}

type wrappedSource struct {
	source.Reader
	reader   io.ReaderAt
	size     int64
	identity string
}

func (w *wrappedSource) ReadAt(p []byte, off int64) (int, error) { return w.reader.ReadAt(p, off) }
func (w *wrappedSource) Size() int64                             { return w.size }
func (w *wrappedSource) Identity() string                        { return w.identity }
func (e *Engine) loadSource(ctx context.Context, c mapping.Clip, duration int64, r *Result) (*media.Movie, error) {
	if c.Path == "empty" {
		m := (&subtitles.Document{}).Movie("")
		m.Duration = duration
		return m, nil
	}
	opened, err := e.openSource(ctx, c, r)
	if err != nil {
		return nil, err
	}
	return e.readOpened(ctx, c, duration, r, opened)
}

type openedSource struct {
	reader             source.Reader
	identity, subtitle string
	cacheable          bool
}

func (e *Engine) openSource(ctx context.Context, c mapping.Clip, r *Result) (*openedSource, error) {
	var rd source.Reader
	var err error
	p := c.Path
	var proxyPath bool
	if e.Config.Mode == "mapped" && c.SourceType != "file" && r.Request.DirectURL == "" {
		p, proxyPath, err = mappedProxyPath(p, e.mappingBase(), e.Config.Mapping.AllowAnyURL)
		if err != nil {
			return nil, err
		}
	}
	remote := c.SourceType == "http" || (c.SourceType == "" && (strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://") || e.Config.RemoteURL != ""))
	if remote {
		if r.Request.DirectURL == "" && !strings.HasPrefix(p, "http://") && !strings.HasPrefix(p, "https://") {
			p, err = source.JoinURL(e.Config.RemoteURL, p, e.Config.UpstreamExtraArgs)
			if err != nil {
				return nil, err
			}
		}
		client, headers := e.Client, e.Config.UpstreamHeaders
		if r.Request.DirectURL != "" {
			client, headers = e.directClient, nil
		} else if proxyPath {
			// A proxy-style clip may point to a different host than the mapping API.
			client, headers = e.mappedClient, nil
		}
		if !proxyPath || strings.Contains(p, "?") || len(headers) > 0 {
			r.StaticVOD = false
		}
		if r.StaticVOD && e.Probes != nil {
			rd, err = e.Probes.Open(ctx, client, p, e.Config.InitialReadSize, e.Config.CacheBufferSize)
		} else {
			rd, err = source.OpenHTTPBuffered(ctx, client, p, headers, e.Config.InitialReadSize, e.Config.CacheBufferSize)
		}
		if remoteReader, ok := rd.(*source.Remote); ok && !remoteReader.AllowsStorage() {
			r.Cacheable = false
			r.StaticVOD = false
		}
	} else {
		if !filepath.IsAbs(p) {
			p, err = source.WithinRoot(e.Config.MediaRoot, p)
			if err != nil {
				return nil, err
			}
		}
		rd, err = e.openPool.Open(ctx, p)
	}
	if err != nil {
		return nil, err
	}
	original := rd
	r.closers = append(r.closers, func() { _ = original.Close() })
	cacheable := true
	if v, ok := rd.(interface{ Cacheable() bool }); ok {
		cacheable = v.Cacheable()
	} else if remote {
		cacheable = false
	}
	if !cacheable {
		r.Cacheable = false
	}
	identity := rd.Identity()
	if c.EncryptionKey != "" {
		sum := sha256.Sum256([]byte(c.EncryptionScheme + "\x00" + c.EncryptionKey + "\x00" + c.EncryptionIV))
		identity += "|crypto:" + hex.EncodeToString(sum[:])
	}
	r.addIdentity(identity)
	if c.EncryptionScheme == "aes-cbc" {
		key, x := base64.StdEncoding.DecodeString(c.EncryptionKey)
		if x != nil {
			return nil, x
		}
		iv, x := base64.StdEncoding.DecodeString(c.EncryptionIV)
		if x != nil {
			return nil, x
		}
		dec, x := drm.NewCBCReader(rd, rd.Size(), key, iv)
		if x != nil {
			return nil, x
		}
		rd = &wrappedSource{Reader: rd, reader: dec, size: dec.Size(), identity: identity}
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(strings.Split(c.Path, "?")[0]), "."))
	if ext != "srt" && ext != "vtt" && ext != "ttml" && ext != "dfxp" && ext != "cap" {
		header := make([]byte, min(int64(512), rd.Size()))
		n, x := rd.ReadAt(header, 0)
		if x != nil && x != io.EOF {
			return nil, x
		}
		header = bytes.TrimSpace(bytes.TrimPrefix(header[:n], []byte{0xef, 0xbb, 0xbf}))
		text := string(header)
		if bytes.HasPrefix(header, []byte{0xea, 0x22}) || bytes.HasPrefix(header, []byte{0xff, 0xfe}) || bytes.HasPrefix(header, []byte{0xfe, 0xff}) || strings.HasPrefix(text, "WEBVTT") || strings.HasPrefix(text, "<?xml") || strings.HasPrefix(text, "<tt") || (len(text) > 0 && text[0] >= '0' && text[0] <= '9' && strings.Contains(text, "-->")) {
			ext = "auto"
		}
	}
	if ext != "auto" && ext != "srt" && ext != "vtt" && ext != "ttml" && ext != "dfxp" && ext != "cap" {
		ext = ""
	}

	return &openedSource{rd, identity, ext, cacheable}, nil
}

func (e *Engine) readOpened(ctx context.Context, c mapping.Clip, duration int64, r *Result, opened *openedSource) (*media.Movie, error) {
	rd, identity, cacheable := opened.reader, opened.identity, opened.cacheable
	var err error
	if ext := opened.subtitle; ext != "" {
		if c.EncryptionKey != "" && c.EncryptionScheme != "aes-cbc" {
			return nil, errors.New("encrypted subtitles require aes-cbc")
		}
		m, err := e.loadSubtitle(rd, c, ext, duration)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrBadData, err)
		}
		if c.Tracks != "" {
			s, err := mapping.ParseSelection(c.Tracks)
			if err != nil {
				return nil, err
			}
			m = selectMovie(m, s)
		}
		return m, nil
	}
	var m *media.Movie
	if r.readOnly {
		m, r.sourceIndex, err = e.metadataView(ctx, rd, identity, cacheable, true)
	} else {
		m, err = e.sourceMetadata(ctx, rd, identity, cacheable)
	}
	if err != nil {
		return nil, err
	}
	if c.EncryptionKey != "" && c.EncryptionScheme != "aes-cbc" {
		m, err = decryptSource(m, c)
		if err != nil {
			return nil, err
		}
	}
	if c.Tracks != "" {
		s, x := mapping.ParseSelection(c.Tracks)
		if x != nil {
			return nil, x
		}
		m = selectMovie(m, s)
	}
	selectedDuration(m)
	end := c.ClipTo
	if duration > 0 {
		end = minPositive(end, c.ClipFrom+duration)
	}
	if c.ClipFrom > 0 || end > 0 {
		m, err = media.Clip(m, c.ClipFrom, end)
	}
	return m, err
}

// indexedMovie belongs to one versioned source in the metadata LRU. Only
// timestamps may be retained next to the MP4 index, never packet payloads.
type indexedMovie struct {
	*media.Movie
	siblings  []*indexedMovie // other sources on the same synchronized HLS timeline
	cutBudget int64
	mu        sync.Mutex
	cutKey    [32]byte
	cutTimes  []media.Segment
}

// Only an unchanged sample selection can share decode boundaries. Since the
// source version is already bound to this entry, checking slice identity
// also rules out retimed, clipped, stitched and transformed tracks.
func (idx *indexedMovie) cuts(m *media.Movie, o segmenter.Options) ([]media.Segment, error) {
	if idx == nil || idx.cutBudget == 0 || o.Live || len(o.KeyframeTimesMS) > 0 || len(o.Discontinuities) > 0 {
		return segmenter.Build(m, o)
	}
	ids := make([]uint32, 0, len(m.Tracks))
	for _, t := range m.Tracks {
		shared := false
		for i, orig := range idx.Tracks {
			if len(t.Samples) > 0 && len(t.Samples) == len(orig.Samples) && &t.Samples[0] == &orig.Samples[0] &&
				t.Duration == orig.Duration && t.Timescale == orig.Timescale && t.ID == orig.ID {
				ids = append(ids, uint32(i))
				shared = true
				break
			}
		}
		if !shared {
			return segmenter.Build(m, o)
		}
	}
	o.Now = time.Time{} // static VOD only
	keyBytes, err := json.Marshal(struct {
		Tracks   []uint32
		Duration int64
		Scale    uint32
		Options  segmenter.Options
	}{ids, m.Duration, m.Timescale, o})
	if err != nil {
		return segmenter.Build(m, o)
	}
	key := sha256.Sum256(keyBytes)
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.cutTimes != nil && idx.cutKey == key {
		return idx.cutTimes, nil
	}
	segs, err := segmenter.Build(m, o)
	if err == nil && int64(cap(segs))*int64(unsafe.Sizeof(media.Segment{})) <= idx.cutBudget {
		idx.cutKey, idx.cutTimes = key, segs[:len(segs):len(segs)]
	}
	return segs, err
}

// sourceMetadata preserves mutable ownership for non-playback callers.
func (e *Engine) sourceMetadata(ctx context.Context, rd source.Reader, key string, cacheable bool) (*media.Movie, error) {
	m, _, err := e.metadataView(ctx, rd, key, cacheable, false)
	return m, err
}

func (e *Engine) metadataView(ctx context.Context, rd source.Reader, key string, cacheable, readOnly bool) (*media.Movie, *indexedMovie, error) {
	views, err := e.metadataGroup(ctx, []*openedSource{{reader: rd}}, key, cacheable, readOnly, nil)
	if err != nil {
		return nil, nil, err
	}
	return views[0].movie, views[0].index, nil
}

func (e *Engine) parseMovie(ctx context.Context, rd source.Reader, indexBudget int64) (*media.Movie, error) {
	m, err := media.Parse(rd, rd.Size(), media.ParseOptions{MaxMetadataBytes: e.Config.MaxMetadataBytes, MaxSamples: e.Config.MaxFrames, MaxIndexBytes: indexBudget, IgnoreEditList: e.Config.IgnoreEditList, LegacyTiming: true, ParseHDLRName: e.Config.ParseHDLRName, ParseUDTAName: e.Config.ParseUDTAName})
	if err != nil {
		var upstream *source.HTTPError
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &upstream) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrBadData, err)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return m, nil
}

type sourceView struct {
	movie *media.Movie
	index *indexedMovie
}

func (idx *indexedMovie) bindSources(sources []*openedSource, readOnly bool) []sourceView {
	views := make([]sourceView, len(sources))
	for i, s := range sources {
		part := idx
		if i > 0 {
			part = idx.siblings[i-1]
		}
		views[i] = sourceView{bindMovie(part.Movie, s.reader, readOnly), part}
	}
	return views
}

// A split rendition group is cached as one entry. A source version change
// invalidates all of its cuts, including requests selecting only the audio.
func (e *Engine) metadataGroup(ctx context.Context, sources []*openedSource, key string, cacheable, readOnly bool, repair *mapping.Set) ([]sourceView, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	idleTTL := time.Duration(e.Config.MetadataCacheTTLSeconds) * time.Second
	if cacheable {
		if idx, ok := e.Metadata.GetSliding(key, idleTTL); ok {
			return idx.bindSources(sources, readOnly), nil
		}
		release, err := e.metadataLock(ctx, key)
		if err != nil {
			return nil, err
		}
		defer release()
		if idx, ok := e.Metadata.GetSliding(key, idleTTL); ok {
			return idx.bindSources(sources, readOnly), nil
		}
	}
	// Concurrent cold seeks into several large files can otherwise allocate
	// multiple full sample tables before the LRU can evict anything. A warm
	// request skips this gate, and a canceled seek stops waiting immediately.
	if (len(sources) > 1 || sources[0].reader.Size() >= 16<<20) && e.largeParse != nil {
		select {
		case e.largeParse <- struct{}{}:
			defer func() { <-e.largeParse }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	views := make([]sourceView, len(sources))
	// A cached collection of split tracks shares the same sample budget
	// as a single multiplexed source. Only retain the selected tracks.
	remaining := e.Config.MaxIndexBytes
	for i, s := range sources {
		if remaining < 192 {
			return nil, fmt.Errorf("%w: combined sample index budget exceeded", ErrBadData)
		}
		m, err := e.parseMovie(ctx, s.reader, remaining)
		if err != nil {
			return nil, err
		}
		if repair != nil {
			if tracks := repair.Sequences[i].Clips[0].Tracks; tracks != "" {
				sel, err := mapping.ParseSelection(tracks)
				if err != nil {
					return nil, err
				}
				m = selectMovie(m, sel)
			}
			selectedDuration(m)
			for _, tr := range m.Tracks {
				remaining -= int64(len(tr.Samples)+len(tr.SourcePreroll)) * 192
			}
		}
		views[i].movie = m
	}
	if repair != nil {
		if err := compactTimeline(ctx, views, e.Config.HLSGapThresholdMS, e.Config.HLSMPEGTSAlignPTS); err != nil {
			return nil, err
		}
	}
	if cacheable {
		var charge int64
		budgets := make([]int64, len(views))
		for i, view := range views {
			size := metadataBytes(view.movie)
			budgets[i] = size / 64
			charge += size + budgets[i]
		}
		charge += int64(len(key)) + int64(len(key))/64
		e.Metadata.PutLazy(key, charge, idleTTL, func() *indexedMovie {
			for i, view := range views {
				idx := &indexedMovie{Movie: bindMovie(view.movie, nil, readOnly), cutBudget: budgets[i]}
				views[i].index = idx
				if i > 0 {
					views[0].index.siblings = append(views[0].index.siblings, idx)
				}
			}
			return views[0].index
		})
	}
	return views, nil
}

func metadataBytes(m *media.Movie) int64 {
	// Include per-entry objects, backing array slack and CENC side data.
	size := int64(640)
	for _, t := range m.Tracks {
		size += 384 + int64(cap(t.SampleEntry)+cap(t.CodecConfig)+len(t.Language)+len(t.Label))
		size += int64(cap(t.Samples)+cap(t.SourcePreroll)) * media.SampleIndexBytes
		if t.Encryption != nil {
			size += 128 + int64(cap(t.Encryption.KeyID)+cap(t.Encryption.ConstantIV))
			for _, samples := range [][]media.Sample{t.Samples, t.SourcePreroll} {
				for i := range samples {
					if enc := samples[i].Encryption; enc != nil {
						size += 48 + int64(cap(enc.IV)) + int64(cap(enc.Subsamples))*8
					}
				}
			}
		}
	}
	return size
}

func (e *Engine) metadataLock(ctx context.Context, key string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.gateMu.Lock()
	if e.gates == nil {
		e.gates = map[string]*metadataGate{}
	}
	g := e.gates[key]
	if g == nil {
		g = &metadataGate{token: make(chan struct{}, 1)}
		e.gates[key] = g
	}
	g.users++
	e.gateMu.Unlock()
	drop := func() {
		e.gateMu.Lock()
		g.users--
		if g.users == 0 {
			delete(e.gates, key)
		}
		e.gateMu.Unlock()
	}
	select {
	case g.token <- struct{}{}:
		return func() { <-g.token; drop() }, nil
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}

// Parse binds a reader only on the track, with no per-sample overrides.
// Full slice expressions make appending to a read-only view copy on growth.
func bindMovie(m *media.Movie, rd io.ReaderAt, readOnly bool) *media.Movie {
	out := *m
	out.Tracks = make([]*media.Track, len(m.Tracks))
	for i, t := range m.Tracks {
		tt := *t
		tt.Reader = rd
		if readOnly {
			tt.Samples = t.Samples[:len(t.Samples):len(t.Samples)]
			tt.SourcePreroll = t.SourcePreroll[:len(t.SourcePreroll):len(t.SourcePreroll)]
			out.Tracks[i] = &tt
			continue
		}
		tt.Samples = append([]media.Sample(nil), t.Samples...)
		tt.SourcePreroll = append([]media.Sample(nil), t.SourcePreroll...)
		// Clear reader overrides once on insertion. Cache hits already have
		// clean samples and only need to rebind the request's track reader.
		if rd == nil {
			for j := range tt.Samples {
				tt.Samples[j].Reader = nil
			}
			for j := range tt.SourcePreroll {
				tt.SourcePreroll[j].Reader = nil
			}
		}
		out.Tracks[i] = &tt
	}
	return &out
}
func selectMovie(m *media.Movie, s mapping.Selection) *media.Movie {
	out := *m
	out.Tracks = nil
	counts := map[string]uint32{}
	for _, t := range m.Tracks {
		counts[t.Type]++
		idx := t.Index
		if idx == 0 {
			idx = counts[t.Type]
		}
		ids := s.Video
		if t.Type == "audio" {
			ids = s.Audio
		} else if t.Type == "subtitle" {
			ids = s.Subtitle
		}
		for _, id := range ids {
			if id == 0 || id == idx {
				cp := *t
				cp.Index = idx
				out.Tracks = append(out.Tracks, &cp)
				break
			}
		}
	}
	if len(m.Parts) > 0 {
		out.Parts = append([]media.Part(nil), m.Parts...)
		for i, p := range out.Parts {
			out.Parts[i].Movie = selectMovie(p.Movie, s)
		}
	}
	return &out
}
func intersectSelection(a, b mapping.Selection) mapping.Selection {
	return mapping.Selection{Explicit: true, Video: intersectIDs(a.Video, b.Video), Audio: intersectIDs(a.Audio, b.Audio), Subtitle: intersectIDs(a.Subtitle, b.Subtitle)}
}
func intersectIDs(a, b []uint32) []uint32 {
	has := func(xs []uint32, n uint32) bool {
		for _, x := range xs {
			if x == n {
				return true
			}
		}
		return false
	}
	if has(a, 0) {
		return b
	}
	if has(b, 0) {
		return a
	}
	var out []uint32
	for _, n := range a {
		if has(b, n) {
			out = append(out, n)
		}
	}
	return out
}
func Concat(movies []*media.Movie, durations []int64) (*media.Movie, error) {
	return media.Concat(movies, durations)
}

func selectedDuration(m *media.Movie) {
	var duration int64
	for _, t := range m.Tracks {
		if n := media.Rescale(t.Duration, t.Timescale, m.Timescale); n > duration {
			duration = n
		}
	}
	m.Duration = duration
}
func applySequence(m *media.Movie, s mapping.Sequence, shift map[string]int64) error {
	for _, t := range m.Tracks {
		if s.Language != "" {
			t.Language = s.Language
		}
		if s.Label != "" {
			t.Label = s.Label
		}
		if s.Default != nil {
			t.Default = *s.Default
		}
		kind := "v"
		if t.Type == "audio" {
			kind = "a"
		} else if t.Type == "subtitle" {
			kind = "s"
		}
		if n := s.Bitrate[kind]; n > 0 {
			t.Bitrate = n
		}
		if n := s.AverageBitrate[kind]; n > 0 {
			t.AverageBitrate = n
		}
		if n := shift[kind]; n != 0 {
			if err := retimeSamples(t, n); err != nil {
				return err
			}
		}
	}
	for _, p := range m.Parts {
		if err := applySequence(p.Movie, s, shift); err != nil {
			return err
		}
	}
	return nil
}
func copyReferenceInfo(m, reference *media.Movie) {
	for _, t := range m.Tracks {
		for _, r := range reference.Tracks {
			if r.Type == t.Type && r.Index == t.Index {
				t.Codec = r.Codec
				t.Width = r.Width
				t.Height = r.Height
				t.Channels = r.Channels
				t.SampleRate = r.SampleRate
				t.CodecConfig = r.CodecConfig
				t.SampleEntry = r.SampleEntry
				break
			}
		}
	}
}

// Notify is called once per incoming segment GET.
func (e *Engine) Notify(ctx context.Context, r *Result, seg media.Segment) error {
	if e.Config.NotificationURL == "" {
		return nil
	}
	notes := append([]mapping.Notification(nil), r.Notifications...)
	sort.SliceStable(notes, func(i, j int) bool { return notes[i].Offset < notes[j].Offset })
	seen := map[mapping.Notification]bool{}
	var failures []error
	for _, n := range notes {
		if n.Offset < seg.StartMS || n.Offset >= seg.EndMS || seen[n] {
			continue
		}
		seen[n] = true
		setID := ""
		if r.Mapping != nil {
			setID = r.Mapping.ID
		}
		u := expandHook(e.Config.NotificationURL, map[string]string{"vod_notification_id": n.ID, "vod_suburi": r.Request.Source, "vod_set_id": setID})
		q, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		for k, v := range e.Config.UpstreamHeaders {
			q.Header.Set(k, v)
		}
		response, err := e.Client.Do(q)
		if err != nil {
			failures = append(failures, err)
			if ctx.Err() != nil {
				break
			}
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		_ = response.Body.Close()
	}
	return errors.Join(failures...)
}
