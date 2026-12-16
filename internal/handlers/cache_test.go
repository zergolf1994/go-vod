package handlers

import (
	"encoding/json"
	"go-vod/internal/config"
	"go-vod/internal/mapping"
	"go-vod/internal/media"
	"go-vod/internal/segmenter"
	"go-vod/internal/services"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestIndependentLiveMappingStatus(t *testing.T) {
	c := config.Defaults()
	budget := int64(1 << 20)
	c.LiveMappingCacheBytes = &budget
	e, err := services.New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.LiveMappings.Put("live", &mapping.Set{}, 100, time.Minute)
	h := New(e, nil, "test")
	w := httptest.NewRecorder()
	h.status(w, httptest.NewRequest(http.MethodGet, "/vod_status?format=prom", nil))
	if !strings.Contains(w.Body.String(), `vod_cache_entries{cache="live_mapping_cache"} 1`) || !strings.Contains(w.Body.String(), `vod_cache_entries{cache="mapping_cache"} 0`) {
		t.Fatal("live mapping status does not reflect independent stores", w.Body.String())
	}
	h.status(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/vod_status?reset=1", nil))
	if st := e.LiveMappings.Stats(); st.Reset != 1 || st.StoreOK != 0 || st.Entries != 1 {
		t.Fatal("live mapping reset changed entries or missed counters", st)
	}
}

func TestLiveCacheStoresPlaylistsAndNotifiesOnEverySegment(t *testing.T) {
	root := fixture(t)
	set := mapping.Set{PlaylistType: "live", FirstClipTime: time.Now().Add(-time.Minute).UnixMilli(), Notifications: []mapping.Notification{{Offset: 0, ID: "begin"}}, Sequences: []mapping.Sequence{{Clips: []mapping.Clip{{Type: "source", Path: "av.mp4"}}}}}
	write := func() {
		data, _ := json.Marshal(set)
		if err := os.WriteFile(filepath.Join(root, "list.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	var notifications atomic.Int32
	notify := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { notifications.Add(1); w.WriteHeader(204) }))
	defer notify.Close()
	zero := int64(0)
	c := config.Defaults()
	c.Mode = "mapped"
	c.MappingURL = root
	c.MediaRoot = root
	c.SegmentDurationMS = 1000
	c.LiveResponseTTLMS = 10000
	c.LiveResponseCacheBytes = 1 << 20
	c.ResponseCacheBytes = &zero
	c.MetadataCacheBytes = &zero
	c.MappingCacheBytes = &zero
	c.NotificationURL = notify.URL + "/?id=$vod_notification_id"
	e, err := services.New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	handler := New(e, nil, "test")
	s := httptest.NewServer(handler)
	defer s.Close()
	get(t, s, "/hls/list.json/seg-1-v1-a1.ts")
	get(t, s, "/hls/list.json/seg-1-v1-a1.ts")
	if st := e.LiveResponses.Stats(); st.Entries != 0 || st.FetchHit != 0 {
		t.Errorf("live segments entered the response cache: %+v", st)
	}
	get(t, s, "/hls/list.json/index-v1-a1.m3u8")
	get(t, s, "/hls/list.json/index-v1-a1.m3u8")
	if e.LiveResponses.Stats().FetchHit != 1 || e.Responses.Stats().Entries != 0 || e.Metadata.Stats().Entries != 0 || e.Mappings.Stats().Entries != 0 {
		t.Fatalf("independent cache policy: live=%+v vod=%+v metadata=%+v mapping=%+v", e.LiveResponses.Stats(), e.Responses.Stats(), e.Metadata.Stats(), e.Mappings.Stats())
	}
	if notifications.Load() != 2 {
		t.Fatal("missing segment notification", notifications.Load())
	}
	// Mapping identity changes even when the completed segment plan is equal.
	set.ID = "updated"
	write()
	get(t, s, "/hls/list.json/index-v1-a1.m3u8")
	if e.LiveResponses.Stats().FetchHit != 1 || e.LiveResponses.Stats().Entries != 2 {
		t.Fatal("live cache ignored mapping identity", e.LiveResponses.Stats())
	}
	_, ttl := handler.responseCache(&services.Result{Set: &media.MediaSet{Live: true}, SegmentOptions: []segmenter.Options{{DurationMS: 1000}, {DurationMS: 500}}})
	if ttl != 500*time.Millisecond {
		t.Fatal("live TTL not bounded to shortest segment", ttl)
	}
	status, _ := get(t, s, "/vod_status?format=prom")
	for _, name := range []string{"live_response_cache", "dynamic_mapping_cache"} {
		if !strings.Contains(string(status), `vod_cache_entries{cache="`+name+`"}`) {
			t.Fatal("missing real cache stats", name)
		}
	}
}

func TestOptionalLiveCacheAndErrors(t *testing.T) {
	c := config.Defaults()
	c.MediaRoot = t.TempDir()
	e, err := services.New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, nil, "test")
	if _, ttl := s.responseCache(&services.Result{Set: &media.MediaSet{Live: true}}); ttl != 0 {
		t.Fatal("live cache must be opt-in")
	}
	for _, tt := range []struct {
		err  error
		code int
	}{{services.ErrBadMapping, 503}, {services.ErrBadData, 404}, {services.ErrBadRequest, 400}} {
		w := httptest.NewRecorder()
		s.fail(w, httptest.NewRequest("GET", "/hls/a/index.m3u8", nil), tt.err)
		if w.Code != tt.code {
			t.Fatal(tt.err, w.Code)
		}
	}
}
