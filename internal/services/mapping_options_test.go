package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"go-vod/internal/config"
	"go-vod/internal/mapping"
)

func TestMappingWrapperTemplateOverlayAndHookCache(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "av.mp4", fixtureMP4(t, 1, 7))
	var hooks atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/lookup":
			if r.URL.Query().Get("id") != "av.json" {
				t.Errorf("mapping template query %s", r.URL.RawQuery)
			}
			fmt.Fprint(w, "PATH[av.mp4]")
		case "/dynamic":
			hooks.Add(1)
			fmt.Fprint(w, `{"type":"source","path":"av.mp4"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	prefix, postfix := "PATH[", "]"
	c := config.Defaults()
	c.Mode = "mapped"
	c.MappingURL = upstream.URL
	c.MediaRoot = dir
	c.Mapping.URL = upstream.URL + "/lookup?id=$vod_suburi"
	c.Mapping.PathResponsePrefix = &prefix
	c.Mapping.PathResponsePostfix = &postfix
	c.Mapping.Override = json.RawMessage(`{"sequences":[{"label":"overridden"}]}`)
	c.Mapping.DynamicCacheBytes = 8 << 20
	c.Mapping.DynamicTTLSeconds = 60
	e, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	r, err := e.Resolve(context.Background(), requestFor(t, "/hls/av.json/master.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	if r.Set.Sequences[0].Label != "overridden" {
		t.Fatal("overlay not applied")
	}
	for i := 0; i < 2; i++ {
		var clip mapping.Clip
		if err = e.getHookJSON(context.Background(), upstream.URL+"/dynamic", &clip); err != nil {
			t.Fatal(err)
		}
	}
	if hooks.Load() != 1 {
		t.Fatalf("hook cache missed: %d", hooks.Load())
	}
}

func TestAppliedCompactDynamicMapping(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "av.mp4", fixtureMP4(t, 1, 8))
	data := []byte(`{"durations":[1000],"sequences":[{"clips":[{"type":"dynamic","id":"ad"}]}]}`)
	if err := os.WriteFile(filepath.Join(dir, "av.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	c := config.Defaults()
	c.Mode = "mapped"
	c.MappingURL = dir
	c.MediaRoot = dir
	c.SegmentDurationMS = 1000
	c.Mapping.ApplyDynamicMapping = "ad-1-0-av.mp4-1000"
	e, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	r, err := e.Resolve(context.Background(), requestFor(t, "/hls/av.json/seg-1-v1-a1.ts"))
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	if _, err = e.Resolve(context.Background(), requestFor(t, "/hls/av.json/master.m3u8")); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("manifest status %v", err)
	}
	e.Config.Mapping.ApplyDynamicMapping = "unknown-1-0-av.mp4-1000"
	// Known entries must not be silently applied to a different dynamic clip.
	if _, err = e.Resolve(context.Background(), requestFor(t, "/hls/av.json/seg-1-v1-a1.ts")); err == nil {
		t.Fatal("accepted unknown dynamic id")
	}
}
