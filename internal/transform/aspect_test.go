package transform

import (
	"bytes"
	"context"
	"go-vod/internal/media"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestAnamorphicSourceThumbnail(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	file := filepath.Join(t.TempDir(), "anamorphic.mp4")
	cmd := exec.CommandContext(ctx, ff, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=96x64:rate=10", "-vf", "setsar=4/3", "-t", "1", "-c:v", "libx264", "-threads", "1", "-g", "10", "-y", file)
	hideProcess(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, out)
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	m, err := media.Parse(f, st.Size(), media.ParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	track := m.Tracks[0]
	if track.PixelAspectRatioNum != 4 || track.PixelAspectRatioDen != 3 {
		t.Fatalf("lost source SAR %d:%d", track.PixelAspectRatioNum, track.PixelAspectRatioDen)
	}
	b, err := New(Config{Timeout: 20 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	data, err := b.Thumbnail(ctx, m, ThumbOptions{OffsetMS: 400, Height: 32, Accurate: true})
	if err != nil {
		t.Fatal(err)
	}
	im, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if im.Bounds().Dx() != 64 || im.Bounds().Dy() != 32 {
		t.Fatalf("anamorphic thumbnail %v", im.Bounds())
	}
}
