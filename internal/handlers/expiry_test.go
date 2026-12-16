package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go-vod/internal/config"
	"go-vod/internal/mapping"
	"go-vod/internal/services"
)

const expiryTestDate = "Sun, 19 Nov 2000 08:52:00 GMT"

func expiryServer(t *testing.T, raw string) *Server {
	t.Helper()
	c := config.Defaults()
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	return New(&services.Engine{Config: c}, nil, "test")
}

func TestMediaHeadersRequestClasses(t *testing.T) {
	s := expiryServer(t, `{
		"vod_expires":"1h", "vod_expires_live":15, "vod_expires_live_time_dependent":0,
		"vod_last_modified":"Sun, 19 Nov 2000 08:52:00 GMT", "vod_last_modified_types":"*"
	}`)
	for _, tc := range []struct {
		path string
		live bool
		age  int
	}{
		{"/hls/demo/index-v1-a1.m3u8", false, 3600},
		{"/hls/demo/seg-1-v1-a1.ts", true, 3600},
		{"/thumb/demo/thumb-500.jpg", true, 3600},
		{"/dash/demo/fragment-1-v1.m4s", true, 3600},
		{"/hds/demo/frag-Seg1-Frag1", true, 3600},
		{"/mss/demo/QualityLevels(100)/Fragments(audio=0)", true, 3600},
		{"/hls/demo/master.m3u8", true, 15},
		{"/hls/demo/iframes-v1.m3u8", true, 15},
		{"/hls/demo/init-v1.mp4", true, 15},
		{"/hds/demo/manifest.f4m", true, 15},
		{"/hls/demo/index-v1-a1.m3u8", true, 0},
		{"/hds/demo/bootstrap.abst", true, 0},
		{"/mss/demo/Manifest", true, 0},
		{"/dash/demo/manifest.mpd", true, 0},
	} {
		t.Run(tc.path, func(t *testing.T) {
			req, err := mapping.ParseRequest(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			start := time.Now().Unix()
			modified := s.mediaHeaders(w, req, tc.live, "video/mp4", 0x102)
			end := time.Now().Unix()
			if got := w.Header().Get("Cache-Control"); got != fmt.Sprintf("max-age=%d", tc.age) {
				t.Errorf("Cache-Control = %q", got)
			}
			expires, err := http.ParseTime(w.Header().Get("Expires"))
			now := expires.Unix() - int64(tc.age)
			if err != nil || now < start || now > end {
				t.Errorf("unexpected Expires = %v (%v)", expires, err)
			}
			if tc.age == 3600 {
				if got := w.Header().Get("Last-Modified"); got != expiryTestDate {
					t.Errorf("Last-Modified = %q", got)
				}
			} else if modified.Unix() != now {
				t.Errorf("expected current modification time, got %v", modified)
			}
			if got := w.Header().Get("ETag"); got != fmt.Sprintf(`"%x-102"`, modified.Unix()) {
				t.Errorf("ETag = %q", got)
			}
		})
	}
}

func TestMediaHeadersKeepDefaults(t *testing.T) {
	for _, raw := range []string{`{}`, `{"vod_expires_live":10}`, `{"vod_last_modified":"Sun, 19 Nov 2000 08:52:00 GMT","vod_last_modified_types":["text/vtt"]}`} {
		s := expiryServer(t, raw)
		w := httptest.NewRecorder()
		w.Header().Set("Cache-Control", "public, max-age=60")
		modified := s.mediaHeaders(w, mapping.Request{Protocol: "hls", Base: "index"}, false, "video/mp4", 42)
		if !modified.IsZero() || len(w.Header()) != 1 || w.Header().Get("Cache-Control") != "public, max-age=60" {
			t.Errorf("%s changed headers: %v", raw, w.Header())
		}
	}
}

func TestMediaHeadersConditionalGet(t *testing.T) {
	s := expiryServer(t, `{"vod_last_modified":"Sun, 19 Nov 2000 08:52:00 GMT","vod_last_modified_types":["video/mp4"]}`)
	for _, header := range []string{"If-Modified-Since", "If-None-Match"} {
		w := httptest.NewRecorder()
		modified := s.mediaHeaders(w, mapping.Request{Protocol: "mp4"}, false, "video/mp4", 3)
		r := httptest.NewRequest(http.MethodGet, "/mp4/demo", nil)
		if header == "If-Modified-Since" {
			r.Header.Set(header, expiryTestDate)
		} else {
			r.Header.Set(header, w.Header().Get("ETag"))
		}
		http.ServeContent(w, r, "demo.mp4", modified, strings.NewReader("abc"))
		if w.Code != http.StatusNotModified || w.Body.Len() != 0 {
			t.Errorf("%s: status %d body=%q", header, w.Code, w.Body.String())
		}
	}
}
