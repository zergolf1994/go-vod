package subtitles

import (
	"bytes"
	"encoding/binary"
	"go-vod/internal/media"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestWebVTTHeaderStylesSurviveSegmentation(t *testing.T) {
	input := "WEBVTT captions\nX-TIMESTAMP-MAP=LOCAL:00:00:00.000,MPEGTS:0\n\nSTYLE\n::cue(.red) { color: red; }\n\nREGION\nid:bottom\nwidth:80%\n\nNOTE publisher\nretained header\n\ncue1\n00:00:00.000 --> 00:00:02.000 region:bottom\n<c.red>hello</c>\n"
	doc, err := Parse([]byte(input), "vtt")
	if err != nil {
		t.Fatal(err)
	}
	m := doc.Movie("eng")
	data, err := WebVTT(m, media.Segment{StartMS: 1000, EndMS: 2000})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"WEBVTT captions\n", "X-TIMESTAMP-MAP=", "STYLE\n::cue(.red)", "REGION\nid:bottom", "NOTE publisher", "cue1\n00:00:00.000 --> 00:00:02.000 region:bottom"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("missing %q: %s", want, data)
		}
	}
	if !bytes.Contains(m.Tracks[0].CodecConfig, []byte("STYLE\n")) {
		t.Fatal("fMP4 vttC lost style header")
	}
}

func TestSRTUTF16AndSegmentCrossing(t *testing.T) {
	text := "1\r\n00:00:00,500 --> 00:00:02,500\r\nสวัสดี\r\n\r\n"
	raw := []byte{0xff, 0xfe}
	for _, v := range utf16.Encode([]rune(text)) {
		var b [2]byte
		binary.LittleEndian.PutUint16(b[:], v)
		raw = append(raw, b[:]...)
	}
	doc, e := Parse(raw, "srt")
	if e != nil {
		t.Fatal(e)
	}
	m := doc.Movie("tha")
	vtt, e := WebVTT(m, media.Segment{StartMS: 1000, EndMS: 2000})
	if e != nil || !strings.Contains(string(vtt), "00:00:00.500 --> 00:00:02.500") || !bytes.Contains(vtt, []byte("สวัสดี")) {
		t.Fatalf("VTT %s %v", vtt, e)
	}
}
func TestTTMLInheritedTimingAndLineBreaks(t *testing.T) {
	doc, e := Parse([]byte(`<tt xmlns="http://www.w3.org/ns/ttml"><body begin="1s"><div><p begin="500ms" dur="2s">A &amp; B<br/>C</p></div></body></tt>`), "ttml")
	if e != nil {
		t.Fatal(e)
	}
	if len(doc.Cues) != 1 || doc.Cues[0].StartMS != 1500 || doc.Cues[0].EndMS != 3500 || doc.Cues[0].Text != "A & B\nC" {
		t.Fatalf("cue %+v", doc.Cues)
	}
}

func TestTTMLLegacyTextFlattening(t *testing.T) {
	doc, err := Parse([]byte(`<tt><body><p begin="1s" end="2s">  A  <span style="red">B <span>C</span></span><unknown>hidden</unknown><br/> D  </p></body></tt>`), "ttml")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Cues) != 1 || doc.Cues[0].Text != "A  B C\n D" {
		t.Fatalf("legacy paragraph text=%+v", doc.Cues)
	}
}
func TestCAPAndMalformed(t *testing.T) {
	b := make([]byte, 128)
	copy(b, []byte{0xea, 0x22, 0})
	block := make([]byte, 20)
	block[0] = 20
	block[1] = 0x20
	block[2] = 1
	block[4] = 2
	block[6] = 1
	block[8] = 3
	copy(block[16:], []byte{'H', 'i', 0, 0})
	b = append(b, block...)
	doc, e := Parse(b, "cap")
	if e != nil || len(doc.Cues) != 1 || doc.Cues[0].StartMS != 2000 || doc.Cues[0].EndMS != 3000 || doc.Cues[0].Text != "Hi" {
		t.Fatalf("CAP %+v %v", doc, e)
	}
	for _, raw := range []string{"1\n00:99:00,000 --> 00:00:01,000\nx", "WEBVTT\n\nid\nno timing"} {
		if _, e := Parse([]byte(raw), "srt"); e == nil {
			t.Fatal("malformed subtitle accepted")
		}
	}
}
func FuzzSubtitle(f *testing.F) {
	f.Add([]byte("1\n00:00:00,000 --> 00:00:01,000\nhello\n"), "srt")
	f.Add([]byte("<tt><body/></tt>"), "ttml")
	f.Fuzz(func(t *testing.T, b []byte, kind string) {
		if len(b) > 1<<20 {
			return
		}
		_, _ = Parse(b, kind)
	})
}
