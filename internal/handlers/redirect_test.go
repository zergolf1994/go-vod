package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"go-vod/internal/config"
	"go-vod/internal/mapping"
	"go-vod/internal/media"
	"go-vod/internal/services"
)

func TestRedirectURLTemplate(t *testing.T) {
	valid := []string{"", "https://cdn.example.test$request_uri", "http://127.0.0.1:7777$uri?source=$vod_suburi", "/edge$uri?map=$vod_dynamic_mapping", "/cdn?path=$request_uri"}
	for _, v := range valid {
		if err := config.ValidateRedirectURL(v); err != nil {
			t.Errorf("%s: %v", v, err)
		}
	}
	invalid := []string{"//evil.test", "/%2Fexample.test", "/\\evil.test", "javascript:alert(1)", "https://$host$uri", "https://$vod_suburi/file", "https://$uri", "$request_uri", "https://user@cdn.test/", "/x/$no_such_variable", "/x/${invalid}", "/x/$", "/x/%0D%0Afoo", "/x/\n#", "/x/$request_uri?bad=1", "/x#section"}
	for _, v := range invalid {
		if err := config.ValidateRedirectURL(v); err == nil {
			t.Errorf("accepted %q", v)
		}
	}
	source, err := url.Parse("/a%20b/seg-1.ts?x=1%202&y=3")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ tmpl, want string }{
		{"https://cdn.example.test$request_uri", "https://cdn.example.test/a%20b/seg-1.ts?x=1%202&y=3"},
		{"/edge${uri}?src=$vod_suburi", "/edge/a%20b/seg-1.ts?src=demo%26host%3Devil%2F%24uri"},
		{"/edge?source=$request_uri", "/edge?source=%2Fa%2520b%2Fseg-1.ts%3Fx%3D1%25202%26y%3D3"},
	} {
		got, err := config.ExpandRedirectURL(tc.tmpl, source, map[string]string{"vod_suburi": "demo&host=evil/$uri"})
		if err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v", tc.tmpl, got, err)
		}
	}
	for _, value := range []string{"/evil.test", "\\evil.test", "\r\nInjected", "/", "", strings.Repeat("a", 16<<10)} {
		if _, err := config.ExpandRedirectURL("/$vod_set_id/file", source, map[string]string{"vod_set_id": value}); err == nil {
			t.Errorf("accepted unsafe target with %d bytes", len(value))
		}
	}
}

func TestRedirectSegmentNotificationAndVariables(t *testing.T) {
	var count atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/start" {
			t.Errorf("unexpected notify path %s", r.URL.Path)
		}
		count.Add(1)
	}))
	defer api.Close()
	c := config.Defaults()
	c.NotificationURL = api.URL + "/$vod_notification_id"
	c.RedirectSegmentsURL = "https://cdn.example.test$uri?src=$vod_suburi&set=$vod_set_id&id=$vod_sequence_id&seq=$vod_sequence_index&p=$vod_request_params&dynamic=${vod_dynamic_mapping}"
	engine, err := services.New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	s := New(engine, nil, "test")
	p := "/hls/movie/seg-1-f2-v1-a2.ts"
	req, err := mapping.ParseRequest(p)
	if err != nil {
		t.Fatal(err)
	}
	res := &services.Result{
		Request:         req,
		Mapping:         &mapping.Set{ID: "set&more"},
		Set:             &media.MediaSet{Sequences: []media.Sequence{{Index: 2, ID: "en+us"}}},
		Segments:        [][]media.Segment{{{Index: 1, EndMS: 1000}}},
		Notifications:   []mapping.Notification{{ID: "start"}, {ID: "start"}, {ID: "late", Offset: 1000}},
		ResolvedDynamic: map[string]mapping.Clip{"ad": {Type: "concat", Paths: []string{"ad1.mp4"}, Durations: []int64{500}}},
	}
	serve := func(method string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, p+"?omit=private", nil)
		if !s.redirectSegment(r.Context(), w, r, req, res) {
			t.Fatal("no redirect")
		}
		return w
	}
	w := serve("GET")
	target, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if w.Code != 302 || w.Header().Get("Cache-Control") != "private, no-store" || target.Host != "cdn.example.test" || target.Path != p || count.Load() != 1 {
		t.Fatal(w.Code, target, count.Load())
	}
	q := target.Query()
	if len(q) != 6 || q.Get("src") != "movie" || q.Get("set") != "set&more" || q.Get("id") != "en+us" || q.Get("seq") != "2" || q.Get("p") != "1-f2-v1-a2" || q.Get("dynamic") != "ad-1-0-ad1.mp4-500" {
		t.Fatal(q)
	}
	if head := serve("HEAD"); head.Code != 302 || count.Load() != 1 || head.Body.Len() != 0 {
		t.Fatal("HEAD triggered a notification or response body")
	}
	res.ResolvedDynamic["ad"] = mapping.Clip{Type: "source", Path: "secret"}
	if bad := serve("GET"); bad.Code != 503 || bad.Header().Get("Location") != "" || strings.Contains(bad.Body.String(), "secret") || count.Load() != 1 {
		t.Fatal("unsafe mapping was exposed or sent to hook")
	}
	req.DirectURL = "https://media.example.test/private"
	r := httptest.NewRequest("GET", p, nil)
	if s.redirectSegment(r.Context(), httptest.NewRecorder(), r, req, res) {
		t.Fatal("direct URL redirected")
	}
}

