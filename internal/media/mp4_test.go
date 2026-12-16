package media

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func testBox(typ string, data ...[]byte) []byte {
	n := 8
	for _, b := range data {
		n += len(b)
	}
	out := make([]byte, n)
	binary.BigEndian.PutUint32(out, uint32(n))
	copy(out[4:], typ)
	pos := 8
	for _, b := range data {
		copy(out[pos:], b)
		pos += len(b)
	}
	return out
}
func words(v ...uint32) []byte {
	out := make([]byte, len(v)*4)
	for i, x := range v {
		binary.BigEndian.PutUint32(out[i*4:], x)
	}
	return out
}
func indexedFixture() []byte {
	mdat := testBox("mdat", []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10})
	mvhd := make([]byte, 100)
	binary.BigEndian.PutUint32(mvhd[12:], 1000)
	binary.BigEndian.PutUint32(mvhd[16:], 2000)
	tk := make([]byte, 84)
	binary.BigEndian.PutUint32(tk[12:], 7)
	md := make([]byte, 24)
	binary.BigEndian.PutUint32(md[12:], 48000)
	binary.BigEndian.PutUint32(md[16:], 2048)
	binary.BigEndian.PutUint16(md[20:], 0x15c7)
	hd := make([]byte, 24)
	copy(hd[8:], "soun")
	entry := make([]byte, 28)
	binary.BigEndian.PutUint16(entry[6:], 1)
	binary.BigEndian.PutUint16(entry[16:], 2)
	binary.BigEndian.PutUint32(entry[24:], 48000<<16)
	stbl := testBox("stbl", testBox("stsd", words(0, 1), testBox("mp4a", entry, testBox("esds", words(0)))), testBox("stts", words(0, 1, 2, 1024)), testBox("stsz", words(0, 0, 2, 4, 6)), testBox("stsc", words(0, 1, 1, 2, 1)), testBox("stco", words(0, 1, 8)))
	moov := testBox("moov", testBox("mvhd", mvhd), testBox("trak", testBox("tkhd", tk), testBox("mdia", testBox("mdhd", md), testBox("hdlr", hd), testBox("minf", stbl))))
	return append(mdat, moov...)
}

func TestParseSampleTables(t *testing.T) {
	data := indexedFixture()
	m, e := Parse(bytes.NewReader(data), int64(len(data)), ParseOptions{})
	if e != nil {
		t.Fatal(e)
	}
	if len(m.Tracks) != 1 {
		t.Fatal("track count")
	}
	track := m.Tracks[0]
	if track.ID != 7 || track.Index != 1 || track.Language != "eng" || track.Timescale != 48000 || len(track.Samples) != 2 {
		t.Fatalf("unexpected track %+v", track)
	}
	if track.Samples[1].DTS != 1024 || track.Samples[1].Offset != 12 {
		t.Fatalf("sample index %+v", track.Samples[1])
	}
	b, e := track.ReadSample(track.Samples[1])
	if e != nil || !bytes.Equal(b, []byte{5, 6, 7, 8, 9, 10}) {
		t.Fatalf("sample data %x, %v", b, e)
	}
}
func TestParseLimitsAndTruncation(t *testing.T) {
	data := indexedFixture()
	if _, e := Parse(bytes.NewReader(data), int64(len(data)), ParseOptions{MaxSamples: 1}); e == nil {
		t.Fatal("sample limit not applied")
	}
	for _, n := range []int{0, 1, 7, 17, len(data) - 1} {
		if _, e := Parse(bytes.NewReader(data[:n]), int64(n), ParseOptions{}); e == nil {
			t.Fatalf("accepted truncated length %d", n)
		}
	}
	broken := append([]byte(nil), data...)
	binary.BigEndian.PutUint32(broken[:4], 0xfffffff0)
	if _, e := Parse(bytes.NewReader(broken), int64(len(broken)), ParseOptions{}); e == nil {
		t.Fatal("oversized root accepted")
	}
}

