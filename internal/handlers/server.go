package handlers

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"go-vod/internal/cache"
	"go-vod/internal/config"
	"go-vod/internal/drm"
	"go-vod/internal/mapping"
	"go-vod/internal/media"
	"go-vod/internal/packager"
	"go-vod/internal/packager/dash"
	"go-vod/internal/packager/hls"
	"go-vod/internal/packager/mp4"
	"go-vod/internal/segmenter"
	"go-vod/internal/services"
	"go-vod/internal/source"
	"go-vod/internal/transform"
)

type Server struct {
	Engine     *services.Engine
	Log        *slog.Logger
	Version    string
	directKey  [32]byte
	outputPool *outputPool
	perf       *timings
	zones      map[string]*timings
	*requestStats
	peers []*services.Engine
}

type requestStats struct {
	rejected                                                atomic.Uint64
	slots                                                   chan struct{}
	queue                                                   chan struct{}
	requests, failures, bytes, elapsed, maxElapsed, maxTime atomic.Uint64
}

func New(e *services.Engine, log *slog.Logger, version string) *Server {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{Engine: e, Log: log, Version: version, requestStats: newRequestStats(e.Config.MaxConcurrentRequests)}
	s.outputPool = newOutputPool(e.Config)
	s.zones = make(map[string]*timings)
	s.bindZone(s.zones)
	if e.Config.AllowDirectURL {
		rand.Read(s.directKey[:])
	}
	return s
}
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.serve(w, r, r.URL.Path)
}
func (s *Server) serve(w http.ResponseWriter, r *http.Request, raw string) {
	if s.Engine.Config.CORSOrigin != "" {
		w.Header().Set("Access-Control-Allow-Origin", s.Engine.Config.CORSOrigin)
		w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Range, Content-Type")
		w.Header().Set("Access-Control-Expose-Headers", "Content-Length, Content-Range, Accept-Ranges")
	}
	if r.Method == "OPTIONS" {
		w.WriteHeader(204)
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD, OPTIONS")
		http.Error(w, "method not allowed", 405)
		return
	}
	if r.URL.Path == "/healthz" {
		w.Header().Set("Content-Type", "text/plain")
		if r.Method != "HEAD" {
			_, _ = w.Write([]byte("ok\n"))
		}
		return
	}
	if r.URL.Path == "/health" {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "HEAD" {
			_, _ = w.Write([]byte(`{"status":"ok","service":"go-vod"}`))
		}
		return
	}
	if r.URL.Path != "" && r.URL.Path == s.Engine.Config.StatusPath {
		s.status(w, r)
		return
	}
	if !s.acquire(r.Context()) {
		if r.Context().Err() == nil {
			s.rejected.Add(1)
			w.Header().Set("Retry-After", "1")
			http.Error(w, "server busy", http.StatusServiceUnavailable)
		}
		return
	}
	defer s.release()
	start := time.Now()
	s.requests.Add(1)
	defer func() {
		n := uint64(time.Since(start).Microseconds())
		s.elapsed.Add(n)
		for {
			old := s.maxElapsed.Load()
			if n <= old {
				break
			}
			if s.maxElapsed.CompareAndSwap(old, n) {
				s.maxTime.Store(uint64(time.Now().Unix()))
				break
			}
		}
	}()
	if raw == "" {
		http.NotFound(w, r)
		return
	}
	raw = canonicalPath(raw, s.Engine.Config.Protocol)
	if s.Engine.Config.AllowDirectURL {
		var ok bool
		if raw, ok = s.directRequest(w, r, raw); !ok {
			return
		}
	} else if r.URL.Query().Has("url") {
		http.Error(w, "direct URLs disabled for this location", http.StatusForbidden)
		return
	}
	friendly := false
	if s.Engine.Config.FriendlyURLs {
		if v, ok := friendlyPath(raw); ok {
			raw, friendly = v, true
		}
	}
	req, err := s.parseRequest(raw)
	req.Friendly = friendly
	if err == nil {
		err = s.decodeDirect(&req)
	}
	if err == nil {
		err = validateSourcePaths(req)
	}
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(s.Engine.Config.RequestTimeoutSeconds)*time.Second)
	defer cancel()
	if deadline, ok := ctx.Deadline(); ok {
		ctl := http.NewResponseController(w)
		if ctl.SetWriteDeadline(deadline) == nil {
			defer ctl.SetWriteDeadline(time.Time{})
		}
	}
	var measured time.Time
	if s.perf != nil {
		measured = time.Now()
	}
	res, err := s.Engine.ResolvePlayback(ctx, req)
	if s.perf != nil {
		s.perf.resolve.observe(measured)
	}
	if err != nil {
		if req.DirectURL == "" && s.tryFallback(ctx, w, r, err) {
			return
		}
		s.fail(w, r, err)
		return
	}
	defer res.Close()
	if req.DirectURL == "" && s.redirectSegment(ctx, w, r, req, res) {
		return
	}
	if req.Protocol == "mp4" {
		if err = s.progressive(ctx, w, r, res); err != nil {
			s.fail(w, r, err)
		}
		return
	}
	if err = s.Engine.ResolveDRM(ctx, req, res); err != nil {
		s.fail(w, r, err)
		return
	}
	response, hit, err := s.response(ctx, r, req, res)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if req.Segment > 0 && req.Base != "iframe" && r.Method == "GET" {
		for _, seg := range res.Segments[primarySequence(res, req)] {
			if seg.Index == req.Segment {
				if e := s.Engine.Notify(ctx, res, seg); e != nil {
					s.Log.Warn("notification failed", "error", e)
				}
				break
			}
		}
	}
	if err = ctx.Err(); err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", response.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if strings.HasSuffix(req.File, ".key") {
		w.Header().Set("Cache-Control", "private, no-store")
	} else if res.Set.Live || !res.Cacheable {
		w.Header().Set("Cache-Control", "no-cache")
	} else {
		w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d", s.Engine.Config.ResponseTTLSeconds))
	}
	var modtime time.Time
	if req.DirectURL != "" {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
	} else if !strings.HasSuffix(req.File, ".key") {
		modtime = s.mediaHeaders(w, req, res.Set.Live, response.ContentType, int64(len(response.Body)))
	}
	s.bytes.Add(uint64(len(response.Body)))
	http.ServeContent(s.outputPool.wrap(w), r, req.File, modtime, bytes.NewReader(response.Body))
	// Per-segment console output is expensive for long sessions. Keep
	// slow requests visible and make detailed traces available at debug.
	level := slog.LevelInfo
	if req.Segment > 0 && time.Since(start) < 2*time.Second {
		level = slog.LevelDebug
	}
	s.Log.Log(ctx, level, "request", "protocol", req.Protocol, "elapsed_ms", time.Since(start).Milliseconds(), "bytes", len(response.Body), "cache_hit", hit)
}

