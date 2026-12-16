package packager_test

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"go-vod/internal/drm"
	"go-vod/internal/media"
	"go-vod/internal/packager"
	"go-vod/internal/packager/dash"
	"go-vod/internal/packager/hds"
	"go-vod/internal/packager/hls"
	"go-vod/internal/packager/mp4"
	"go-vod/internal/packager/mss"
	"go-vod/internal/packager/webm"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T) *media.Movie {
	t.Helper()
	ff, e := exec.LookPath("ffmpeg")
	if e != nil {
		t.Skip("ffmpeg needed for independent decode validation")
	}
	p := filepath.Join(t.TempDir(), "source.mp4")
	cmd := exec.Command(ff, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=25", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", "2", "-c:v", "libx264", "-g", "25", "-bf", "2", "-sc_threshold", "0", "-c:a", "aac", "-movflags", "+faststart", "-y", p)
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("fixture: %v %s", e, out)
	}
	f, e := os.Open(p)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { f.Close() })
	st, _ := f.Stat()
	m, e := media.Parse(f, st.Size(), media.ParseOptions{})
	if e != nil {
		t.Fatal(e)
	}
	return m
}
func decode(t *testing.T, b []byte, ext string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "output."+ext)
	if e := os.WriteFile(p, b, 0600); e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command("ffmpeg", "-v", "error", "-xerror", "-i", p, "-f", "null", "-")
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("decode %s: %v\n%s", ext, e, out)
	}
}
func TestIndependentDecode(t *testing.T) {
	m := fixture(t)
	ctx := context.Background()
	seg := media.Segment{Index: 1, StartMS: 0, EndMS: 3000}
	t.Run("progressive", func(t *testing.T) {
		b, e := mp4.Progressive(ctx, m)
		if e != nil {
			t.Fatal(e)
		}
		decode(t, b, "mp4")
	})
	t.Run("fragmented", func(t *testing.T) {
		init, e := mp4.Init(m)
		if e != nil {
			t.Fatal(e)
		}
		b, e := mp4.Fragment(ctx, m, seg)
		if e != nil {
			t.Fatal(e)
		}
		decode(t, append(init, b...), "mp4")
	})
	t.Run("transport", func(t *testing.T) {
		b, e := hls.Segment(ctx, m, seg, hls.Options{})
		if e != nil {
			t.Fatal(e)
		}
		decode(t, b, "ts")
		if len(b)%188 != 0 {
			t.Fatal("unaligned TS")
		}
	})
	t.Run("adobe", func(t *testing.T) {
		b, e := hds.Fragment(ctx, m, seg)
		if e != nil {
			t.Fatal(e)
		}
		flv, e := hds.FLV(b)
		if e != nil {
			t.Fatal(e)
		}
		decode(t, flv, "flv")
	})
	t.Run("smooth", func(t *testing.T) {
		selected := *m
		track := *m.Tracks[0]
		track.Samples = append([]media.Sample(nil), track.Samples...)
		selected.Tracks = []*media.Track{&track}
		fragment, e := mss.Fragment(ctx, &selected, seg)
		if e != nil {
			t.Fatal(e)
		}
		for i := range track.Samples {
			s := &track.Samples[i]
			end := media.Rescale(s.DTS+int64(s.Duration), track.Timescale, mss.Timescale)
			s.DTS = media.Rescale(s.DTS, track.Timescale, mss.Timescale)
			s.PTS = media.Rescale(s.PTS, track.Timescale, mss.Timescale)
			s.Duration = uint32(end - s.DTS)
		}
		track.Duration = media.Rescale(track.Duration, track.Timescale, mss.Timescale)
		track.DecodeTimeShift = media.Rescale(track.DecodeTimeShift, track.Timescale, mss.Timescale)
		track.Timescale = mss.Timescale
		track.ID = 1
		init, e := mp4.Init(&selected)
		if e != nil {
			t.Fatal(e)
		}
		decode(t, append(init, fragment...), "mp4")
	})
}