func TestRedirectSegmentProtocols(t *testing.T) {
	c := config.Defaults()
	c.MediaRoot = fixture(t)
	c.RedirectSegmentsURL = "/edge$request_uri"
	c.SegmentDurationMS = 1000
	e, err := services.New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, nil, "test")
	for _, tc := range []struct {
		p      string
		status int
	}{
		{"/hls/av.mp4/master.m3u8", 200},
		{"/hls/av.mp4/index-v1-a1.m3u8", 200},
		{"/hls/av.mp4/seg-1-v1-a1.ts?arg=1", 302},
		{"/hls/av.mp4/seg-1-v1-a1.m4s", 302},
		{"/hls/av.mp4/iframe-1-v1.m4s", 302},
		{"/hls/av.mp4/seg-99-v1-a1.ts", 404},
		{"/dash/av.mp4/init-v1.mp4", 200},
		{"/dash/av.mp4/fragment-1-v1.m4s", 302},
		{"/hds/av.mp4/frag-f1-v1-a1-Seg1-Frag1", 302},
		{"/mss/av.mp4/QualityLevels(1024)/Fragments(video=0)", 302},
		{"/mss/av.mp4/QualityLevels(1024)/Fragments(video=99)", 404},
		{"/mp4/av.mp4", 200},
	} {
		t.Run(tc.p, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("GET", tc.p, nil)
			s.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status %d, expected %d", w.Code, tc.status)
			}
			if got := w.Header().Get("Location"); (w.Code == 302 && got != "/edge"+tc.p) || (w.Code != 302 && got != "") {
				t.Fatalf("wrong location %q", got)
			}
		})
	}
}

func TestRedirectWithDynamicMappingHooks(t *testing.T) {
	var notified atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/list.json":
			fmt.Fprint(w, `{"durations":[3000],"sequences":[{"clips":[{"type":"dynamic","id":"ad"}]}],"notifications":[{"id":"start","offset":999}]}`)
		case "/dynamic/ad":
			fmt.Fprint(w, `{"type":"concat","clipIds":["clip"],"durations":[3000]}`)
		case "/source/clip":
			fmt.Fprint(w, `{"type":"source","path":"av.mp4"}`)
		case "/notify/start":
			notified.Add(1)
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	c := config.Defaults()
	c.MediaRoot = fixture(t)
	c.Mode, c.MappingURL = "mapped", api.URL
	c.DynamicMappingURL = api.URL + "/dynamic/$vod_clip_id"
	c.SourceMappingURL = api.URL + "/source/$vod_clip_id"
	c.NotificationURL = api.URL + "/notify/$vod_notification_id"
	c.RedirectSegmentsURL = "/cdn$uri?m=$vod_dynamic_mapping"
	c.SegmentDurationMS = 1000
	engine, err := services.New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	s := New(engine, nil, "test")
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/hls/list.json/seg-1-v1-a1.ts", nil)
	s.ServeHTTP(w, r)
	if w.Code != 302 || notified.Load() != 1 || w.Header().Get("Location") != "/cdn/hls/list.json/seg-1-v1-a1.ts?m=ad-1-0-av.mp4-3000" {
		t.Fatal(w.Code, notified.Load(), w.Header().Get("Location"))
	}
}