func (s *Server) responseCache(res *services.Result) (*cache.Cache[services.Response], time.Duration) {
	if !res.Set.Live {
		return s.Engine.Responses, time.Duration(s.Engine.Config.ResponseTTLSeconds) * time.Second
	}
	ttl := s.Engine.Config.LiveResponseTTLMS
	for _, options := range res.SegmentOptions {
		if options.DurationMS > 0 && ttl > options.DurationMS {
			ttl = options.DurationMS
		}
	}
	return s.Engine.LiveResponses, time.Duration(ttl) * time.Millisecond
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	s.failures.Add(1)
	code := 500
	var h *source.HTTPError
	switch {
	case errors.Is(err, services.ErrBadMapping):
		code = 503
	case errors.Is(err, services.ErrBadData):
		code = 404
	case errors.Is(err, services.ErrBadRequest):
		code = 400
	case errors.Is(err, os.ErrNotExist), errors.Is(err, transform.ErrNotFound):
		code = 404
	case errors.Is(err, os.ErrPermission):
		code = 403
	case errors.Is(err, context.DeadlineExceeded):
		code = 504
	case errors.Is(err, context.Canceled):
		return
	case errors.As(err, &h):
		if h.Status == 404 {
			code = 404
		} else {
			code = 502
		}
	case errors.Is(err, transform.ErrInvalid):
		code = 400
	case errors.Is(err, transform.ErrUnavailable):
		code = 503
	}
	message := err.Error()
	protocol, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if strings.Contains(r.URL.Path, directPrefix) {
		protocol = "direct"
		message = "direct media request failed"
	}
	s.Log.Error("request failed", "protocol_path", protocol, "status", code, "error", message)
	http.Error(w, http.StatusText(code), code)
}

