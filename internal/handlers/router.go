package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"sort"
	"strings"

	"go-vod/internal/cache"
	"go-vod/internal/config"
	"go-vod/internal/mapping"
	"go-vod/internal/services"
)

type mount struct {
	prefix string
	server *Server
}

// Router dispatches by longest configured prefix. Only the internal parser sees
// the stripped path. Generated URLs and fallback requests keep the public path.
type Router struct {
	root   *Server
	mounts []mount
}

func NewRouter(c config.Config, log *slog.Logger, version string) (*Router, error) {
	// Reuse identical FFmpeg backends. Their job limits apply across
	// all routes inheriting the same transform configuration.
	type backendKey struct {
		path, temp, encoder string
		jobs, timeout       int
		size                int64
	}
	backends := map[backendKey]*services.Engine{}
	makeServer := func(cfg config.Config) (*Server, error) {
		e, err := services.New(cfg)
		if err != nil {
			return nil, err
		}
		if e.Transforms != nil {
			k := backendKey{cfg.FFmpegPath, cfg.TempDir, cfg.AACEncoder, cfg.TransformWorkers, cfg.TransformTimeoutSeconds, cfg.MaxResponseBytes}
			if checked := backends[k]; checked != nil {
				e.Transforms = checked.Transforms
			} else if err = e.Transforms.Check(context.Background()); err != nil {
				e.Close()
				return nil, fmt.Errorf("FFmpeg capability check failed: %w", err)
			} else {
				backends[k] = e
			}
		}
		return New(e, log, version), nil
	}
	root, err := makeServer(c)
	if err != nil {
		return nil, err
	}
	router := &Router{root: root}
	for _, loc := range c.Locations {
		child, err := makeServer(loc.Config)
		if err != nil {
			router.Close()
			return nil, fmt.Errorf("location %s: %w", loc.Prefix, err)
		}
		child.requestStats = root.requestStats
		child.bindZone(root.zones)
		root.peers = append(root.peers, child.Engine)
		router.mounts = append(router.mounts, mount{loc.Prefix, child})
	}
	sort.SliceStable(router.mounts, func(i, j int) bool { return len(router.mounts[i].prefix) > len(router.mounts[j].prefix) })
	return router, nil
}

func (d *Router) Close() {
	for _, m := range d.mounts {
		m.server.Engine.Close()
	}
	d.root.Engine.Close()
}

func (d *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if p == "/healthz" || p == "/health" || p == d.root.Engine.Config.StatusPath {
		d.root.ServeHTTP(w, r)
		return
	}
	// Refuse alternate path spellings before location selection. A player,
	// proxy and router must all resolve the same mount.
	if p == "" || !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\\x00\r\n") ||
		(p != "/" && path.Clean(p) != strings.TrimSuffix(p, "/")) || strings.Contains(strings.ToLower(r.URL.EscapedPath()), "%2f") {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	for _, m := range d.mounts {
		if tail, ok := strings.CutPrefix(p, m.prefix); ok {
			m.server.serve(w, r, "/"+tail)
			return
		}
	}
	if d.root.Engine.Config.LocationsOnly {
		http.NotFound(w, r)
		return
	}
	d.root.ServeHTTP(w, r)
}

func canonicalPath(raw, protocol string) string {
	switch protocol {
	case "none", "pd":
		protocol = "mp4"
	case "":
		if raw == "/pd" || strings.HasPrefix(raw, "/pd/") {
			return "/mp4" + raw[3:]
		}
		return raw
	}
	return "/" + protocol + raw
}

// .urlset may create new path components even when the original path was clean.
func validateSourcePaths(req mapping.Request) error {
	for _, name := range req.Sources {
		if name == "" || name == "." || name == ".." || strings.HasPrefix(name, "../") ||
			path.IsAbs(name) || path.Clean(name) != name || strings.ContainsAny(name, "\\\x00\r\n") {
			return errors.New("invalid expanded source path")
		}
	}
	return nil
}

type cacheStats interface {
	Stats() cache.Stats
	ResetStats()
}

func (s *Server) cacheGroups(reset bool) map[string]cache.Stats {
	groups := map[string]cache.Stats{}
	add := func(name string, store cacheStats) {
		if reset {
			store.ResetStats()
			return
		}
		v, st := groups[name], store.Stats()
		v.StoreOK += st.StoreOK
		v.StoreBytes += st.StoreBytes
		v.StoreErr += st.StoreErr
		v.StoreExists += st.StoreExists
		v.FetchHit += st.FetchHit
		v.FetchBytes += st.FetchBytes
		v.FetchMiss += st.FetchMiss
		v.Evicted += st.Evicted
		v.EvictedBytes += st.EvictedBytes
		v.Entries += st.Entries
		v.DataSize += st.DataSize
		v.Reset = max(v.Reset, st.Reset)
		groups[name] = v
	}
	collect := func(e *services.Engine) {
		add("metadata_cache", e.Metadata)
		if e.Probes != nil {
			add("source_probe_cache", e.Probes)
		}
		add("mapping_cache", e.Mappings)
		if e.LiveMappings != nil {
			add("live_mapping_cache", e.LiveMappings)
		}
		add("response_cache", e.Responses)
		add("live_response_cache", e.LiveResponses)
		add("drm_info_cache", e.DRMCache)
		add("dynamic_mapping_cache", e.DynamicMappings)
	}
	collect(s.Engine)
	for _, e := range s.peers {
		collect(e)
	}
	return groups
}
