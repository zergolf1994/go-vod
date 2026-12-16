package media_test

import (
	"context"
	"go-vod/internal/media"
	"go-vod/internal/packager/mp4"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestMP3InMP4Source(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "mp3.mp4")
	if out, err := exec.Command(ff, "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=44100", "-t", "1", "-c:a", "libmp3lame", "-y", source).CombinedOutput(); err != nil {
		t.Fatalf("MP3 fixture %v %s", err, out)
	}
	f, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	m, err := media.Parse(f, st.Size(), media.ParseOptions{LegacyTiming: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Tracks) != 1 || m.Tracks[0].Codec != ".mp3" || m.Tracks[0].ObjectType != 0x6b {
		t.Fatalf("MP3 incorrectly identified %+v", m.Tracks)
	}
	data, err := mp4.Progressive(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "roundtrip.mp4")
	if err = os.WriteFile(output, data, 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(ff, "-v", "error", "-i", output, "-f", "null", "-").CombinedOutput(); err != nil {
		t.Fatalf("MP3 decode %v %s", err, out)
	}
}