func (s *Server) render(ctx context.Context, httpReq *http.Request, req mapping.Request, res *services.Result) (services.Response, error) {
	c := s.Engine.Config
	if req.PTSDelay > 0 {
		copyResult := *res
		copySet := *res.Set
		copySet.Sequences = append([]media.Sequence(nil), res.Set.Sequences...)
		for i, seq := range copySet.Sequences {
			copySet.Sequences[i].Movie = delayedMovie(seq.Movie, req.PTSDelay, outputTimescale(req))
		}
		copyResult.Set = &copySet
		res = &copyResult
	}
	m := res.Set.Sequences[0].Movie
	primary := primarySequence(res, req)
	segs := res.Segments[primary]
	if len(res.Set.Sequences) > 1 && req.Base != "master" && req.Base != "manifest" && req.Protocol != "mss" && req.Protocol != "hds" {
		m = combine(res.Set)
	}
	if req.Base == "init" && req.ClipIndex > 0 {
		first := res.Mapping.InitialClipIndex
		if first == 0 {
			first = 1
		}
		idx := req.ClipIndex - first
		if idx < 0 || idx >= len(m.Parts) {
			return services.Response{}, os.ErrNotExist
		}
		m = m.Parts[idx].Movie
	}
	base := s.manifestBase(httpReq, req)
	selector := selectorFor(req)
	o := hls.Options{Container: c.HLSContainer, ForceUnmuxed: c.HLSForceUnmuxed, Selector: selector, BaseURL: base, Live: res.Set.Live, EndList: res.Set.PresentationEnd, OutputIFrames: c.IFrames, PlaylistType: res.Mapping.PlaylistType}
	o.OutputID3Timestamps = c.HLSMPEGTSOutputID3Timestamps
	o.ID3Data = c.HLSMPEGTSID3Data
	o.AlignPTS = c.HLSMPEGTSAlignPTS
	o.SegmentMaxFrames = c.SegmentMaxFrames
	o.MaxOutputBytes = c.MaxResponseBytes
	o.SeparateIFrames = !res.Set.Live && len(m.Parts) == 0 && (m.DurationMS() > 60_000 || c.Mode != "local")
	o.AlignFrames = &c.TSAlignFrames
	o.InterleaveFrames = c.TSInterleaveFrames
	o.SequenceID = res.Set.Sequences[primary].ID
	o.OutputIV = &c.HLSEncryptionOutputIV
	if len(res.SegmentOptions) > primary {
		o.TimestampBaseMS = res.SegmentOptions[primary].FirstClipTimeMS
		o.NominalMaxMS = res.SegmentOptions[primary].DurationMS
		for _, duration := range res.SegmentOptions[primary].BootstrapMS {
			o.NominalMaxMS = max(o.NominalMaxMS, duration)
		}
	}
	if res.Mapping.ClosedCaptions != nil {
		o.ClosedCaptions = make([]hls.Caption, 0, len(res.Mapping.ClosedCaptions))
		for _, cc := range res.Mapping.ClosedCaptions {
			o.ClosedCaptions = append(o.ClosedCaptions, hls.Caption{ID: cc.ID, Label: cc.Label, Language: cc.Language})
		}
	}
	var info drm.Info
	var err error
	encrypted := c.EncryptionMethod != "" && c.EncryptionMethod != "none" || c.DRMURL != ""
	if encrypted {
		if err = s.Engine.ResolveDRM(ctx, req, res); err != nil {
			return services.Response{}, err
		}
		info = res.DRMInfos[0]
		if req.Protocol == "hls" && differentDRMKeys(res.DRMInfos) {
			if req.Base != "master" {
				return services.Response{}, fmt.Errorf("%w: multiplexed HLS requires one key; use separate rendition playlists", transform.ErrInvalid)
			}
			o.ForceUnmuxed = true
		}
		o.Key = info.Key
		o.KeyURI = c.EncryptionKeyURI
		if o.KeyURI == "" {
			o.KeyURI = "encryption" + selector + ".key"
		}
		o.EncryptionMethod = c.EncryptionMethod
		o.KeyFormat = c.EncryptionKeyFormat
		o.KeyFormatVersions = c.EncryptionKeyFormatVersions
		if len(info.IV) == 16 && c.DRMURL != "" {
			o.IV = info.IV
		}
		if strings.HasSuffix(req.File, ".key") {
			return services.Response{Body: info.Key, ContentType: "application/octet-stream"}, nil
		}
	}
	if req.DirectURL == "" && !req.Friendly && c.SegmentsBaseURL != "" && req.Base == "index" {
		o.BaseURL = c.SegmentsBaseURL
	}
	o.Container = hls.Container(m, o)
	if strings.HasSuffix(req.File, ".m4s") {
		o.Container = "fmp4"
	}
	if encrypted && o.Container == "fmp4" && c.EncryptionMethod == "aes-128" {
		o.IV = info.IV
		if len(o.IV) == 0 {
			o.IV = s.Engine.FMP4IV(req, res, res.Set.Sequences[0].Index)
		}
		if c.DRMURL == "" || len(info.IV) == 0 {
			yes := true
			o.OutputIV = &yes
		}
	}
	var out []byte
	mime := "application/octet-stream"
	seg := media.Segment{}
	if req.Segment > 0 && req.Base != "iframe" {
		found := false
		for _, v := range segs {
			if v.Index == req.Segment {
				seg = v
				found = true
				break
			}
		}
		if !found {
			return services.Response{}, os.ErrNotExist
		}
		m, seg, err = packager.PrepareSegment(m, seg, false)
		if err != nil {
			return services.Response{}, err
		}
		if err = media.ValidateSegment(m, seg, c.SegmentMaxFrames); err != nil {
			return services.Response{}, err
		}
	}
	if req.Segment > 0 && req.Base != "iframe" {
		var n int64
		spans := make(map[*source.Remote]segmentSpan)
		for _, t := range m.Tracks {
			for _, v := range media.SamplesInSegment(t, seg) {
				n += int64(v.Size) + 32
				if req.Protocol == "hls" && req.Base == "seg" {
					addSpan(spans, t, v)
				}
			}
		}
		if n > c.MaxResponseBytes {
			return services.Response{}, errors.New("segment exceeds response size limit")
		}
		var planned int64
		for rd, span := range spans {
			length := span.end - span.start
			if length > span.bytes*2 || length > source.MaxHTTPBufferSize-planned {
				continue
			}
			planned += length
			if err := rd.Prefetch(span.start, length); err != nil {
				return services.Response{}, err
			}
		}
	}
	var pssh [][]byte
	sequencePSSH := map[int][][]byte{}
	if encrypted {
		seen := map[string]bool{}
		for i, seqInfo := range res.DRMInfos {
			for _, p := range seqInfo.PSSH {
				b, e := drm.PSSHBox(p)
				if e != nil {
					return services.Response{}, e
				}
				sequencePSSH[i] = append(sequencePSSH[i], b)
				if !seen[string(b)] {
					pssh = append(pssh, b)
					seen[string(b)] = true
				}
			}
		}
	}
	if encrypted && (req.Protocol == "dash" || (req.Protocol == "hls" && o.Container == "fmp4" && (c.EncryptionMethod == "sample-aes" || c.EncryptionMethod == "sample-aes-cenc"))) {
		scheme := "cenc"
		if c.EncryptionMethod == "sample-aes" {
			scheme = "cbcs"
		}
		if req.Segment > 0 && len(res.Set.Sequences) > 1 {
			var protected media.MediaSet
			for i, sequence := range res.Set.Sequences {
				movie, segment, x := packager.PrepareSegment(sequence.Movie, seg, false)
				if x != nil {
					return services.Response{}, x
				}
				movie, x = encryptSegment(ctx, movie, segment, req, res.DRMInfos[i], scheme, c.ClearLeadSegments, c.NALThreshold)
				if x != nil {
					return services.Response{}, x
				}
				sequence.Movie = movie
				protected.Sequences = append(protected.Sequences, sequence)
			}
			m = combine(&protected)
		} else if req.Segment > 0 {
			m, err = encryptSegment(ctx, m, seg, req, info, scheme, c.ClearLeadSegments, c.NALThreshold)
		} else if req.Base == "init" && len(res.Set.Sequences) > 1 {
			var protected media.MediaSet
			for i, sequence := range res.Set.Sequences {
				movie := sequence.Movie
				if req.ClipIndex > 0 {
					first := res.Mapping.InitialClipIndex
					if first == 0 {
						first = 1
					}
					idx := req.ClipIndex - first
					if idx < 0 || idx >= len(movie.Parts) {
						return services.Response{}, os.ErrNotExist
					}
					movie = movie.Parts[idx].Movie
				}
				movie, x := drm.EncryptedInit(movie, res.DRMInfos[i], scheme)
				if x != nil {
					return services.Response{}, x
				}
				if req.Protocol == "dash" && c.ClearLeadSegments > 0 {
					drm.SetClearLead(movie, true)
				}
				sequence.Movie = movie
				protected.Sequences = append(protected.Sequences, sequence)
			}
			m = combine(&protected)
		} else {
			m, err = drm.EncryptedInit(m, info, scheme)
			if err == nil && req.Protocol == "dash" && c.ClearLeadSegments > 0 {
				drm.SetClearLead(m, true)
			}
		}
		if err != nil {
			return services.Response{}, err
		}
		if req.Base == "manifest" {
			copySet := *res.Set
			copySet.Sequences = append([]media.Sequence(nil), res.Set.Sequences...)
			for i, seq := range copySet.Sequences {
				copySet.Sequences[i].Movie, err = drm.EncryptedInit(seq.Movie, res.DRMInfos[i], scheme)
				if err != nil {
					return services.Response{}, err
				}
			}
			res.Set = &copySet
		}
	}
	switch req.Protocol {
	case "hls":
		switch req.Base {
		case "master":
			out, err = hls.Master(res.Set, o)
			mime = "application/vnd.apple.mpegurl"
		case "index":
			// The metadata estimate counts every nominal slot. Alignment can
			// skip slots inside a long GOP, so the estimate would advertise
			// unavailable URLs and give the player the wrong seek positions.
			playlistSegments := res.ManifestSegments[primary]
			if res.SegmentOptions[primary].AlignToKeyframes {
				playlistSegments = segs
			}
			out, err = hls.Playlist(m, playlistSegments, o)
			mime = "application/vnd.apple.mpegurl"
		case "iframes":
			if !c.IFrames {
				return services.Response{}, os.ErrNotExist
			}
			out, err = hls.IFrames(ctx, m, segs, o)
			mime = "application/vnd.apple.mpegurl"
		case "init":
			out, err = mp4.Init(m)
			for _, p := range pssh {
				out = append(out, p...)
			}
			if err == nil && encrypted && c.EncryptionMethod == "aes-128" {
				out, err = drm.AES128Encrypt(out, info.Key, o.IV)
			}
			mime = "video/mp4"
		case "seg":
			if strings.HasSuffix(req.File, ".vtt") {
				out, err = subtitleSegment(m, seg)
				mime = "text/vtt"
			} else {
				out, err = hls.Segment(ctx, m, seg, o)
				mime = "video/mp2t"
				if o.Container == "fmp4" {
					mime = "video/mp4"
				}
			}
		case "iframe":
			if !c.IFrames {
				return services.Response{}, os.ErrNotExist
			}
			if encrypted {
				return services.Response{}, os.ErrNotExist
			}
			if strings.HasSuffix(req.File, ".ts") {
				o.Container = "mpegts"
				mime = "video/mp2t"
			} else {
				mime = "video/mp4"
			}
			out, err = hls.IFrameSegment(ctx, m, req.Segment, o)
		default:
			err = os.ErrNotExist
		}
	case "dash":
		dashOpts := dash.Options{Version: req.Version, BaseURL: base, Live: res.Set.Live, EndList: res.Set.PresentationEnd, PSSH: pssh, SequencePSSH: sequencePSSH, SubtitleFormat: c.DASHSubtitleFormat, ManifestFormat: c.DASHManifestFormat, Profiles: c.DASHProfiles, SegmentDurationMS: c.SegmentDurationMS, TrackSegments: func(sequence int, t *media.Track) ([]media.Segment, error) {
			return trackSegments(res, sequence, t, true)
		}}
		dashOpts.DuplicateBitrateThreshold = c.DASHDuplicateBitrateThreshold
		dashOpts.WritePlayReadyKID = c.DASHWritePlayReadyKID
		dashOpts.UseBaseURLTag = c.DASHUseBaseURLTag
		switch req.Base {
		case "manifest":
			set := *res.Set
			if set.Live && len(res.SegmentOptions) > 0 {
				// Our fragments and SegmentTimeline are relative to the clipped
				// movie, so availabilityStartTime must share that same origin.
				set.FirstClipTime = res.SegmentOptions[0].FirstClipTimeMS
			}
			out, err = dash.Manifest(&set, res.ManifestSegments, dashOpts)
			mime = "application/dash+xml"
		case "init":
			out, err = dash.Init(m, dashOpts)
			if c.DASHInitPSSH {
				for _, p := range pssh {
					out = append(out, p...)
				}
			}
			mime = "video/mp4"
		case "seg", "fragment":
			out, err = dash.Segment(ctx, m, seg, dashOpts)
			mime = "video/mp4"
		case "sub":
			out, err = subtitleSegment(m, media.Segment{StartMS: 0, EndMS: m.DurationMS()})
			mime = "text/vtt"
		default:
			err = os.ErrNotExist
		}
	case "hds":
		out, mime, err = s.hds(ctx, req, res, m, base)
	case "mss":
		out, mime, err = s.mss(ctx, req, res, m)
	case "mp4":
		out, err = mp4.Progressive(ctx, m)
		mime = "video/mp4"
	case "thumb":
		if s.Engine.Transforms == nil {
			return services.Response{}, transform.ErrUnavailable
		}
		name := req.TransformFile
		if name == "" {
			name = req.File
		}
		opts, x := thumbOptions(name, c.AccurateThumbnails)
		if x != nil {
			return services.Response{}, x
		}
		opts.GOPWindowSet = true
		opts.GOPLookAheadMS = c.GOPLookAheadMS
		opts.GOPLookBehindMS = c.GOPLookBehindMS
		if strings.HasPrefix(name, "thumb--") {
			opts.OffsetMS += m.DurationMS()
		} else if !strings.HasPrefix(name, "thumb-+") && res.Set.Live && len(res.SegmentOptions) > 0 {
			opts.OffsetMS -= res.SegmentOptions[0].FirstClipTimeMS
		}
		out, err = s.Engine.Transforms.Thumbnail(ctx, m, opts)
		mime = "image/jpeg"
	case "sprite":
		if s.Engine.Transforms == nil {
			return services.Response{}, transform.ErrUnavailable
		}
		name := req.TransformFile
		if name == "" {
			name = req.File
		}
		opts, x := spriteOptions(name, c)
		if x != nil {
			return services.Response{}, x
		}
		if strings.HasSuffix(req.File, ".vtt") {
			out, err = transform.SpriteVTT(m, opts)
			mime = "text/vtt; charset=utf-8"
		} else {
			out, err = s.Engine.Transforms.Sprite(ctx, m, opts)
			mime = "image/jpeg"
		}
	case "volume_map":
		if s.Engine.Transforms == nil {
			return services.Response{}, transform.ErrUnavailable
		}
		out, err = s.Engine.Transforms.VolumeMap(ctx, m, transform.VolumeOptions{IntervalMS: c.VolumeIntervalMS})
		mime = "text/csv"
	}
	if req.Protocol == "dash" && req.Base != "manifest" && req.Base != "sub" {
		kind := "video"
		if len(m.Tracks) == 1 {
			kind = m.Tracks[0].Type
		}
		if strings.HasSuffix(req.File, ".webm") {
			mime = "video/webm"
			if kind == "audio" {
				mime = "audio/webm"
			}
		} else if kind == "audio" {
			mime = "audio/mp4"
		} else if kind == "subtitle" {
			mime = "application/mp4"
		}
	}
	return services.Response{Body: out, ContentType: mime}, err
}

