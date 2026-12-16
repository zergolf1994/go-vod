package drm

import (
	"bytes"
	"go-vod/internal/media"
	"io"
	"net/http"
	"os"
	"testing"
	"time"
)

func TestCBCSCiphertextMatchesLegacyC(t *testing.T) {
	base := os.Getenv("GO_VOD_CBCS_ORACLE")
	if base == "" {
		t.Skip("GO_VOD_CBCS_ORACLE is not configured")
	}
	client := &http.Client{Timeout: 10 * time.Second}
	get := func(path string) []byte {
		t.Helper()
		res, err := client.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 200 {
			t.Fatalf("oracle%d %s", res.StatusCode, b)
		}
		return b
	}
	init, fragment := get("/init-v1-a1.mp4"), get("/seg-1-v1-a1.m4s")
	data := append(init, fragment...)
	c, err := media.Parse(bytes.NewReader(data), int64(len(data)), media.ParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sourcePath := os.Getenv("GO_VOD_CBCS_SOURCE")
	if sourcePath == "" {
		sourcePath = "../../testdata/generated/av.mp4"
	}
	f, err := os.Open(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	source, err := media.Parse(f, st.Size(), media.ParseOptions{LegacyTiming: true})
	if err != nil {
		t.Fatal(err)
	}
	key := DeriveKey("test")
	for _, encrypted := range c.Tracks {
		var track *media.Track
		for _, candidate := range source.Tracks {
			if candidate.Type == encrypted.Type {
				track = candidate
				break
			}
		}
		if track == nil || encrypted.Encryption == nil || len(encrypted.Samples) == 0 {
			t.Fatal("missing encrypted track")
		}
		var parser *nalSubsampler
		if track.Type == "video" {
			parser, err = newNALSubsampler(track, "cbcs")
			if err != nil {
				t.Fatal(err)
			}
		}
		for i, sample := range encrypted.Samples {
			if i >= len(track.Samples) {
				t.Fatal("oracle has too many samples")
			}
			plain, err := track.ReadSample(track.Samples[i])
			if err != nil {
				t.Fatal(err)
			}
			aux := &media.SampleEncryption{IV: SequenceIV(1)}
			if parser != nil {
				aux.Subsamples, err = parser.ranges(plain)
				if err != nil {
					t.Fatal(err)
				}
			}
			if sample.Encryption != nil {
				aux.IV = sample.Encryption.IV
			}
			actual, err := TransformSample(plain, encrypted.Encryption, aux, key, true)
			if err != nil {
				t.Fatal(err)
			}
			expected, err := encrypted.ReadSample(sample)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(actual, expected) {
				t.Logf("description=%+v auxIV=%x", encrypted.Encryption, aux.IV)
				if len(plain) > 710 {
					t.Logf("plain[674:710]=%x C=%x Go=%x", plain[674:710], expected[674:710], actual[674:710])
				}
				at := 0
				for at < len(actual) && at < len(expected) && actual[at] == expected[at] {
					at++
				}
				t.Fatalf("%s sample%d ciphertext differs at%d ranges=%+v", track.Type, i, at, aux.Subsamples)
			}
		}
		t.Logf("matched %d %s samples with C CBCS", len(encrypted.Samples), track.Type)
	}
}
