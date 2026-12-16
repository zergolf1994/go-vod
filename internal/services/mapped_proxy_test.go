package services

import (
	"errors"
	"strings"
	"testing"
)

func TestLocalMappingURLs(t *testing.T) {
	for _, raw := range []string{"https://media.internal:8443/file.mp4?sig=a%2Fb", "http://[::1]:8000/test", "http://192.168.1.1:8888/test.mp4"} {
		for _, name := range []string{raw, "/" + strings.Replace(raw, "://", "/", 1)} {
			got, proxy, err := mappedProxyPath(name, "", true)
			if err != nil || !proxy || got != raw {
				t.Fatal(got, proxy, err)
			}
		}
	}
	for _, raw := range []string{"/https/user:secret@example.com/file", "/http//video.mp4", "http://localhost/a/../b", "https://example.com/foo#frag", "http://user:pw@localhost/video"} {
		if _, proxy, err := mappedProxyPath(raw, "", true); !proxy || !errors.Is(err, ErrBadMapping) {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestMappedProxyPath(t *testing.T) {
	for _, scheme := range []string{"http", "https"} {
		tail := "commondatastorage.googleapis.com/gtv-videos-bucket/sample/BigBuckBunny.mp4"
		got, proxy, err := mappedProxyPath("/"+scheme+"/"+tail, "", false)
		if err != nil || !proxy || got != scheme+"://"+tail {
			t.Fatal(got, proxy, err)
		}
	}
	for _, name := range []string{"https://example.org/a.mp4", "http://example.org/a.mp4", "/media/movie.mp4", "http/movie.mp4", "/http-files/movie.mp4", "/data/https/a.mp4"} {
		got, proxy, err := mappedProxyPath(name, "", false)
		if err != nil || proxy || got != name {
			t.Fatal(name, got, proxy, err)
		}
	}
	for _, bad := range []string{"/http/", "/http//a.mp4", "/https/user:secret@example.org/a", "/https/127.0.0.1/a", "/http/localhost/foo", "/http/example.org/../a", "/http/example.org/movie#frag", "/http/127.0.0.1:8896/admin", "/https/example.org/file%2Ftest"} {
		if _, proxy, err := mappedProxyPath(bad, "http://127.0.0.1:8896/api/files", false); !proxy || !errors.Is(err, ErrBadMapping) {
			t.Errorf("accepted %q", bad)
		}
	}
}