func differentDRMKeys(infos []drm.Info) bool {
	if len(infos) < 2 {
		return false
	}
	for _, info := range infos[1:] {
		if !bytes.Equal(info.Key, infos[0].Key) || !bytes.Equal(info.KeyID, infos[0].KeyID) {
			return true
		}
	}
	return false
}
func encryptSegment(ctx context.Context, m *media.Movie, seg media.Segment, req mapping.Request, info drm.Info, scheme string, clearLead, threshold int) (*media.Movie, error) {
	if req.Protocol == "dash" && req.Segment <= clearLead {
		return drm.ClearLeadSegment(m, seg, info, scheme)
	}
	if req.Protocol == "dash" && strings.HasSuffix(req.File, ".webm") {
		return drm.EncryptWebMSegment(ctx, m, seg, info)
	}
	if req.Protocol == "dash" {
		return drm.EncryptSegmentWithNALThreshold(ctx, m, seg, info, scheme, threshold)
	}
	return drm.EncryptSegment(ctx, m, seg, info, scheme)
}

func trackSegments(res *services.Result, sequence int, track *media.Track, manifest bool) ([]media.Segment, error) {
	original := res.Set.Sequences[sequence].Movie
	mm := *original
	for _, t := range original.Tracks {
		if t.Type == track.Type && (t.Index == track.Index || t.ID == track.ID) {
			mm.Tracks = []*media.Track{t}
			mm.Timescale = t.Timescale
			mm.Duration = t.Duration
			break
		}
	}
	opts := res.SegmentOptions[sequence]
	if manifest {
		return segmenter.BuildManifest(&mm, opts)
	}
	opts.Accurate = true
	return segmenter.Build(&mm, opts)
}

