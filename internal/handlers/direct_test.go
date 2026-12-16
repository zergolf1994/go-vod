package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strings"
	"testing"

	"go-vod/internal/config"
	"go-vod/internal/mapping"
	"go-vod/internal/services"
)

func directTestServer() *Server {
	c := config.Defaults()
	c.AllowDirectURL = true
	c.RemoteURL = "http://127.0.0.1:8896/api/files"
	return New(&services.Engine{Config: c}, nil, "test")
}

func directRedirect(t *testing.T, s *Server, public, raw, origin string) string {
	t.Helper()
	r := httptest.NewRequest("GET", public+"?url="+url.QueryEscape(origin), nil)
	w := httptest.NewRecorder()
	if _, ok := s.directRequest(w, r, raw); ok || w.Code != http.StatusTemporaryRedirect {
		t.Fatalf("expected redirect for %s, got %d %s", public, w.Code, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("unsafe redirect response %v", w.Header())
	}
	location := w.Header().Get("Location")
	if !strings.HasPrefix(location, "/") || strings.HasPrefix(location, "//") ||
		strings.ContainsAny(location, "?#") || strings.Contains(location, "private-token") ||
		strings.Contains(location, "127.0.0.1") || w.Body.Len() != 0 {
		t.Fatalf("unsafe redirect %q", location)
	}
	return location
}

func TestDirectEntryRoutes(t *testing.T) {
	s := directTestServer()
	const origin = "http://127.0.0.1:8896/api/files/abc/stream?sig=private-token&sign=%2B%3D"
	hash := sha256.Sum256([]byte(origin))
	for _, test := range []struct{ public, raw, prefix, suffix string }{
		{"/remote/hls/master.m3u8", "/hls/master.m3u8", "/remote/hls/", "/master.m3u8"},
		{"/vod/hls/clipFrom/80/index-v1-a1.m3u8", "/hls/clipFrom/80/index-v1-a1.m3u8", "/vod/hls/clipFrom/80/", "/index-v1-a1.m3u8"},
		{"/vod/dash/manifest.mpd", "/dash/manifest.mpd", "/vod/dash/", "/manifest.mpd"},
		{"/mss/Manifest", "/mss/Manifest", "/mss/", "/Manifest"},
		{"/hds/manifest.f4m", "/hds/manifest.f4m", "/hds/", "/manifest.f4m"},
		{"/thumb/thumb-100.jpg", "/thumb/thumb-100.jpg", "/thumb/", "/thumb-100.jpg"},
		{"/sprite/sprite.vtt", "/sprite/sprite.vtt", "/sprite/", "/sprite.vtt"},
		{"/volume_map/volume_map.csv", "/volume_map/volume_map.csv", "/volume_map/", "/volume_map.csv"},
		{"/mp4", "/mp4", "/mp4/", ""},
		{"/pd", "/mp4", "/pd/", ""},
	} {
		t.Run(test.public, func(t *testing.T) {
			location := directRedirect(t, s, test.public, test.raw, origin)
			if !strings.HasPrefix(location, test.prefix+directPrefix) || !strings.HasSuffix(location, test.suffix) {
				t.Fatalf("missing public prefix or item in %q", location)
			}
			token := strings.TrimSuffix(strings.TrimPrefix(location, test.prefix), test.suffix)
			p := strings.TrimSuffix(test.raw, test.suffix) + "/" + token + test.suffix
			req, err := s.parseRequest(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.decodeDirect(&req); err != nil {
				t.Fatal(err)
			}
			if req.DirectURL != origin || req.Source != hex.EncodeToString(hash[:]) || len(req.Sources) != 1 || req.Sources[0] != req.Source {
				t.Fatal("origin was not recovered with a stable, masked identity")
			}
			data, err := json.Marshal(req)
			if err != nil || strings.Contains(string(data), "private-token") || strings.Contains(string(data), token) {
				t.Fatal("cache identity exposes source URL or redirect token")
			}
		})
	}
}

func TestDirectTokenIntegrity(t *testing.T) {
	s := directTestServer()
	const entry = "/hls/master.m3u8"
	const origin = "https://example.org/movie.mp4"
	location := directRedirect(t, s, entry, entry, origin)
	if location == directRedirect(t, s, entry, entry, origin) {
		t.Fatal("nonce reuse")
	}
	token := path.Base(path.Dir(location))
	p := "/hls/" + token + "/seg-1-v1-a1.ts"
	req, err := mapping.ParseRequest(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := directTestServer().decodeDirect(&req); err == nil {
		t.Fatal("different server accepted token")
	}
	s.Engine.Config.AllowDirectURL = false
	if err := s.decodeDirect(&req); err == nil {
		t.Fatal("disabled direct URL accepted token")
	}
	s.Engine.Config.AllowDirectURL = true
	for _, raw := range []string{
		"/hls/" + token + "x/index.m3u8",
		"/hls/,movie.mp4," + token + ",.urlset/master.m3u8",
		"/hls/a/" + token + "/index.m3u8",
		"/hls/~url-!/index.m3u8",
		"/dash/" + token + "/manifest.mpd",
	} {
		r, err := s.parseRequest(raw)
		if err == nil && s.decodeDirect(&r) == nil {
			t.Fatalf("accepted invalid token route %q", raw)
		}
	}
	if err := s.decodeDirect(&req); err != nil || req.DirectURL != origin || req.Segment != 1 {
		t.Fatal("valid segment request rejected")
	}
}

func TestDirectRequestValidation(t *testing.T) {
	s := directTestServer()
	normal := "/hls/av.mp4/master.m3u8"
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", normal+"?v=2", nil)
	if p, ok := s.directRequest(w, r, normal); !ok || p != normal {
		t.Fatal("ordinary route was intercepted")
	}
	const query = "?url=https%3A%2F%2Fexample.com%2Fmovie.mp4"
	const entry = "/hls/master.m3u8"
	for _, target := range []string{
		entry + "?url=", entry + "?url=%zz", entry + query + "&url=more", entry + query + "&token=abc",
		entry + "?url=http://127.0.0.1:8896/private", entry + "?url=https://user:pass@example.org/clip",
		entry + query + strings.Repeat("a", maxDirectURL),
		normal + query, "/mp4/clip.mp4" + query, "/hls/encryption.key" + query,
		"/hls/index.jpg" + query, "/hls/../index.m3u8" + query, "/vod_status" + query,
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", target, nil)
		if _, ok := s.directRequest(w, r, r.URL.Path); ok || w.Code != http.StatusBadRequest ||
			w.Header().Get("Location") != "" || strings.Contains(w.Body.String(), "example") {
			t.Fatalf("unexpected response on %s: %d", r.URL.Path, w.Code)
		}
	}
}
