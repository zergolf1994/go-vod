package services

import (
	"bytes"
	"context"
	"encoding/json"
	"go-vod/internal/config"
	"go-vod/internal/drm"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestDRMURLSetUsesOriginalSourceAndBoundedResponses(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.mp4", fixtureMP4(t, 1, 1))
	writeTestFile(t, dir, "b.mp4", fixtureMP4(t, 1, 2))
	var mu sync.Mutex
	var sources []string
	license := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sources = append(sources, r.URL.Query().Get("source"))
		mu.Unlock()
		if r.URL.Query().Get("id") != r.URL.Query().Get("source") {
			t.Error("sequence id fallback mismatch")
		}
		_ = json.NewEncoder(w).Encode([]drm.Info{{Key: bytes.Repeat([]byte{3}, 16), KeyID: bytes.Repeat([]byte{4}, 16)}})
	}))
	defer license.Close()
	c := config.Defaults()
	c.Mode = "local"
	c.MediaRoot = dir
	c.DRMURL = license.URL + "/?source=$vod_suburi&id=$vod_sequence_id"
	e, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	req := requestFor(t, "/dash/,a,b,.mp4.urlset/manifest.mpd")
	r, err := e.Resolve(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err = e.ResolveDRM(context.Background(), req, r); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(sources) != 2 || sources[0] != "a.mp4" || sources[1] != "b.mp4" {
		t.Error("original DRM sources", sources)
	}
	mu.Unlock()
	c.MaxDRMInfoBytes = 16
	small, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer small.Close()
	r.DRMInfos = nil
	if err = small.ResolveDRM(context.Background(), req, r); err == nil {
		t.Fatal("oversized DRM response accepted")
	}
}