// The legacy pN suffix is expressed in the output protocol's clock, not in
// milliseconds. Keep decoding times and source metadata intact when delaying
// presentation; request results and cached metadata can share source tracks.
func outputTimescale(req mapping.Request) uint32 {
	if strings.HasSuffix(req.File, ".vtt") || strings.HasSuffix(req.File, ".ttml") {
		return 1000
	}
	switch req.Protocol {
	case "hls", "dash":
		return 90000
	case "mss":
		return 10000000
	default:
		return 1000
	}
}
func delayedMovie(m *media.Movie, delay, timescale uint32) *media.Movie {
	out := *m
	out.Tracks = make([]*media.Track, len(m.Tracks))
	for i, track := range m.Tracks {
		t := *track
		delta := media.RescaleRound(int64(delay), timescale, t.Timescale)
		t.Samples = append([]media.Sample(nil), track.Samples...)
		for j := range t.Samples {
			t.Samples[j].PTS += delta
		}
		t.SourcePreroll = append([]media.Sample(nil), track.SourcePreroll...)
		for j := range t.SourcePreroll {
			t.SourcePreroll[j].PTS += delta
		}
		out.Tracks[i] = &t
	}
	out.Parts = append([]media.Part(nil), m.Parts...)
	for i, part := range out.Parts {
		out.Parts[i].Movie = delayedMovie(part.Movie, delay, timescale)
	}
	return &out
}

