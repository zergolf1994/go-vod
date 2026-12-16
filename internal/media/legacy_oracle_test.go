package media_test

import (
	"bytes"
	"context"
	"go-vod/internal/media"
	"go-vod/internal/packager/hls"
	"go-vod/internal/packager/mp4"
	"go-vod/internal/segmenter"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Compare decoded PCM, not container bytes, with the local C module. This
// detects priming loss as well as missing/duplicated packets at rounded edges.
func TestLegacyMediaDecodedOracle(t *testing.T) {
	base := os.Getenv("GO_VOD_ORACLE_URL")
	if base == "" {
		t.Skip("GO_VOD_ORACLE_URL is not configured")
	}
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	f, err := os.Open(filepath.Join("..", "..", "testdata", "generated", "av.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	m, err := media.Parse(f, st.Size(), media.ParseOptions{LegacyTiming: true})
	if err != nil {
		t.Fatal(err)
	}
	if m.DurationMS() != 8021 {
		t.Fatalf("legacy duration%d", m.DurationMS())
	}
	decode := func(path, stream string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		args := []string{"-v", "error", "-i", path, "-map", stream, "-f", "hash", "-"}
		if stream == "0:a" {
			args = append(args[:len(args)-3], "-c:a", "pcm_s16le", "-f", "hash", "-")
		}
		cmd := exec.CommandContext(ctx, ff, args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("decode%s: %v %s", path, err, stderr.String())
		}
		return out
	}
	for _, protocol := range []string{"hls", "dash"} {
		t.Run(protocol, func(t *testing.T) {
			movie := m
			if protocol == "dash" {
				movie = media.Select(m, []uint32{}, nil, nil)
			}
			plan, err := segmenter.Build(movie, segmenter.Options{DurationMS: 1000, AlignToKeyframes: true, Accurate: true})
			if err != nil {
				t.Fatal(err)
			}
			var output []byte
			if protocol == "dash" {
				output, err = mp4.Init(movie)
				if err != nil {
					t.Fatal(err)
				}
			}
			for _, s := range plan {
				var part []byte
				if protocol == "hls" {
					part, err = hls.Segment(context.Background(), movie, s, hls.Options{Container: "mpegts"})
				} else {
					part, err = mp4.Fragment(context.Background(), movie, s)
				}
				if err != nil {
					t.Fatal(err)
				}
				output = append(output, part...)
			}
			path := filepath.Join(t.TempDir(), "output.bin")
			if err = os.WriteFile(path, output, 0600); err != nil {
				t.Fatal(err)
			}
			uri := base + "/hls/av.mp4/index-v1-a1.m3u8"
			if protocol == "dash" {
				uri = base + "/dash/av.mp4/manifest.mpd"
			}
			expected, actual := decode(uri, "0:a"), decode(path, "0:a")
			if !bytes.Equal(actual, expected) {
				t.Fatalf("PCM differs\nC:%s\nGo:%s", expected, actual)
			}
			t.Logf("decoded audio %s", bytes.TrimSpace(actual))
		})
	}
}