func TestHDSMoofIndexesRawSamples(t *testing.T) {
	m := fixture(t)
	seg := media.Segment{Index: 1, EndMS: 3000}
	b, err := hds.Fragment(context.Background(), m, seg, hds.Options{GenerateMoof: true})
	if err != nil {
		t.Fatal(err)
	}
	flv, err := hds.FLV(b)
	if err != nil {
		t.Fatal(err)
	}
	decode(t, flv, "flv")
	children := func(data []byte) map[string][][]byte {
		out := map[string][][]byte{}
		for len(data) >= 8 {
			n := int(binary.BigEndian.Uint32(data))
			if n < 8 || n > len(data) {
				t.Fatal("invalid HDS atom")
			}
			kind := string(data[4:8])
			out[kind] = append(out[kind], data[8:n])
			data = data[n:]
		}
		return out
	}
	top := children(b)
	if len(top["afra"]) != 1 || len(top["moof"]) != 1 {
		t.Fatal("missing Adobe indexes")
	}
	afra := top["afra"][0]
	keyCount := int(binary.BigEndian.Uint32(afra[9:13]))
	if keyCount < 2 {
		t.Fatal("fixture must exercise seeking to a later keyframe")
	}
	for i := 0; i < keyCount; i++ {
		offset := binary.BigEndian.Uint64(afra[21+16*i : 29+16*i])
		if offset+16 > uint64(len(b)) || b[offset] != 9 || b[offset+11] != 0x17 || b[offset+12] != 0 {
			t.Fatal("AFRA entry must start at its AVC decoder configuration")
		}
		// Start decoding at every advertised random-access entry, including
		// later GOPs which cannot rely on a previously cached codec header.
		seekable := append([]byte{'F', 'L', 'V', 1, 5, 0, 0, 0, 9, 0, 0, 0, 0}, b[offset:]...)
		decode(t, seekable, "flv")
	}
	for _, traf := range children(top["moof"][0])["traf"] {
		boxes := children(traf)
		tfhd := boxes["tfhd"][0]
		id := binary.BigEndian.Uint32(tfhd[4:8])
		base := binary.BigEndian.Uint64(tfhd[8:16])
		var track *media.Track
		for _, candidate := range m.Tracks {
			if candidate.ID == id {
				track = candidate
			}
		}
		if track == nil {
			t.Fatal("unknown HDS track")
		}
		samples := media.SamplesInSegment(track, seg)
		if len(boxes["trun"]) != len(samples) {
			t.Fatal("wrong HDS sample count")
		}
		for i, run := range boxes["trun"] {
			offset := base + uint64(binary.BigEndian.Uint32(run[8:12]))
			size := uint64(binary.BigEndian.Uint32(run[16:20]))
			if offset+size > uint64(len(b)) {
				t.Fatal("HDS trun points outside file")
			}
			want, err := track.ReadSample(samples[i])
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(b[offset:offset+size], want) {
				t.Fatalf("HDS trun track%d sample%d includes FLV headers or wrong sample", id, i)
			}
		}
	}
}

func TestProgressiveRangeReader(t *testing.T) {
	m := fixture(t)
	r, err := mp4.ProgressiveReader(m)
	if err != nil {
		t.Fatal(err)
	}
	want, err := mp4.Progressive(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	if r.Size() != int64(len(want)) {
		t.Fatal("wrong virtual file size")
	}
	for offset := int64(0); offset < r.Size(); offset += 7919 {
		p := make([]byte, 8192)
		n, err := r.ReadAt(p, offset)
		end := offset + int64(len(p))
		if end > r.Size() {
			end = r.Size()
			if err != io.EOF {
				t.Fatal("missing EOF")
			}
		} else if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(p[:n], want[offset:end]) {
			t.Fatalf("range at %d differs", offset)
		}
	}
	key := bytes.Repeat([]byte{6}, 16)
	enc, err := drm.EncryptMovie(context.Background(), m, drm.Info{Key: key, KeyID: bytes.Repeat([]byte{7}, 16)}, "cenc")
	if err != nil {
		t.Fatal(err)
	}
	protected, err := mp4.ProgressiveReader(enc)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "protected.mp4")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(f, io.NewSectionReader(protected, 0, protected.Size()))
	closeErr := f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	out, err := exec.Command("ffmpeg", "-v", "error", "-xerror", "-decryption_key", hex.EncodeToString(key), "-i", path, "-f", "null", "-").CombinedOutput()
	if err != nil {
		t.Fatalf("protected progressive independent decrypt: %v %s", err, out)
	}
}