// A muxed HLS request may list an external audio sequence first. Its AAC
// packet grid cannot define random access points for the video.
func primarySequence(res *services.Result, req mapping.Request) int {
	if req.Protocol == "hls" && len(res.Set.Sequences) > 1 && req.Base != "master" {
		for i, seq := range res.Set.Sequences {
			for _, t := range seq.Movie.Tracks {
				if t.Type == "video" {
					return i
				}
			}
		}
	}
	return 0
}

func combine(set *media.MediaSet) *media.Movie {
	m := &media.Movie{Timescale: 1000}
	for _, seq := range set.Sequences {
		if d := seq.Movie.DurationMS(); d > m.Duration {
			m.Duration = d
		}
		for _, t := range seq.Movie.Tracks {
			tt := *t
			tt.ID = uint32(len(m.Tracks) + 1)
			m.Tracks = append(m.Tracks, &tt)
		}
	}
	return m
}
func selectorFor(r mapping.Request) string {
	base := strings.TrimSuffix(r.File, path.Ext(r.File))
	if r.Base == "seg" {
		p := strings.SplitN(base, "-", 3)
		if len(p) > 2 {
			return "-" + p[2]
		}
		return ""
	}
	return strings.TrimPrefix(base, r.Base)
}

var thumbRE = regexp.MustCompile(`^thumb-([+-]?\d+)(?:-w(\d+))?(?:-h(\d+))?\.jpe?g$`)
var spriteRE = regexp.MustCompile(`^sprite-(\d+)(?:-w(\d+))?(?:-h(\d+))?\.jpe?g$`)

