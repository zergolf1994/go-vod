package handlers

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"go-vod/internal/config"
	"go-vod/internal/services"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) string {
	t.Helper()
	ff, e := exec.LookPath("ffmpeg")
	if e != nil {
		t.Skip("FFmpeg required for playback integration")
	}
	root := t.TempDir()
	cmd := exec.Command(ff, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=25:duration=4", "-f", "lavfi", "-i", "sine=sample_rate=48000:duration=4", "-c:v", "libx264", "-g", "25", "-bf", "2", "-sc_threshold", "0", "-c:a", "aac", "-movflags", "+faststart", "-y", filepath.Join(root, "av.mp4"))
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("fixture %v %s", e, out)
	}
	return root
}
func serverFor(t *testing.T, c config.Config) *httptest.Server {
	t.Helper()
	e, err := services.New(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	s := httptest.NewServer(New(e, slog.New(slog.NewTextHandler(io.Discard, nil)), "test"))
	t.Cleanup(s.Close)
	return s
}
func get(t *testing.T, s *httptest.Server, p string) ([]byte, *http.Response) {
	t.Helper()
	r, e := s.Client().Get(s.URL + p)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Body.Close()
	b, e := io.ReadAll(r.Body)
	if e != nil {
		t.Fatal(e)
	}
	if r.StatusCode != 200 {
		t.Fatalf("%s returned %d: %s", p, r.StatusCode, b)
	}
	return b, r
}
func decode(t *testing.T, url string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-xerror", "-i", url, "-t", "3", "-f", "null", "-")
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("decode %s: %v\n%s", url, e, out)
	}
}
func TestHTTPPlayback(t *testing.T) {
	root := fixture(t)
	c := config.Defaults()
	c.MediaRoot = root
	c.SegmentDurationMS = 1000
	c.AlignKeyframes = true
	c.IgnoreEditList = false
	s := serverFor(t, c)
	for _, p := range []string{"/hls/av.mp4/master.m3u8", "/hls/av.mp4/index-v1-a1.m3u8", "/hls/av.mp4/seg-1-v1-a1.ts", "/dash/av.mp4/manifest.mpd", "/dash/av.mp4/init-v1.mp4", "/dash/av.mp4/fragment-1-v1.m4s", "/hds/av.mp4/manifest.f4m", "/hds/av.mp4/frag-f1-v1-a1-Seg1-Frag1", "/mss/av.mp4/Manifest", "/mp4/av.mp4"} {
		t.Run(p, func(t *testing.T) { get(t, s, p) })
	}
	decode(t, s.URL+"/hls/av.mp4/index-v1-a1.m3u8")
	decode(t, s.URL+"/hls/av.mp4/master.m3u8")
	decode(t, s.URL+"/dash/av.mp4/manifest.mpd")
	decode(t, s.URL+"/mp4/av.mp4")
	b, _ := get(t, s, "/vod_status")
	var value any
	if e := xml.Unmarshal(b, &value); e != nil {
		t.Fatal(e)
	}
	r, e := http.NewRequest("GET", s.URL+"/hls/av.mp4/seg-1-v1-a1.ts", nil)
	if e != nil {
		t.Fatal(e)
	}
	r.Header.Set("Range", "bytes=0-187")
	resp, e := s.Client().Do(r)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 206 {
		t.Fatalf("range %d", resp.StatusCode)
	}
}
func TestHTTPMappedRemoteAndAES(t *testing.T) {
	root := fixture(t)
	origin := httptest.NewServer(http.FileServer(http.Dir(root)))
	defer origin.Close()
	mapper := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"sequences": []any{map[string]any{"clips": []any{map[string]any{"type": "source", "sourceType": "http", "path": origin.URL + "/av.mp4"}}}}})
	}))
	defer mapper.Close()
	c := config.Defaults()
	c.Mode = "mapped"
	c.MappingURL = mapper.URL
	c.SegmentDurationMS = 1000
	c.AlignKeyframes = true
	c.EncryptionMethod = "aes-128"
	c.SecretKey = "public-test-key"
	s := serverFor(t, c)
	b, _ := get(t, s, "/hls/movie.json/index-v1-a1.m3u8")
	if !strings.Contains(string(b), "METHOD=AES-128") {
		t.Fatal(string(b))
	}
	key, _ := get(t, s, "/hls/movie.json/encryption-v1-a1.key")
	if len(key) != 16 {
		t.Fatalf("key size %d", len(key))
	}
	decode(t, s.URL+"/hls/movie.json/index-v1-a1.m3u8")
}
func TestHTTPfMP4AndTransforms(t *testing.T) {
	root := fixture(t)
	c := config.Defaults()
	c.MediaRoot = root
	c.SegmentDurationMS = 1000
	c.AlignKeyframes = true
	c.HLSContainer = "fmp4"
	c.Transforms = true
	s := serverFor(t, c)
	decode(t, s.URL+"/hls/av.mp4/index-v1-a1.m3u8")
	for _, p := range []string{"/thumb/av.mp4/thumb-1000-w80.jpg", "/sprite/av.mp4/sprite.vtt", "/sprite/av.mp4/sprite-1.jpg", "/volume_map/av.mp4/volume_map.csv"} {
		b, r := get(t, s, p)
		if len(b) == 0 {
			t.Fatal(p)
		}
		if strings.HasSuffix(p, ".jpg") && !strings.HasPrefix(r.Header.Get("Content-Type"), "image/jpeg") {
			t.Fatal(r.Header)
		}
	}
}
func TestUnknownMediaAndMethods(t *testing.T) {
	c := config.Defaults()
	c.MediaRoot = t.TempDir()
	s := serverFor(t, c)
	for _, v := range []struct {
		method, p string
		code      int
	}{{"GET", "/hls/missing.mp4/master.m3u8", 404}, {"POST", "/healthz", 405}, {"OPTIONS", "/healthz", 204}, {"GET", "/hls/a/seg-0.ts", 400}} {
		r, e := http.NewRequest(v.method, s.URL+v.p, nil)
		if e != nil {
			t.Fatal(e)
		}
		p, e := s.Client().Do(r)
		if e != nil {
			t.Fatal(e)
		}
		p.Body.Close()
		if p.StatusCode != v.code {
			t.Fatal(fmt.Sprintf("%+v got %d", v, p.StatusCode))
		}
	}
	b, _ := get(t, s, "/healthz")
	if string(b) != "ok\n" {
		t.Fatal(string(b))
	}
}

var _ = os.Stat
