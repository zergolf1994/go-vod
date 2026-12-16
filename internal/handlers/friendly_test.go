package handlers

import "testing"

func TestFriendlyPath(t *testing.T) {
	for path, want := range map[string]string{
		"/a-1_B/master.m3u8":         "/hls/a-1_B.json/master.m3u8",
		"/demo.json/playlist.m3u8":   "/hls/demo.json/master.m3u8",
		"/demo/video.m3u8":           "/hls/demo.json/index-v1-a1.m3u8",
		"/demo.json/video.m3u8":      "/hls/demo.json/index-v1-a1.m3u8",
		"/demo/v-132.jpeg":           "/hls/demo.json/seg-132-v1-a1.ts",
		"/demo.json/v-1.jpeg":        "/hls/demo.json/seg-1-v1-a1.ts",
		"/demo/index-f2-a1.m3u8":     "/hls/demo.json/index-f2-a1.m3u8",
		"/demo/index-sth.TH-a1.m3u8": "/hls/demo.json/index-sth.TH-a1.m3u8",
		"/demo/init-c2-v1-a1.mp4":    "/hls/demo.json/init-c2-v1-a1.mp4",
		"/demo/seg-3-v1-a1.m4s":      "/hls/demo.json/seg-3-v1-a1.m4s",
		"/demo.json/seg-2-f3.vtt":    "/hls/demo.json/seg-2-f3.vtt",
		"/demo/seg-5-v2-a3.ts":       "/hls/demo.json/seg-5-v2-a3.ts",
		"/demo/encryption-a1.key":    "/hls/demo.json/encryption-a1.key",
		"/demo/iframes-v1.m3u8":      "/hls/demo.json/iframes-v1.m3u8",
		"/demo/iframe-1-v1.m4s":      "/hls/demo.json/iframe-1-v1.m4s",
	} {
		if got, ok := friendlyPath(path); !ok || got != want {
			t.Errorf("friendlyPath(%q) = %q, %v, want %q, true", path, got, ok, want)
		}
	}
}

func TestFriendlyPathRejectsInvalidRoutes(t *testing.T) {
	for _, path := range []string{
		"", "/healthz", "demo/master.m3u8", "//video.m3u8", "/.json/video.m3u8",
		"/demo.json.json/master.m3u8", "/../video.m3u8", "/foo%2Fbar/video.m3u8",
		"/foo\\bar/master.m3u8", "/demo/index-a1.m3u8/extra", "/demo/\nvideo.m3u8",
		"/hls/demo.json/master.m3u8", "/demo/secrets.key", "/demo/seg-1.mp4",
		"/demo/index-v1.ts", "/demo/init-x.mp4", "/demo/seg-0-v1-a1.ts",
		"/demo/v-0.jpeg", "/demo/v--1.jpeg", "/demo/v-1.jpeg.bak",
		"/demo/v-9223372036854775808.jpeg", "/demo/index-a9999999999999999.m3u8",
	} {
		if got, ok := friendlyPath(path); ok || got != "" {
			t.Errorf("accepted invalid path %q as %q", path, got)
		}
	}
}

func TestFriendlyPlaylist(t *testing.T) {
	for line, want := range map[string]string{
		"index-v1-a1.m3u8":                           "video.m3u8",
		"seg-18-v1-a1.ts":                            "v-18.jpeg",
		"./seg-12-v1-a1.ts?key=a%2Fb#x":              "./v-12.jpeg?key=a%2Fb#x",
		"https://example.com/a/index-v1-a1.m3u8?t=1": "https://example.com/a/video.m3u8?t=1",
		"//example.com/a/seg-3-v1-a1.ts":             "//example.com/a/v-3.jpeg",
	} {
		if got := string(friendlyPlaylist([]byte(line))); got != want {
			t.Errorf("friendlyPlaylist(%q) = %q, want %q", line, got, want)
		}
	}
	unchanged := "#EXTM3U\r\n#EXT-X-MEDIA:URI=\"index-v1-a1.m3u8\"\r\n#EXT-X-MAP:URI=\"init-v1-a1.mp4\"\n" +
		"# seg-1-v1-a1.ts\nindex-f1-v1-a1.m3u8\nindex-a1.m3u8\nseg-1-v1-a2.ts\nseg-1-v1-a1.m4s\n" +
		"another-index-v1-a1.m3u8\nseg-4-v1-a1.ts.backup\nother?q=/seg-1-v1-a1.ts\n\n"
	body := []byte(unchanged + "index-v1-a1.m3u8\r\nseg-1-v1-a1.ts\n")
	if got := string(friendlyPlaylist(body)); got != unchanged+"video.m3u8\r\nv-1.jpeg\n" {
		t.Errorf("unexpected playlist %q", got)
	}
}