type sparseSampleReader struct{ reads int }

func (r *sparseSampleReader) ReadAt(p []byte, _ int64) (int, error) {
	r.reads++
	clear(p)
	return len(p), nil
}

func TestProgressiveLargeLayoutDoesNotReadPayload(t *testing.T) {
	source := &sparseSampleReader{}
	track := &media.Track{ID: 1, Type: "audio", Codec: "mp4a", Timescale: 48000, SampleRate: 48000, Channels: 2, Duration: 5000 * 1024, Reader: source}
	for i := 0; i < 5000; i++ {
		track.Samples = append(track.Samples, media.Sample{Offset: int64(i) * (1 << 20), Size: 1 << 20, DTS: int64(i) * 1024, PTS: int64(i) * 1024, Duration: 1024, Keyframe: true})
	}
	m := &media.Movie{Timescale: 48000, Duration: track.Duration, Tracks: []*media.Track{track}}
	r, err := mp4.ProgressiveReader(m)
	if err != nil {
		t.Fatal(err)
	}
	if source.reads != 0 {
		t.Fatal("layout read media payload")
	}
	if r.Size() <= 1<<32 {
		t.Fatal("large file was truncated")
	}
	p := make([]byte, 32)
	if _, err := r.ReadAt(p, r.Size()-32); err != nil {
		t.Fatal(err)
	}
	if source.reads != 1 {
		t.Fatalf("range read %d source extents", source.reads)
	}
	header, _, err := mp4.ProgressiveLayout(m)
	if err != nil {
		t.Fatal(err)
	}
	end := header[len(header)-16:]
	if binary.BigEndian.Uint32(end) != 1 || string(end[4:8]) != "mdat" || binary.BigEndian.Uint64(end[8:]) != uint64(5000)*(1<<20)+16 {
		t.Fatal("missing 64-bit mdat header")
	}
}