// Some encoders store negative offsets in a version-zero CTTS table.
// The 90 kHz sequence below decodes five video frames in 0,4,2,1,3 order.
func TestLegacyVideoCompositionOffsets(t *testing.T) {
	data := rewriteFixtureBox(indexedFixture(), []string{"moov", "trak", "mdia", "hdlr"}, func(b []byte) []byte {
		copy(b[8:], "vide")
		return b
	})
	data = rewriteFixtureBox(data, []string{"moov", "trak", "mdia", "mdhd"}, func(b []byte) []byte {
		binary.BigEndian.PutUint32(b[12:], 90000)
		binary.BigEndian.PutUint32(b[16:], 15000)
		return b
	})
	for _, tc := range []struct {
		name    string
		version uint32
		legacy  bool
		offsets [5]uint32
		wantPTS [5]int64
	}{
		{"legacy-v0-signed", 0, true, [5]uint32{0, 9000, 0, 4294961296, 4294964296}, [5]int64{6000, 18000, 12000, 9000, 15000}},
		{"legacy-v0-positive", 0, true, [5]uint32{6000, 15000, 6000, 0, 3000}, [5]int64{6000, 18000, 12000, 9000, 15000}},
		{"legacy-v1", 1, true, [5]uint32{0, 9000, 0, 4294961296, 4294964296}, [5]int64{6000, 18000, 12000, 9000, 15000}},
		{"standard-v1", 1, false, [5]uint32{0, 9000, 0, 4294961296, 4294964296}, [5]int64{0, 12000, 6000, 3000, 9000}},
		{"standard-v0-unsigned", 0, false, [5]uint32{0, 9000, 0, 4294961296, 4294964296}, [5]int64{0, 12000, 6000, 4294970296, 4294976296}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := rewriteFixtureBox(data, []string{"moov", "trak", "mdia", "minf", "stbl"}, func([]byte) []byte {
				ctts := words(tc.version<<24, 5)
				for _, offset := range tc.offsets {
					ctts = append(ctts, words(1, offset)...)
				}
				return bytes.Join([][]byte{
					testBox("stsd", words(0, 1), testBox("avc1", make([]byte, 78))),
					testBox("stts", words(0, 1, 5, 3000)), testBox("ctts", ctts),
					testBox("stsz", words(0, 2, 5)), testBox("stsc", words(0, 1, 1, 5, 1)),
					testBox("stco", words(0, 1, 8)),
				}, nil)
			})
			m, err := Parse(bytes.NewReader(raw), int64(len(raw)), ParseOptions{LegacyTiming: tc.legacy})
			if err != nil {
				t.Fatal(err)
			}
			track := m.Tracks[0]
			for i, want := range tc.wantPTS {
				s := track.Samples[i]
				if s.PTS != want || s.DTS != int64(i)*3000 {
					t.Errorf("sample %d: PTS=%d DTS=%d, want PTS=%d DTS=%d", i, s.PTS, s.DTS, want, i*3000)
				}
			}
			if track.InitialPTSDelay != tc.wantPTS[0] || tc.legacy && track.Duration != 15000 {
				t.Errorf("initial delay=%d duration=%d", track.InitialPTSDelay, track.Duration)
			}
		})
	}
}

