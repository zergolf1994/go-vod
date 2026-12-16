package services

import (
	"context"
	"fmt"
	"go-vod/internal/config"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestIndependentLiveMappingCacheBudgets(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		vod, live               int64
		vodFetches, liveFetches int32
	}{
		{"live_only", 0, 1 << 20, 2, 1},
		{"vod_only", 1 << 20, 0, 1, 2},
		{"both", 2048, 2048, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var vodCalls, liveCalls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				kind := "vod"
				if strings.HasPrefix(r.URL.Path, "/live") {
					kind = "live"
					liveCalls.Add(1)
				} else {
					vodCalls.Add(1)
				}
				fmt.Fprintf(w, `{"playlistType":%q,"firstClipTime":1000,"sequences":[{"clips":[{"type":"source","path":"av.mp4"}]}]}`, kind)
			}))
			defer upstream.Close()
			c := config.Defaults()
			c.Mode, c.MappingURL = "mapped", upstream.URL
			c.MappingCacheBytes, c.LiveMappingCacheBytes = &tc.vod, &tc.live
			ttl := 60
			c.LiveMappingTTLSeconds = &ttl
			e, err := New(c)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			fetch := func(name string) {
				t.Helper()
				if _, err := e.resolveMapping(context.Background(), name); err != nil {
					t.Fatal(err)
				}
			}
			for i := 0; i < 2; i++ {
				fetch("vod.json")
				fetch("live.json")
			}
			if vodCalls.Load() != tc.vodFetches || liveCalls.Load() != tc.liveFetches {
				t.Fatalf("cache isolation: vod requests=%d live requests=%d", vodCalls.Load(), liveCalls.Load())
			}
			if tc.name == "both" {
				for i := 0; i < 20; i++ {
					fetch(fmt.Sprintf("vod-%d.json", i))
				}
				fetch("live.json")
				if liveCalls.Load() != 1 || e.LiveMappings.Stats().Entries != 1 || e.Mappings.Stats().Evicted == 0 {
					t.Fatalf("VOD pressure evicted live mapping: live=%+v vod=%+v", e.LiveMappings.Stats(), e.Mappings.Stats())
				}
			}
		})
	}
}

func TestLiveMappingTTLZeroAndSharedDefault(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"playlistType":"event","firstClipTime":1000,"sequences":[{"clips":[{"type":"source","path":"av.mp4"}]}]}`)
	}))
	defer upstream.Close()
	c := config.Defaults()
	c.Mode, c.MappingURL = "mapped", upstream.URL
	e, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if e.LiveMappings != nil {
		t.Fatal("default unexpectedly allocates a separate cache")
	}
	for i := 0; i < 2; i++ {
		if _, err = e.resolveMapping(context.Background(), "shared.json"); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 || e.Mappings.Stats().Entries != 1 {
		t.Fatal("shared default changed")
	}
	budget, ttl := int64(1<<20), 0
	c.LiveMappingCacheBytes, c.LiveMappingTTLSeconds = &budget, &ttl
	e2, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer e2.Close()
	for i := 0; i < 2; i++ {
		if _, err = e2.resolveMapping(context.Background(), "uncached.json"); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 3 || e2.LiveMappings.Stats().Entries != 0 || e2.Mappings.Stats().Entries != 0 {
		t.Fatal("zero live TTL cached event mapping")
	}
}
