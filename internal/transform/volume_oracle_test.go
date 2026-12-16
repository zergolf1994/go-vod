package transform

import (
	"bytes"
	"context"
	"go-vod/internal/media"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The opt-in legacy oracle comparison exercises AAC priming, integer timestamp
// rounding, interval boundaries and terminal packet handling together.
func TestVolumeLegacyOracle(t *testing.T) {
	base := os.Getenv("GO_VOD_ORACLE_URL")
	if base == "" {
		t.Skip("GO_VOD_ORACLE_URL is not configured")
	}
	client := &http.Client{Timeout: 5 * time.Second}
	res, e := client.Get(base + "/volume_map/av.mp4/volume_map.csv")
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	expected, e := io.ReadAll(res.Body)
	if e != nil {
		t.Fatal(e)
	}
	if res.StatusCode != 200 {
		t.Fatalf("oracle HTTP %d: %s", res.StatusCode, expected)
	}
	f, e := os.Open(filepath.Join("..", "..", "testdata", "generated", "av.mp4"))
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	st, _ := f.Stat()
	m, e := media.Parse(f, st.Size(), media.ParseOptions{})
	if e != nil {
		t.Fatal(e)
	}
	b, e := New(Config{Timeout: 20 * time.Second})
	if e != nil {
		t.Fatal(e)
	}
	actual, e := b.VolumeMap(context.Background(), m, VolumeOptions{})
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(actual, expected) {
		t.Fatalf("volume mismatch\nC:\n%s\nGo:\n%s", expected, actual)
	}
}
