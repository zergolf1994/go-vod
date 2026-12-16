package packager_test

import (
	"bytes"
	"context"
	"github.com/asticode/go-astits"
	"go-vod/internal/drm"
	"go-vod/internal/media"
	"go-vod/internal/packager/hls"
	"go-vod/internal/segmenter"
	"io"
	"net/http"
	"os"
	"testing"
	"time"
)

func pesPayloads(t *testing.T, data []byte) (video, audio []byte) {
	t.Helper()
	d := astits.NewDemuxer(context.Background(), bytes.NewReader(data))
	for {
		v, e := d.NextData()
		if e == io.EOF || e == astits.ErrNoMorePackets {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		if v.PES == nil {
			continue
		}
		id := v.PES.Header.StreamID
		if id >= 0xe0 && id <= 0xef {
			video = append(video, v.PES.Data...)
		} else if id >= 0xc0 && id <= 0xdf {
			audio = append(audio, v.PES.Data...)
		}
	}
	return
}
func sliceNALs(b []byte) [][]byte {
	var starts, ends []int
	for i := 0; i+3 < len(b); i++ {
		if b[i] == 0 && b[i+1] == 0 && b[i+2] == 1 {
			start := i
			if i > 0 && b[i-1] == 0 {
				start--
			}
			ends = append(ends, start)
			starts = append(starts, i+3)
			i += 2
		}
	}
	ends = append(ends, len(b))
	var out [][]byte
	for i, s := range starts {
		n := b[s:ends[i+1]]
		if len(n) > 0 && (n[0]&31 == 1 || n[0]&31 == 5) {
			out = append(out, n)
		}
	}
	return out
}
func adtsFrames(b []byte) [][]byte {
	var out [][]byte
	for p := 0; p+7 <= len(b); {
		n := int(b[p+3]&3)<<11 | int(b[p+4])<<3 | int(b[p+5]>>5)
		if b[p] != 255 || b[p+1]&0xf0 != 0xf0 || n < 7 || p+n > len(b) {
			break
		}
		out = append(out, b[p+7:p+n])
		p += n
	}
	return out
}
func TestSampleAESCiphertextMatchesC(t *testing.T) {
	url := os.Getenv("GO_VOD_SAMPLEAES_ORACLE")
	if url == "" {
		t.Skip("set GO_VOD_SAMPLEAES_ORACLE to local C sample-aes location")
	}
	f, e := os.Open("../../testdata/generated/av.mp4")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	stat, _ := f.Stat()
	m, e := media.Parse(f, stat.Size(), media.ParseOptions{LegacyTiming: true})
	if e != nil {
		t.Fatal(e)
	}
	key := drm.DeriveKey("test")
	// The reference uses a 1s target aligned to keyframes. The generated AVC
	// fixture has a 2s GOP, so comparing a hard-coded 1s Go slice would only
	// validate a prefix of C's first segment. Build the same complete segment.
	segments, e := segmenter.Build(m, segmenter.Options{DurationMS: 1000, AlignToKeyframes: true})
	if e != nil || len(segments) == 0 {
		t.Fatalf("segment plan: %v", e)
	}
	ours, e := hls.Segment(context.Background(), m, segments[0], hls.Options{EncryptionMethod: "sample-aes", Key: key})
	if e != nil {
		t.Fatal(e)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	res, e := client.Get(url + "/seg-1-v1-a1.ts")
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("C status %d", res.StatusCode)
	}
	c, e := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if e != nil {
		t.Fatal(e)
	}
	ov, oa := pesPayloads(t, ours)
	cv, ca := pesPayloads(t, c)
	on, cn := sliceNALs(ov), sliceNALs(cv)
	if len(on) == 0 || len(on) != len(cn) {
		t.Fatalf("full-segment AVC count differs: Go=%d C=%d, segment=[%d,%d)ms", len(on), len(cn), segments[0].StartMS, segments[0].EndMS)
	}
	comparedVideo := 0
	for i := range on {
		if !bytes.Equal(on[i], cn[i]) {
			j := 0
			for j < len(on[i]) && j < len(cn[i]) && on[i][j] == cn[i][j] {
				j++
			}
			t.Fatalf("NAL %d mismatch offset %d lengths Go=%d C=%d", i, j, len(on[i]), len(cn[i]))
		}
		comparedVideo++
	}
	of, cf := adtsFrames(oa), adtsFrames(ca)
	for _, payload := range []struct {
		name   string
		data   []byte
		frames [][]byte
	}{{"Go", oa, of}, {"C", ca, cf}} {
		consumed := 0
		for _, frame := range payload.frames {
			consumed += 7 + len(frame)
		}
		if consumed != len(payload.data) {
			t.Fatalf("%s AAC parser consumed %d/%d PES bytes", payload.name, consumed, len(payload.data))
		}
	}
	if len(of) == 0 || len(of) != len(cf) {
		t.Fatalf("full-segment AAC count differs: Go=%d C=%d, segment=[%d,%d)ms", len(of), len(cf), segments[0].StartMS, segments[0].EndMS)
	}
	comparedAudio := 0
	for i := range of {
		if !bytes.Equal(of[i], cf[i]) {
			t.Fatalf("audio frame %d mismatch", i)
		}
		comparedAudio++
	}
	t.Logf("full segment [%d,%d)ms: compared %d/%d Go and %d C AVC NALs; compared %d/%d Go and %d C AAC frames; ciphertext matches", segments[0].StartMS, segments[0].EndMS, comparedVideo, len(on), len(cn), comparedAudio, len(of), len(cf))
}
