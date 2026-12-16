package handlers

import (
	"context"
	"go-vod/internal/config"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
)

func TestResourceLimitsAcrossLocations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := config.Defaults()
		c.MaxConcurrentRequests = 1
		c.Locations = []config.Location{{Prefix: "/mapped/", Config: c}}
		router, err := NewRouter(c, nil, "test")
		if err != nil {
			t.Fatal(err)
		}
		defer router.Close()
		s := router.root
		if !s.acquire(t.Context()) {
			t.Fatal("initial slot")
		}
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan bool, 2)
		go func() { result <- s.acquire(ctx) }()
		go func() { result <- s.acquire(ctx) }()
		synctest.Wait()
		if len(s.queue) != 2 {
			t.Fatal("missing pending requests")
		}
		request := func(p string) *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
			return w
		}
		if w := request("/mapped/hls/movie/index.m3u8"); w.Code != 503 || w.Header().Get("Retry-After") != "1" {
			t.Fatal(w.Code)
		}
		if w := request("/healthz"); w.Code != 200 {
			t.Fatal(w.Code)
		}
		if w := request("/vod_status?format=prom"); !strings.Contains(w.Body.String(), "go_vod_rejected_requests_total 1") {
			t.Fatal(w.Body.String())
		}
		cancel()
		if <-result || <-result || len(s.queue) != 0 {
			t.Fatal("abandoned requests retained")
		}
		if s.acquire(t.Context()) {
			t.Fatal("wait should time out")
		}
		s.release()
		if !s.acquire(t.Context()) {
			t.Fatal("slot leaked")
		}
		s.release()
	})
}
