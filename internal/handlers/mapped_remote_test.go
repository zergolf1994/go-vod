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

func TestLegacyRemoteClipPath(t *testing.T) {
	dir := fixture(t)
	var reads, lookups atomic.Int32
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/media/a b.mp4" || r.URL.RawQuery != "token=x%2By&part=1" || r.Header.Get("Range") == "" || r.Header.Get("Authorization") != "" {
			t.Error("wrong path, query, range or authorization", r.URL)
			http.Error(w, "invalid", 400)
			return
		}
		reads.Add(1)
		http.ServeFile(w, r, filepath.Join(dir, "av.mp4"))
	}))
	defer media.Close()
	path := "/http/" + strings.TrimPrefix(media.URL, "http://") + "/media/a%20b.mp4?token=x%2By&part=1"
	body := fmt.Sprintf(`{"sequences":[{"clips":[{"type":"source","path":%q}]}]}`, path)
	if err := os.WriteFile(filepath.Join(dir, "movie.json"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "local.json"), []byte(`{"sequences":[{"clips":[{"type":"source","path":"av.mp4"}]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/movie.json" || r.Header.Get("Authorization") != "mapping-only" {
			t.Error("wrong mapping request")
		}
		lookups.Add(1)
		fmt.Fprint(w, body)
	}))
	defer api.Close()
	for _, test := range []struct{ name, base string }{{"file", dir}, {"api", api.URL}} {
		t.Run(test.name, func(t *testing.T) {
			before := reads.Load()
			server := configuredRouter(t, fmt.Sprintf(`{"locations":[{"location":"/mapped/","vod_mode":"mapped","mapping_url":%q,"vod_remote_upstream_location":%q,"upstream_headers":{"Authorization":"mapping-only"}}]}`, test.base, media.URL+"/media"))
			master := "/mapped/hls/movie.json/master.m3u8"
			if test.name == "file" {
				mixed := configuredRouter(t, fmt.Sprintf(`{"media_root":%q,"locations":[{"location":"/mapped/","vod_mode":"mapped","mapping_url":%q,"mapping":{"trusted_base_url":%q}}]}`, dir, dir, media.URL+"/media"))
				get(t, mixed, "/mapped/hls/local.json/master.m3u8")
				if reads.Load() != before {
					t.Fatal("local mapping attempted a remote read")
				}
				get(t, mixed, master)
				if reads.Load() == before {
					t.Fatal("remote mapping did not use the configured trusted base")
				}
			}
			data, _ := get(t, server, master)
			if strings.Contains(string(data), "token=") || strings.Contains(string(data), media.URL) {
				t.Fatal("origin exposed in playlist")
			}
			decode(t, server.URL+master)
			get(t, server, "/mapped/dash/movie.json/manifest.mpd")
			get(t, server, "/mapped/pd/movie.json")
			if reads.Load() <= before {
				t.Fatal("no media reads")
			}
			expectCode(t, server, "/mapped/hls/master.m3u8?url=https://example.org/movie.mp4", 403)
		})
	}
	if lookups.Load() == 0 {
		t.Fatal("no mapping API requests")
	}
}