func thumbOptions(s string, accurate bool) (transform.ThumbOptions, error) {
	p := thumbRE.FindStringSubmatch(s)
	if p == nil {
		return transform.ThumbOptions{}, transform.ErrInvalid
	}
	ms, e := strconv.ParseInt(p[1], 10, 64)
	if e != nil {
		return transform.ThumbOptions{}, e
	}
	w, _ := strconv.Atoi(p[2])
	h, _ := strconv.Atoi(p[3])
	return transform.ThumbOptions{OffsetMS: ms, Width: w, Height: h, Accurate: accurate}, nil
}
func spriteOptions(s string, c config.Config) (transform.SpriteOptions, error) {
	o := transform.SpriteOptions{Columns: c.SpriteColumns, Rows: c.SpriteRows, Width: c.SpriteTileWidth, Height: c.SpriteTileHeight, IntervalMS: c.SpriteIntervalMS, ImagePattern: "sprite-%d.jpg"}
	if s == "sprite.vtt" {
		return o, nil
	}
	p := spriteRE.FindStringSubmatch(s)
	if p == nil {
		return o, transform.ErrInvalid
	}
	o.Page, _ = strconv.Atoi(p[1])
	if p[2] != "" {
		o.Width, _ = strconv.Atoi(p[2])
	}
	if p[3] != "" {
		o.Height, _ = strconv.Atoi(p[3])
	}
	return o, nil
}
func parseNumber(s string) int {
	p := strings.Split(s, "-")
	if len(p) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSuffix(p[1], path.Ext(p[1])))
	return n
}
func subtitleSegment(m *media.Movie, seg media.Segment) ([]byte, error) {
	return subtitlesForMovie(m, seg)
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("reset") == "1" {
		s.cacheGroups(true)
		for _, z := range s.zones {
			z.resolve.snapshot(true)
			z.render.snapshot(true)
		}
		s.rejected.Store(0)
		s.requests.Store(0)
		s.failures.Store(0)
		s.bytes.Store(0)
		s.elapsed.Store(0)
		s.maxElapsed.Store(0)
		s.maxTime.Store(0)
		_, _ = w.Write([]byte("OK\r\n"))
		return
	}
	groups := s.cacheGroups(false)
	if r.URL.Query().Get("format") == "prom" {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		s.resourceMetrics(w)
		fmt.Fprintf(w, "nginx_vod_build_info{version=%q} 1\n", s.Version)
		fmt.Fprintf(w, "go_vod_requests_total %d\ngo_vod_errors_total %d\ngo_vod_response_bytes_total %d\n", s.requests.Load(), s.failures.Load(), s.bytes.Load())
		for name, st := range groups {
			values := []struct {
				name  string
				value uint64
			}{{"store_ok", st.StoreOK}, {"store_bytes", st.StoreBytes}, {"store_err", st.StoreErr}, {"store_exists", st.StoreExists}, {"fetch_hit", st.FetchHit}, {"fetch_bytes", st.FetchBytes}, {"fetch_miss", st.FetchMiss}, {"evicted", st.Evicted}, {"evicted_bytes", st.EvictedBytes}, {"reset", st.Reset}, {"entries", st.Entries}, {"data_size", st.DataSize}}
			for _, value := range values {
				fmt.Fprintf(w, "vod_cache_%s{cache=%q} %d\n", value.name, name, value.value)
			}
		}
		fmt.Fprintf(w, "vod_perf_counter_sum{action=\"request\"} %d\nvod_perf_counter_count{action=\"request\"} %d\nvod_perf_counter_max{action=\"request\"} %d\nvod_perf_counter_max_time{action=\"request\"} %d\nvod_perf_counter_max_pid{action=\"request\"} %d\n", s.elapsed.Load(), s.requests.Load(), s.maxElapsed.Load(), s.maxTime.Load(), os.Getpid())
		s.writeZones(w, true)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, "<?xml version=\"1.0\"?><vod><version>%s</version>", s.Version)
	for name, v := range groups {
		fmt.Fprintf(w, "<%s><store_ok>%d</store_ok><store_bytes>%d</store_bytes><store_err>%d</store_err><store_exists>%d</store_exists><fetch_hit>%d</fetch_hit><fetch_bytes>%d</fetch_bytes><fetch_miss>%d</fetch_miss><evicted>%d</evicted><evicted_bytes>%d</evicted_bytes><reset>%d</reset><entries>%d</entries><data_size>%d</data_size></%s>", name, v.StoreOK, v.StoreBytes, v.StoreErr, v.StoreExists, v.FetchHit, v.FetchBytes, v.FetchMiss, v.Evicted, v.EvictedBytes, v.Reset, v.Entries, v.DataSize, name)
	}
	fmt.Fprintf(w, "<performance_counters><request><sum>%d</sum><count>%d</count><max>%d</max><max_time>%d</max_time><max_pid>%d</max_pid></request>", s.elapsed.Load(), s.requests.Load(), s.maxElapsed.Load(), s.maxTime.Load(), os.Getpid())
	s.writeZones(w, false)
	fmt.Fprint(w, "</performance_counters></vod>")
}

// Keep the encryption and subtitle dependencies together with HTTP adapters.
