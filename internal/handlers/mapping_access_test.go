package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestLocalMappingAnyURL(t *testing.T) {
	dir := fixture(t)
	var seen [2]atomic.Int32
	var redirects atomic.Int32
	origin := func(id int) *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/redirect":
				http.Redirect(w, r, "/unintended", 302)
				return
			case "/unintended":
				redirects.Add(1)
			}
			if r.URL.Path != "/media/a b" || r.URL.RawQuery != "key=x%2By&x=z" || r.Header.Get("Range") == "" ||
				r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Error("unexpected request, missing Range or leaked credentials", r.URL)
				http.Error(w, "bad request", 400)
				return
			}
			seen[id].Add(1)
			http.ServeFile(w, r, filepath.Join(dir, "av.mp4"))
		}))
		t.Cleanup(s.Close)
		return s
	}
	a, b := origin(0), origin(1)
	write := func(name, path string) {
		data := fmt.Sprintf(`{"sequences":[{"clips":[{"type":"source","path":%q}]}]}`, path)
		if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const suffix = "/media/a%20b?key=x%2By&x=z"
	write("one", "/http/"+strings.TrimPrefix(a.URL, "http://")+suffix)
	write("two", b.URL+suffix)
	write("local", "av.mp4")
	write("redirect", a.URL+"/redirect")
	s := configuredRouter(t, fmt.Sprintf(`{"media_root":%q,"locations":[{"location":"/mapped/","vod_mode":"mapped","mapping_url":%q,
		"mapping":{"allow_any_url":true},"upstream_headers":{"Authorization":"internal","Cookie":"secret"}}]}`, dir, dir))
	for _, name := range []string{"one", "two", "local"} {
		body, _ := get(t, s, "/mapped/hls/"+name+".json/master.m3u8")
		if !strings.Contains(string(body), "#EXTM3U") || strings.Contains(string(body), "key=x") {
			t.Error(name, "invalid playlist")
		}
	}
	if seen[0].Load() == 0 || seen[1].Load() == 0 {
		t.Fatal("one of the origins was never used")
	}
	expectCode(t, s, "/mapped/hls/one.json/master.m3u8?url="+a.URL+"/unintended", 403)
	resp, err := s.Client().Get(s.URL + "/mapped/hls/redirect.json/master.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode < 400 || redirects.Load() != 0 {
		t.Fatal("redirect followed or URL escaped the mapping", resp.StatusCode)
	}
}
