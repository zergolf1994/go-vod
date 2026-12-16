package media

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/big"
	"strconv"
	"strings"
	"testing"
)

func BenchmarkParseSampleIndex(b *testing.B) {
	for _, count := range []uint32{1000, 100000} {
		b.Run(strconv.FormatUint(uint64(count), 10), func(b *testing.B) {
			data := rewriteFixtureBox(indexedFixture(), []string{"moov", "trak", "mdia", "minf", "stbl", "stsz"}, func([]byte) []byte { return words(0, 4, count) })
			data = rewriteFixtureBox(data, []string{"moov", "trak", "mdia", "minf", "stbl", "stts"}, func([]byte) []byte { return words(0, 1, count, 1024) })
			data = rewriteFixtureBox(data, []string{"moov", "trak", "mdia", "minf", "stbl", "stsc"}, func([]byte) []byte { return words(0, 1, 1, count, 1) })
			data = rewriteFixtureBox(data, []string{"moov", "trak", "mdia", "mdhd"}, func(md []byte) []byte { binary.BigEndian.PutUint32(md[16:], count*1024); return md })
			data = rewriteFixtureBox(data, []string{"mdat"}, func([]byte) []byte { return make([]byte, count*4) })
			r := bytes.NewReader(data)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := Parse(r, int64(len(data)), ParseOptions{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func rewriteFixtureBox(data []byte, path []string, change func([]byte) []byte) []byte {
	boxes, err := children(data)
	if err != nil {
		panic(err)
	}
	var out []byte
	for _, box := range boxes {
		body := box.data
		if box.typ == path[0] {
			if len(path) == 1 {
				body = change(append([]byte(nil), body...))
			} else {
				body = rewriteFixtureBox(body, path[1:], change)
			}
		}
		out = append(out, testBox(box.typ, body)...)
	}
	return out
}

func TestParserAllocationAndDurationBudgets(t *testing.T) {
	boxes := bytes.Repeat(testBox("free"), 32)
	if _, err := Parse(bytes.NewReader(boxes), int64(len(boxes)), ParseOptions{MaxMetadataBytes: 128}); err == nil || !strings.Contains(err.Error(), "box count limit") {
		t.Fatal("tiny-box root scan was not bounded", err)
	}
	data := indexedFixture()
	if _, err := Parse(bytes.NewReader(data), int64(len(data)), ParseOptions{MaxIndexBytes: 383}); err == nil {
		t.Fatal("decoded sample budget ignored")
	}
	repeated := rewriteFixtureBox(data, []string{"moov", "trak"}, func(b []byte) []byte {
		return append(b, testBox("edts", testBox("elst", words(0, 2, 43, 0, 0x10000, 43, 0, 0x10000)))...)
	})
	if _, err := Parse(bytes.NewReader(repeated), int64(len(repeated)), ParseOptions{MaxSamples: 3}); err == nil {
		t.Fatal("edit list expanded the sample index beyond its budget")
	}
	for _, modify := range []func([]byte) []byte{
		func(b []byte) []byte {
			return rewriteFixtureBox(b, []string{"moov", "trak", "mdia", "mdhd"}, func(md []byte) []byte {
				binary.BigEndian.PutUint32(md[12:], 1)
				binary.BigEndian.PutUint32(md[16:], 1_000_001)
				return md
			})
		},
		func(b []byte) []byte {
			b = rewriteFixtureBox(b, []string{"moov", "trak", "mdia", "mdhd"}, func(md []byte) []byte { binary.BigEndian.PutUint32(md[12:], 1); return md })
			return rewriteFixtureBox(b, []string{"moov", "trak", "mdia", "minf", "stbl", "stts"}, func(st []byte) []byte { binary.BigEndian.PutUint32(st[12:], math.MaxUint32); return st })
		},
	} {
		bad := modify(data)
		if _, err := Parse(bytes.NewReader(bad), int64(len(bad)), ParseOptions{}); err == nil {
			t.Fatal("oversized duration accepted")
		}
	}
}

func TestOptionalTrackLabelsAndEditList(t *testing.T) {
	data := rewriteFixtureBox(indexedFixture(), []string{"moov", "trak", "mdia", "hdlr"}, func(b []byte) []byte { return append(b, []byte{4, 't', 'e', 's', 't'}...) })
	data = rewriteFixtureBox(data, []string{"moov", "trak"}, func(b []byte) []byte { return append(b, testBox("udta", testBox("name", []byte("fallback")))...) })
	for _, tc := range []struct {
		opts  ParseOptions
		label string
	}{{ParseOptions{}, ""}, {ParseOptions{ParseHDLRName: true}, "test"}, {ParseOptions{ParseUDTAName: true}, "fallback"}, {ParseOptions{ParseHDLRName: true, ParseUDTAName: true}, "test"}} {
		m, err := Parse(bytes.NewReader(data), int64(len(data)), tc.opts)
		if err != nil || m.Tracks[0].Label != tc.label {
			t.Fatalf("labels %+v: %v, %+v", tc.opts, err, m)
		}
	}
	// C applies an initial empty edit followed by one media edit. Later edit
	// list entries are deliberately ignored, and absent stss means all sync.
	data = rewriteFixtureBox(data, []string{"moov", "trak"}, func(b []byte) []byte {
		return append(b, testBox("edts", testBox("elst", words(0, 3, 100, math.MaxUint32, 0x10000, 42, 0, 0x10000, 42, 0, 0x10000)))...)
	})
	m, err := Parse(bytes.NewReader(data), int64(len(data)), ParseOptions{LegacyTiming: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Tracks[0].Samples) != 2 || m.Tracks[0].Samples[0].DTS != 4800 || !m.Tracks[0].Samples[1].Keyframe {
		t.Fatalf("legacy multiple edits: %+v", m.Tracks[0].Samples)
	}
}

func TestTimestampRescaleExtremeValues(t *testing.T) {
	for _, v := range []int64{math.MinInt64, math.MinInt64 + 1, -123456789, -1, 0, 1, 123456789, math.MaxInt64} {
		for _, from := range []uint32{1, 3, 1000, 48000, math.MaxUint32} {
			for _, to := range []uint32{1, 1000, 90000, math.MaxUint32} {
				n := new(big.Int).Mul(big.NewInt(v), new(big.Int).SetUint64(uint64(to)))
				n.Quo(n, new(big.Int).SetUint64(uint64(from)))
				want := int64(0)
				if n.Cmp(big.NewInt(math.MaxInt64)) > 0 {
					want = math.MaxInt64
				} else if n.Cmp(big.NewInt(math.MinInt64)) < 0 {
					want = math.MinInt64
				} else {
					want = n.Int64()
				}
				if got := Rescale(v, from, to); got != want {
					t.Fatalf("Rescale(%d,%d,%d)=%d want%d", v, from, to, got, want)
				}
			}
		}
	}
	if RescaleRound(-1, 2, 1) != -1 || RescaleRound(1, 2, 1) != 1 {
		t.Fatal("rounding must be nearest away from zero")
	}
}

func TestSegmentFrameLimit(t *testing.T) {
	m := &Movie{Tracks: []*Track{{Timescale: 1000, Samples: []Sample{{DTS: 0}, {DTS: 10}, {DTS: 20}}}}}
	if err := ValidateSegment(m, Segment{EndMS: 30}, 2); err == nil {
		t.Fatal("frame budget ignored")
	}
	if err := ValidateSegment(m, Segment{EndMS: 20}, 2); err != nil {
		t.Fatal(err)
	}
}