func TestDASHSMPTETextFragment(t *testing.T) {
	doc := []byte("caption <escaped>")
	m := &media.Movie{Timescale: 1000, Duration: 2000, Tracks: []*media.Track{{ID: 3, Type: "subtitle", Codec: "wvtt", Timescale: 1000, Duration: 2000, Language: "eng", Samples: []media.Sample{{DTS: 100, PTS: 100, Duration: 1300, Payload: &media.SamplePayload{Data: doc}, Size: uint32(len(doc)), Keyframe: true}}}}}
	o := dash.Options{SubtitleFormat: "smpte-tt"}
	init, err := dash.Init(m, o)
	if err != nil {
		t.Fatal(err)
	}
	fragment, err := dash.Segment(context.Background(), m, media.Segment{Index: 1, EndMS: 2000}, o)
	if err != nil {
		t.Fatal(err)
	}
	all := append(init, fragment...)
	parsed, err := media.Parse(bytes.NewReader(all), int64(len(all)), media.ParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Tracks) != 1 || parsed.Tracks[0].Codec != "stpp" || len(parsed.Tracks[0].Samples) != 1 {
		t.Fatalf("invalid SMPTE-TT track: %+v", parsed)
	}
	payload, err := parsed.Tracks[0].ReadSample(parsed.Tracks[0].Samples[0])
	if err != nil {
		t.Fatal(err)
	}
	var tt struct {
		Body struct {
			Div struct {
				P struct {
					Begin string `xml:"begin,attr"`
					Text  string `xml:",chardata"`
				} `xml:"p"`
			} `xml:"div"`
		} `xml:"body"`
	}
	if err := xml.Unmarshal(payload, &tt); err != nil {
		t.Fatal(err)
	}
	if tt.Body.Div.P.Text != string(doc) || tt.Body.Div.P.Begin != "00:00:00.100" {
		t.Fatalf("lost TTML cue: %s", payload)
	}
	if ff, err := exec.LookPath("ffprobe"); err == nil {
		p := filepath.Join(t.TempDir(), "captions.mp4")
		if err := os.WriteFile(p, all, 0600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(ff, "-v", "error", "-show_entries", "stream=codec_tag_string", "-of", "default=noprint_wrappers=1", p).CombinedOutput()
		if err != nil || !bytes.Contains(out, []byte("stpp")) {
			t.Fatalf("independent stpp inspect: %v %s", err, out)
		}
	}
}
func TestEncryptionRoundTrip(t *testing.T) {
	m := fixture(t)
	ctx := context.Background()
	key, _ := hex.DecodeString("00112233445566778899aabbccddeeff")
	info := drm.Info{Key: key, KeyID: bytes.Repeat([]byte{7}, 16), IV: bytes.Repeat([]byte{1}, 16)}
	seg := media.Segment{Index: 1, EndMS: 3000}
	for _, scheme := range []string{"cenc", "cbcs"} {
		t.Run(scheme, func(t *testing.T) {
			encrypted, e := drm.EncryptMovie(ctx, m, info, scheme)
			if e != nil {
				t.Fatal(e)
			}
			init, e := mp4.Init(encrypted)
			if e != nil {
				t.Fatal(e)
			}
			frag, e := mp4.Fragment(ctx, encrypted, seg)
			if e != nil {
				t.Fatal(e)
			}
			b := append(init, frag...)
			if scheme == "cenc" {
				p := filepath.Join(t.TempDir(), "encrypted.mp4")
				if e := os.WriteFile(p, b, 0600); e != nil {
					t.Fatal(e)
				}
				cmd := exec.Command("ffmpeg", "-v", "error", "-xerror", "-decryption_key", hex.EncodeToString(key), "-i", p, "-f", "null", "-")
				if out, e := cmd.CombinedOutput(); e != nil {
					t.Fatalf("independent CENC decrypt: %v %s", e, out)
				}
			}
			parsed, e := media.Parse(bytes.NewReader(b), int64(len(b)), media.ParseOptions{})
			if e != nil {
				t.Fatal(e)
			}
			clear, e := drm.DecryptMovie(parsed, key)
			if e != nil {
				t.Fatal(e)
			}
			out, e := mp4.Progressive(ctx, clear)
			if e != nil {
				t.Fatal(e)
			}
			decode(t, out, "mp4")
		})
	}
}

func TestHDSSelectiveEncryption(t *testing.T) {
	m := fixture(t)
	key := bytes.Repeat([]byte{4}, 16)
	iv := bytes.Repeat([]byte{8}, 16)
	b, e := hds.Fragment(context.Background(), m, media.Segment{Index: 1, EndMS: 3000}, hds.Options{Key: key, IV: iv})
	if e != nil {
		t.Fatal(e)
	}
	var clear []byte
	encrypted := 0
	for pos := 8; pos < len(b); {
		if pos+15 > len(b) {
			t.Fatal("short FLV tag")
		}
		h := append([]byte(nil), b[pos:pos+11]...)
		n := int(h[1])<<16 | int(h[2])<<8 | int(h[3])
		end := pos + 11 + n + 4
		if end > len(b) {
			t.Fatal("bad FLV tag length")
		}
		payload := b[pos+11 : pos+11+n]
		if h[0]&32 != 0 {
			encrypted++
			kind := h[0] & 31
			skip := 2
			if kind == 9 {
				skip = 5
			}
			if len(payload) < skip+24 {
				t.Fatal("short encrypted tag")
			}
			filter := payload[skip:]
			if !bytes.Equal(filter[:8], []byte{1, 'S', 'E', 0, 0, 0, 17, 128}) {
				t.Fatal("invalid Adobe SE filter")
			}
			p, e := drm.AES128Decrypt(filter[24:], key, filter[8:24])
			if e != nil {
				t.Fatal(e)
			}
			payload = append(append([]byte(nil), payload[:skip]...), p...)
			h[0] = kind
		}
		n = len(payload)
		h[1], h[2], h[3] = byte(n>>16), byte(n>>8), byte(n)
		clear = append(clear, h...)
		clear = append(clear, payload...)
		clear = append(clear, mp4.U32(uint32(n+11))...)
		pos = end
	}
	if encrypted == 0 {
		t.Fatal("no encrypted tags")
	}
	flv, e := hds.FLV(mp4.Box("mdat", clear))
	if e != nil {
		t.Fatal(e)
	}
	decode(t, flv, "flv")
}
func TestWebMIndependentDecode(t *testing.T) {
	if _, e := exec.LookPath("ffmpeg"); e != nil {
		t.Skip("ffmpeg required")
	}
	p := filepath.Join(t.TempDir(), "vp9.mp4")
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=128x72:rate=10", "-f", "lavfi", "-i", "sine=sample_rate=48000", "-t", "1", "-c:v", "libvpx-vp9", "-g", "10", "-c:a", "libopus", "-strict", "-2", "-y", p)
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("fixture VP9/Opus: %v %s", e, out)
	}
	f, e := os.Open(p)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	st, _ := f.Stat()
	m, e := media.Parse(f, st.Size(), media.ParseOptions{})
	if e != nil {
		t.Fatal(e)
	}
	init, e := webm.Init(m)
	if e != nil {
		t.Fatal(e)
	}
	frag, e := webm.Fragment(context.Background(), m, media.Segment{Index: 1, EndMS: 2000})
	if e != nil {
		t.Fatal(e)
	}
	decode(t, append(init, frag...), "webm")
	t.Run("encrypted", func(t *testing.T) {
		key := bytes.Repeat([]byte{9}, 16)
		seg := media.Segment{Index: 1, EndMS: 2000}
		encrypted, err := drm.EncryptWebMSegment(context.Background(), m, seg, drm.Info{Key: key, KeyID: bytes.Repeat([]byte{3}, 16)})
		if err != nil {
			t.Fatal(err)
		}
		head, err := webm.Init(encrypted)
		if err != nil {
			t.Fatal(err)
		}
		body, err := webm.Fragment(context.Background(), encrypted, seg)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(head, append([]byte{0x47, 0xe2, 0x90}, bytes.Repeat([]byte{3}, 16)...)) {
			t.Fatal("missing WebM content encryption key ID")
		}
		// FFmpeg's Matroska demuxer has no decryption option. Independently
		// parse the EBML block headers and decrypt with the standard library,
		// then ask FFmpeg to decode the resulting clear WebM.
		clear := decryptWebMBlocks(t, body, key)
		decode(t, append(init, clear...), "webm")
	})
}