func TestLegacySourceTiming(t *testing.T) {
	data := indexedFixture()
	roots, _ := children(data)
	moov, _ := children(roots[1].data)
	trak, _ := children(moov[1].data)
	var body []byte
	for _, a := range trak {
		body = append(body, testBox(a.typ, a.data)...)
	}
	body = append(body, testBox("edts", testBox("elst", words(0, 1, 21, 1024, 0x10000)))...)
	data = append(testBox("mdat", roots[0].data), testBox("moov", testBox("mvhd", moov[0].data), testBox("trak", body))...)
	standard, err := Parse(bytes.NewReader(data), int64(len(data)), ParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := Parse(bytes.NewReader(data), int64(len(data)), ParseOptions{LegacyTiming: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(standard.Tracks[0].Samples) != 1 || len(legacy.Tracks[0].Samples) != 2 || legacy.DurationMS() != 43 || legacy.Tracks[0].Duration != 2048 {
		t.Fatalf("standard=%+v legacy=%+v track=%+v", standard, legacy, legacy.Tracks[0])
	}
}

func TestCompressedMovie(t *testing.T) {
	data := indexedFixture()
	roots, _ := children(data)
	plain := testBox("moov", roots[1].data)
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	_, _ = zw.Write(plain)
	_ = zw.Close()
	cmov := testBox("moov", testBox("cmov", testBox("dcom", []byte("zlib")), testBox("cmvd", words(uint32(len(plain))), compressed.Bytes())))
	data = append(testBox("mdat", roots[0].data), cmov...)
	m, err := Parse(bytes.NewReader(data), int64(len(data)), ParseOptions{})
	if err != nil || len(m.Tracks[0].Samples) != 2 {
		t.Fatalf("compressed movie: %v", err)
	}
	if _, err = Parse(bytes.NewReader(data), int64(len(data)), ParseOptions{MaxMetadataBytes: int64(len(cmov))}); err == nil {
		t.Fatal("uncompressed allocation limit ignored")
	}
	broken := append([]byte(nil), data...)
	broken[len(broken)-1] ^= 1
	if _, err = Parse(bytes.NewReader(broken), int64(len(broken)), ParseOptions{}); err == nil {
		t.Fatal("invalid zlib checksum accepted")
	}
}

func TestESDSCodecAndChannelTypes(t *testing.T) {
	for _, tc := range []struct {
		object   byte
		asc      []byte
		codec    string
		channels uint16
	}{{0x40, []byte{0x11, 0x88}, "mp4a", 1}, {0x69, nil, ".mp3", 2}, {0x6b, nil, ".mp3", 2}, {0xa9, nil, "dtsc", 2}} {
		body := append([]byte{tc.object, 0x15, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, append([]byte{5, byte(len(tc.asc))}, tc.asc...)...)
		esds := testBox("esds", words(0), append([]byte{4, byte(len(body))}, body...))
		entry := make([]byte, 28)
		binary.BigEndian.PutUint16(entry[16:], 2)
		binary.BigEndian.PutUint32(entry[24:], 48000<<16)
		track := &Track{Type: "audio"}
		p := &parseState{}
		err := p.parseDescription(track, &atom{data: append(words(0, 1), testBox("mp4a", entry, esds)...)})
		if err != nil {
			t.Fatal(err)
		}
		if track.Codec != tc.codec || track.ObjectType != tc.object || track.Channels != tc.channels {
			t.Fatalf("object%x track=%+v", tc.object, track)
		}
	}
}
func TestEditListPrerollSegment(t *testing.T) {
	track := &Track{Type: "video", Timescale: 1000, Samples: []Sample{{DTS: -80, PTS: 0, Duration: 40, Keyframe: true}, {DTS: -40, PTS: 120, Duration: 40}, {DTS: 0, PTS: 40, Duration: 40}, {DTS: 40, PTS: 80, Duration: 40}, {DTS: 80, PTS: 160, Duration: 40, Keyframe: true}}}
	samples := SamplesInSegment(track, Segment{StartMS: 0, EndMS: 160})
	if len(samples) != 4 || !samples[0].Keyframe {
		t.Fatalf("lost decoder preroll: %+v", samples)
	}
}
func TestSelectIndexesAndLanguages(t *testing.T) {
	m := &Movie{Tracks: []*Track{{ID: 10, Type: "video"}, {ID: 22, Type: "video"}, {ID: 3, Type: "audio", Language: "tha"}, {ID: 8, Type: "audio", Language: "eng"}}}
	out := Select(m, []uint32{2}, []uint32{0}, []string{"eng"})
	if len(out.Tracks) != 2 || out.Tracks[0].ID != 22 || out.Tracks[1].ID != 8 {
		t.Fatalf("selection %+v", out.Tracks)
	}
	if len(Select(m, []uint32{}, []uint32{}, nil).Tracks) != 0 {
		t.Fatal("empty selectors must exclude")
	}
}

func TestSelectRetainsOriginalOrdinal(t *testing.T) {
	m := &Movie{Tracks: []*Track{{ID: 1, Index: 1, Type: "video"}, {ID: 9, Index: 2, Type: "video"}}}
	once := Select(m, []uint32{2}, nil, nil)
	twice := Select(once, []uint32{2}, nil, nil)
	if len(twice.Tracks) != 1 || twice.Tracks[0].ID != 9 {
		t.Fatal("source selection renumbered track")
	}
}

func TestDiscontinuousCodecViews(t *testing.T) {
	mk := func(codec string, timescale uint32) *Movie {
		return &Movie{Timescale: 1000, Duration: 2000, Tracks: []*Track{{ID: 1, Index: 1, Type: "video", Codec: codec, Timescale: timescale, Duration: int64(timescale) * 2, Samples: []Sample{{DTS: 0, PTS: 0, Duration: timescale, Keyframe: true}, {DTS: int64(timescale), PTS: int64(timescale), Duration: timescale}}}}}
	}
	m, e := Concat([]*Movie{mk("avc1", 1000), mk("hvc1", 90000)}, nil)
	if e != nil {
		t.Fatal(e)
	}
	if CompatibleCodecs(m) || len(m.Parts) != 2 {
		t.Fatal("lost changing codec metadata")
	}
	part, e := ForSegment(m, Segment{StartMS: 2000, EndMS: 4000})
	if e != nil {
		t.Fatal(e)
	}
	if part.Tracks[0].Codec != "hvc1" || part.Tracks[0].Samples[0].DTS != 180000 {
		t.Fatalf("part %+v", part.Tracks[0])
	}
	if _, e = ForSegment(m, Segment{StartMS: 1000, EndMS: 3000}); e == nil {
		t.Fatal("cross-codec segment accepted")
	}
}

func BenchmarkParseSampleTables(b *testing.B) {
	data := indexedFixture()
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for i := 0; i < b.N; i++ {
		if _, e := Parse(bytes.NewReader(data), int64(len(data)), ParseOptions{}); e != nil {
			b.Fatal(e)
		}
	}
}

func TestFFmpegMP4Variants(t *testing.T) {
	if testing.Short() {
		t.Skip("external fixture integration")
	}
	ff, e := exec.LookPath("ffmpeg")
	if e != nil {
		t.Skip("ffmpeg unavailable")
	}
	for _, fragmented := range []bool{false, true} {
		name := "ordinary"
		flags := "+faststart"
		if fragmented {
			name = "fragmented"
			flags = "+empty_moov+frag_keyframe+default_base_moof"
		}
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "fixture.mp4")
			args := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=size=64x64:rate=25:duration=0.4", "-f", "lavfi", "-i", "sine=frequency=1000:sample_rate=48000:duration=0.4", "-c:v", "libx264", "-g", "5", "-bf", "2", "-c:a", "aac", "-movflags", flags, path}
			if b, e := exec.Command(ff, args...).CombinedOutput(); e != nil {
				t.Fatalf("fixture: %v %s", e, b)
			}
			f, e := os.Open(path)
			if e != nil {
				t.Fatal(e)
			}
			defer f.Close()
			st, _ := f.Stat()
			m, e := Parse(f, st.Size(), ParseOptions{})
			if e != nil {
				t.Fatal(e)
			}
			if len(m.Tracks) != 2 {
				t.Fatalf("expected audio/video: %+v", m)
			}
			for _, tr := range m.Tracks {
				if len(tr.Samples) == 0 {
					t.Fatal("empty track")
				}
				for _, s := range tr.Samples {
					if _, e := tr.ReadSample(s); e != nil {
						t.Fatal(e)
					}
				}
			}
			seg := SamplesInSegment(m.Tracks[0], Segment{StartMS: 0, EndMS: 200})
			if len(seg) == 0 || !seg[0].Keyframe {
				t.Fatal("first segment missing random access frame")
			}
		})
	}
}

func FuzzParseMP4(f *testing.F) {
	f.Add(indexedFixture())
	f.Add([]byte{0, 0, 0, 8, 'm', 'o', 'o', 'v'})
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 1<<20 {
			return
		}
		_, _ = Parse(bytes.NewReader(b), int64(len(b)), ParseOptions{MaxMetadataBytes: 1 << 20, MaxSamples: 1024, MaxTracks: 16})
	})
}