func TestDASHAV1UsesLegacyWebM(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg required")
	}
	p := filepath.Join(t.TempDir(), "av1.mp4")
	out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=64x64:rate=3", "-t", "1", "-c:v", "libaom-av1", "-cpu-used", "8", "-threads", "2", "-crf", "40", "-g", "3", "-y", p).CombinedOutput()
	if err != nil {
		t.Fatalf("AV1 fixture: %v %s", err, out)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	m, err := media.Parse(f, st.Size(), media.ParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	header, err := dash.Init(m)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(header, []byte{0x1a, 0x45, 0xdf, 0xa3}) {
		t.Fatal("baseline DASH AV1 must use WebM")
	}
	fragment, err := dash.Segment(context.Background(), m, media.Segment{Index: 1, EndMS: 2000})
	if err != nil {
		t.Fatal(err)
	}
	decode(t, append(header, fragment...), "webm")
}

func TestPartCodecAndTimestampPreparation(t *testing.T) {
	m := fixture(t)
	second := *m
	second.Tracks = make([]*media.Track, len(m.Tracks))
	for i, source := range m.Tracks {
		track := *source
		track.CodecConfig = append([]byte(nil), source.CodecConfig...)
		if track.Type == "video" {
			track.Width = 320
			track.CodecConfig[len(track.CodecConfig)-1] ^= 1
		}
		second.Tracks[i] = &track
	}
	joined, err := media.Concat([]*media.Movie{m, &second}, []int64{2000, 2000})
	if err != nil {
		t.Fatal(err)
	}
	seg := media.Segment{Index: 3, StartMS: 2000, EndMS: 4000, ReadEndMS: 4021, Timescale: 1000, Start: 2000, Duration: 2000}
	part, selected, err := packager.PrepareSegment(joined, seg, false)
	if err != nil {
		t.Fatal(err)
	}
	if part.Tracks[0].Width != 320 || !bytes.Equal(part.Tracks[0].CodecConfig, second.Tracks[0].CodecConfig) || selected.StartMS != 2000 || selected.ReadEndMS != 4021 {
		t.Fatal("wrong part codec or modified global timeline")
	}
	want := second.Tracks[0].Samples[0].DTS + media.Rescale(2000, 1000, second.Tracks[0].Timescale)
	if part.Tracks[0].Samples[0].DTS != want {
		t.Fatal("discontinuity unexpectedly reset timestamps")
	}
	local, selected, err := packager.PrepareSegment(joined, seg, true)
	if err != nil {
		t.Fatal(err)
	}
	if selected.StartMS != 0 || selected.ReadEndMS != 2021 || selected.Start != 0 || local.Tracks[0].Samples[0].DTS != second.Tracks[0].Samples[0].DTS {
		t.Fatal("explicit local rebase lost exact/tail bounds")
	}
	for _, track := range m.Tracks {
		track.Language = "tha"
	}
	header, err := mp4.Init(m)
	if err != nil {
		t.Fatal(err)
	}
	fragment, err := mp4.Fragment(context.Background(), m, media.Segment{Index: 1, EndMS: 3000})
	if err != nil {
		t.Fatal(err)
	}
	data := append(header, fragment...)
	parsed, err := media.Parse(bytes.NewReader(data), int64(len(data)), media.ParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, track := range parsed.Tracks {
		if track.Language != "tha" {
			t.Fatal("mdhd track language was lost")
		}
	}
}

func decryptWebMBlocks(t *testing.T, data, key []byte) []byte {
	t.Helper()
	read := func(data []byte, id bool) (uint64, int) {
		if len(data) == 0 || data[0] == 0 {
			t.Fatal("invalid EBML integer")
		}
		width := 1
		mask := byte(0x80)
		for data[0]&mask == 0 {
			width++
			mask >>= 1
		}
		if width > 8 || len(data) < width {
			t.Fatal("short EBML integer")
		}
		value := uint64(data[0])
		if !id {
			value &= uint64(mask - 1)
		}
		for _, b := range data[1:width] {
			value = value<<8 | uint64(b)
		}
		return value, width
	}
	write := func(id []byte, data []byte) []byte {
		var header []byte
		for width := 1; width <= 8; width++ {
			if uint64(len(data)) < (uint64(1)<<uint(width*7))-1 {
				value := uint64(len(data)) | uint64(1)<<uint(width*7)
				header = make([]byte, width)
				for i := width - 1; i >= 0; i-- {
					header[i] = byte(value)
					value >>= 8
				}
				break
			}
		}
		return append(append(append([]byte(nil), id...), header...), data...)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	var out []byte
	for len(data) > 0 {
		id, idn := read(data, true)
		size, sn := read(data[idn:], false)
		header := idn + sn
		if id != 0x1f43b675 || size > uint64(len(data)-header) {
			t.Fatal("invalid WebM cluster")
		}
		cluster := data[header : header+int(size)]
		var clear []byte
		for len(cluster) > 0 {
			child, cn := read(cluster, true)
			n, nn := read(cluster[cn:], false)
			offset := cn + nn
			if n > uint64(len(cluster)-offset) {
				t.Fatal("short WebM child")
			}
			payload := append([]byte(nil), cluster[offset:offset+int(n)]...)
			if child == 0xa3 {
				_, trackn := read(payload, false)
				prefix := trackn + 3
				if len(payload) < prefix+9 || payload[prefix] != 1 {
					t.Fatal("invalid encrypted WebM signal")
				}
				iv := make([]byte, 16)
				copy(iv, payload[prefix+1:prefix+9])
				plain := append([]byte(nil), payload[prefix+9:]...)
				cipher.NewCTR(block, iv).XORKeyStream(plain, plain)
				payload = append(payload[:prefix], plain...)
			}
			clear = append(clear, write(cluster[:cn], payload)...)
			cluster = cluster[offset+int(n):]
		}
		out = append(out, write(data[:idn], clear)...)
		data = data[header+int(size):]
	}
	return out
}

func TestHLSTransportIFrameRanges(t *testing.T) {
	m := fixture(t)
	segs := []media.Segment{{Index: 1, EndMS: 1000}, {Index: 2, StartMS: 1000, EndMS: 2100}}
	b, e := hls.IFrames(context.Background(), m, segs, hls.Options{Selector: "-v1-a1"})
	if e != nil {
		t.Fatal(e)
	}
	lines := bytes.Split(b, []byte{'\n'})
	count := 0
	for i, line := range lines {
		if !bytes.HasPrefix(line, []byte("#EXT-X-BYTERANGE:")) {
			continue
		}
		var n, offset, index int
		if _, e := fmt.Sscanf(string(line), "#EXT-X-BYTERANGE:%d@%d", &n, &offset); e != nil {
			t.Fatal(e)
		}
		if _, e := fmt.Sscanf(string(lines[i+1]), "seg-%d-v1-a1.ts", &index); e != nil {
			t.Fatal(e)
		}
		segment, e := hls.Segment(context.Background(), m, segs[index-1], hls.Options{})
		if e != nil {
			t.Fatal(e)
		}
		if offset < 0 || offset+n > len(segment) {
			t.Fatal("range outside segment")
		}
		decode(t, segment[offset:offset+n], "ts")
		count++
	}
	if count < 2 {
		t.Fatal("missing keyframes")
	}
}
func TestManifestsAndOffsets(t *testing.T) {
	m := fixture(t)
	set := &media.MediaSet{Sequences: []media.Sequence{{Movie: m}}}
	segs := []media.Segment{{Index: 1, EndMS: 1000}, {Index: 2, StartMS: 1000, EndMS: 2100}}
	plans := [][]media.Segment{segs}
	for name, fn := range map[string]func() ([]byte, error){"dash": func() ([]byte, error) { return dash.Manifest(set, plans, dash.Options{}) }, "hds": func() ([]byte, error) { return hds.Manifest(set, plans, hds.Options{}) }, "mss": func() ([]byte, error) { return mss.Manifest(set, plans, mss.Options{}) }} {
		t.Run(name, func(t *testing.T) {
			b, e := fn()
			if e != nil {
				t.Fatal(e)
			}
			var x any
			if e = xml.Unmarshal(b, &x); e != nil {
				t.Fatalf("invalid XML: %v %s", e, b)
			}
		})
	}
	h, refs, e := mp4.FragmentLayout(m, segs[0])
	if e != nil {
		t.Fatal(e)
	}
	n := int(binary.BigEndian.Uint32(h))
	if n != len(h)-8 || string(h[n+4:]) != "mdat" {
		t.Fatal("invalid fragment layout")
	}
	var total uint32
	for _, r := range refs {
		total += r.Sample.Size
	}
	if binary.BigEndian.Uint32(h[n:n+4]) != total+8 {
		t.Fatal("mdat size disagrees")
	}
}

func TestSampleAESHTTPDecode(t *testing.T) {
	if os.Getenv("GO_VOD_SAMPLEAES_PLAYER") != "1" {
		t.Skip("opt-in player probe: installed FFmpeg fails the same legacy C SAMPLE-AES stream; ciphertext parity and decrypt/decode run separately")
	}
	m := fixture(t)
	key := bytes.Repeat([]byte{6}, 16)
	iv := bytes.Repeat([]byte{3}, 16)
	seg := media.Segment{Index: 1, EndMS: 2100}
	opts := hls.Options{EncryptionMethod: "sample-aes", Key: key, IV: iv, KeyURI: "key"}
	playlist, e := hls.Playlist(m, []media.Segment{seg}, opts)
	if e != nil {
		t.Fatal(e)
	}
	transport, e := hls.Segment(context.Background(), m, seg, opts)
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, ".m3u8"):
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			w.Write(playlist)
		case strings.HasSuffix(r.URL.Path, ".ts"):
			w.Header().Set("Content-Type", "video/mp2t")
			w.Write(transport)
		case r.URL.Path == "/key":
			w.Write(key)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	cmd := exec.Command("ffmpeg", "-v", "error", "-xerror", "-allowed_extensions", "ALL", "-i", server.URL+"/index.m3u8", "-f", "null", "-")
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("SAMPLE-AES HTTP decode: %v %s", e, out)
	}
}

func TestSampleAESTransportRoundTrip(t *testing.T) {
	m := fixture(t)
	key := bytes.Repeat([]byte{6}, 16)
	iv := bytes.Repeat([]byte{3}, 16)
	seg := media.Segment{Index: 1, EndMS: 2100}
	encrypted, e := hls.Segment(context.Background(), m, seg, hls.Options{EncryptionMethod: "sample-aes", Key: key, IV: iv})
	if e != nil {
		t.Fatal(e)
	}
	v, a := pesPayloads(t, encrypted)
	vn, af := sliceNALs(v), adtsFrames(a)
	var expectedV, expectedA [][]byte
	var annex []byte
	for _, track := range m.Tracks {
		if track.Type == "video" {
			n, sets, e := packager.NALConfig(track)
			if e != nil {
				t.Fatal(e)
			}
			for _, set := range sets {
				annex = append(annex, 0, 0, 0, 1)
				annex = append(annex, set...)
			}
			for _, s := range media.SamplesInSegment(track, seg) {
				b, e := track.ReadSample(s)
				if e != nil {
					t.Fatal(e)
				}
				for p := 0; p < len(b); {
					size := 0
					for j := 0; j < n; j++ {
						size = size<<8 | int(b[p+j])
					}
					p += n
					nal := b[p : p+size]
					if nal[0]&31 == 1 || nal[0]&31 == 5 {
						expectedV = append(expectedV, nal)
					}
					p += size
				}
			}
		} else if track.Type == "audio" {
			for _, s := range media.SamplesInSegment(track, seg) {
				b, e := track.ReadSample(s)
				if e != nil {
					t.Fatal(e)
				}
				expectedA = append(expectedA, b)
			}
		}
	}
	if len(vn) != len(expectedV) || len(af) != len(expectedA) {
		t.Fatalf("sample counts got %d/%d expected %d/%d", len(vn), len(af), len(expectedV), len(expectedA))
	}
	for i, n := range vn {
		clear, e := drm.SampleAESAVC(n, key, iv, false)
		if e != nil {
			t.Fatal(e)
		}
		if !bytes.Equal(clear, expectedV[i]) {
			t.Fatalf("AVC sample %d changed after encryption/decryption", i)
		}
		annex = append(annex, 0, 0, 0, 1)
		annex = append(annex, clear...)
	}
	for i, frame := range af {
		clear, e := drm.SampleAESAudio(frame, key, iv, false)
		if e != nil {
			t.Fatal(e)
		}
		if !bytes.Equal(clear, expectedA[i]) {
			t.Fatalf("AAC sample %d changed after encryption/decryption", i)
		}
	}
	decode(t, annex, "h264")
}
