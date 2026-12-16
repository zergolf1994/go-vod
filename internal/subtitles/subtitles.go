// Package subtitles normalizes supported sidecar caption formats to WebVTT cues.
package subtitles

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"go-vod/internal/media"
	"io"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

type Cue struct {
	ID             string
	StartMS, EndMS int64
	Settings, Text string
}
type Document struct {
	Header string
	Cues   []Cue
}

func Parse(data []byte, format string) (*Document, error) {
	if len(data) > 64<<20 {
		return nil, errors.New("subtitle exceeds 64 MiB")
	}
	format = strings.ToLower(strings.TrimPrefix(filepath.Ext("x."+format), "."))
	if len(data) >= 3 && data[0] == 0xea && data[1] == 0x22 {
		return parseCAP(data)
	}
	text, e := decodeText(data)
	if e != nil {
		return nil, e
	}
	trim := strings.TrimSpace(text)
	if format == "cap" {
		return parseCAP(data)
	}
	if format == "ttml" || format == "dfxp" || format == "xml" || strings.HasPrefix(trim, "<?xml") || strings.HasPrefix(trim, "<tt") {
		return parseTTML(text)
	}
	if format == "vtt" || format == "webvtt" || strings.HasPrefix(trim, "WEBVTT") {
		return parseText(text, true)
	}
	if format == "srt" || strings.Contains(text, "-->") {
		return parseText(text, false)
	}
	return nil, fmt.Errorf("unknown subtitle format %q", format)
}

func decodeText(data []byte) (string, error) {
	if len(data) >= 2 && ((data[0] == 0xff && data[1] == 0xfe) || (data[0] == 0xfe && data[1] == 0xff)) {
		little := data[0] == 0xff
		data = data[2:]
		if len(data)%2 != 0 {
			return "", errors.New("odd UTF-16 subtitle byte count")
		}
		u := make([]uint16, len(data)/2)
		for i := range u {
			if little {
				u[i] = binary.LittleEndian.Uint16(data[i*2:])
			} else {
				u[i] = binary.BigEndian.Uint16(data[i*2:])
			}
		}
		return string(utf16.Decode(u)), nil
	}
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	if !utf8.Valid(data) {
		return "", errors.New("subtitle is not valid UTF-8 or BOM-marked UTF-16")
	}
	return string(data), nil
}

func parseText(text string, vtt bool) (*Document, error) {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(text, "\n")
	doc := &Document{}
	if vtt {
		if len(lines) == 0 || !strings.HasPrefix(strings.TrimSpace(lines[0]), "WEBVTT") {
			return nil, errors.New("missing WEBVTT header")
		}
		doc.Header = lines[0] + "\n"
		i := 1
		for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
			doc.Header += lines[i] + "\n"
			i++
		}
		doc.Header += "\n"
		lines = lines[i:]
	}
	for i := 0; i < len(lines); {
		for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
			i++
		}
		if i == len(lines) {
			break
		}
		start := i
		for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
			i++
		}
		block := lines[start:i]
		if len(block) == 0 {
			continue
		}
		if vtt && (strings.HasPrefix(block[0], "NOTE") || block[0] == "STYLE" || block[0] == "REGION") {
			if len(doc.Cues) == 0 {
				doc.Header += strings.Join(block, "\n") + "\n\n"
			}
			continue
		}
		line := 0
		id := ""
		if !strings.Contains(block[0], "-->") {
			id = block[0]
			line = 1
		}
		if line >= len(block) {
			return nil, errors.New("subtitle cue lacks timing")
		}
		parts := strings.SplitN(block[line], "-->", 2)
		if len(parts) != 2 {
			return nil, errors.New("invalid cue timing")
		}
		a, e := parseTimestamp(strings.TrimSpace(parts[0]))
		if e != nil {
			return nil, e
		}
		end := strings.Fields(strings.TrimSpace(parts[1]))
		if len(end) == 0 {
			return nil, errors.New("cue lacks end time")
		}
		b, e := parseTimestamp(end[0])
		if e != nil {
			return nil, e
		}
		if b <= a {
			return nil, errors.New("subtitle cue duration must be positive")
		}
		settings := ""
		if len(end) > 1 {
			settings = strings.Join(end[1:], " ")
		}
		doc.Cues = append(doc.Cues, Cue{ID: id, StartMS: a, EndMS: b, Settings: settings, Text: strings.Join(block[line+1:], "\n")})
		if len(doc.Cues) > 1_000_000 {
			return nil, errors.New("subtitle cue limit exceeded")
		}
	}
	sort.SliceStable(doc.Cues, func(i, j int) bool { return doc.Cues[i].StartMS < doc.Cues[j].StartMS })
	return doc, nil
}

func parseTimestamp(s string) (int64, error) {
	s = strings.ReplaceAll(s, ",", ".")
	p := strings.Split(s, ":")
	if len(p) != 2 && len(p) != 3 {
		return 0, fmt.Errorf("invalid subtitle timestamp %q", s)
	}
	var h, m int64
	var e error
	if len(p) == 3 {
		h, e = strconv.ParseInt(p[0], 10, 64)
		if e != nil || h < 0 || h > 1000000 {
			return 0, errors.New("invalid subtitle hour")
		}
		p = p[1:]
	}
	m, e = strconv.ParseInt(p[0], 10, 64)
	if e != nil || m < 0 || m >= 60 {
		return 0, errors.New("invalid subtitle minute")
	}
	sec := strings.SplitN(p[1], ".", 2)
	ss, e := strconv.ParseInt(sec[0], 10, 64)
	if e != nil || ss < 0 || ss >= 60 {
		return 0, errors.New("invalid subtitle second")
	}
	ms := int64(0)
	if len(sec) == 2 {
		if len(sec[1]) == 0 || len(sec[1]) > 3 {
			return 0, errors.New("subtitle milliseconds need 1-3 digits")
		}
		frac := sec[1] + strings.Repeat("0", 3-len(sec[1]))
		ms, e = strconv.ParseInt(frac, 10, 64)
		if e != nil || ms < 0 {
			return 0, errors.New("invalid subtitle milliseconds")
		}
	}
	return ((h*60+m)*60+ss)*1000 + ms, nil
}

type timedNode struct {
	start, end int64
	name       string
}

func attr(a []xml.Attr, name string) string {
	for _, v := range a {
		if v.Name.Local == name {
			return v.Value
		}
	}
	return ""
}
func parseTTML(text string) (*Document, error) {
	dec := xml.NewDecoder(strings.NewReader(text))
	doc := &Document{}
	stack := []timedNode{}
	frameRate := 30.0
	tickRate := 1.0
	var current *Cue
	var content strings.Builder
	for {
		token, e := dec.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, fmt.Errorf("TTML XML: %w", e)
		}
		switch v := token.(type) {
		case xml.StartElement:
			if len(stack) > 128 {
				return nil, errors.New("TTML nesting limit exceeded")
			}
			parent := timedNode{end: math.MaxInt64}
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			node := timedNode{start: parent.start, end: parent.end, name: v.Name.Local}
			if v.Name.Local == "tt" {
				if s := attr(v.Attr, "frameRate"); s != "" {
					frameRate, e = strconv.ParseFloat(s, 64)
					if e != nil || frameRate <= 0 {
						return nil, errors.New("invalid TTML frame rate")
					}
				}
				if s := attr(v.Attr, "frameRateMultiplier"); s != "" {
					p := strings.Fields(s)
					if len(p) != 2 {
						return nil, errors.New("invalid frame rate multiplier")
					}
					n, e1 := strconv.ParseFloat(p[0], 64)
					d, e2 := strconv.ParseFloat(p[1], 64)
					if e1 != nil || e2 != nil || n <= 0 || d <= 0 {
						return nil, errors.New("invalid frame rate multiplier")
					}
					frameRate *= n / d
				}
				if s := attr(v.Attr, "tickRate"); s != "" {
					tickRate, e = strconv.ParseFloat(s, 64)
					if e != nil || tickRate <= 0 {
						return nil, errors.New("invalid TTML tick rate")
					}
				}
			}
			if s := attr(v.Attr, "begin"); s != "" {
				d, e := ttmlTime(s, frameRate, tickRate)
				if e != nil {
					return nil, e
				}
				if d > math.MaxInt64-parent.start {
					return nil, errors.New("TTML time overflow")
				}
				node.start = parent.start + d
			}
			if s := attr(v.Attr, "end"); s != "" {
				d, e := ttmlTime(s, frameRate, tickRate)
				if e != nil {
					return nil, e
				}
				if d > math.MaxInt64-parent.start {
					return nil, errors.New("TTML time overflow")
				}
				node.end = parent.start + d
			}
			if s := attr(v.Attr, "dur"); s != "" {
				d, e := ttmlTime(s, frameRate, tickRate)
				if e != nil {
					return nil, e
				}
				if d > math.MaxInt64-node.start {
					return nil, errors.New("TTML duration overflow")
				}
				if node.start+d < node.end {
					node.end = node.start + d
				}
			}
			if node.end > parent.end {
				node.end = parent.end
			}
			stack = append(stack, node)
			if v.Name.Local == "p" {
				if current != nil {
					return nil, errors.New("nested TTML paragraphs")
				}
				if node.end == math.MaxInt64 || node.end <= node.start {
					return nil, errors.New("TTML cue requires a finite positive duration")
				}
				current = &Cue{ID: attr(v.Attr, "id"), StartMS: node.start, EndMS: node.end}
				content.Reset()
			} else if current != nil && v.Name.Local == "br" && ttmlTextAllowed(stack[:len(stack)-1]) {
				content.WriteByte('\n')
			}
		case xml.CharData:
			if current != nil && ttmlTextAllowed(stack) {
				content.Write(v)
			}
		case xml.EndElement:
			if v.Name.Local == "p" && current != nil {
				// C preserves interior whitespace and strips only paragraph edges;
				// spans contribute text, while styling and other elements are ignored.
				s := strings.TrimSpace(content.String())
				current.Text = s
				doc.Cues = append(doc.Cues, *current)
				current = nil
				if len(doc.Cues) > 1_000_000 {
					return nil, errors.New("subtitle cue limit exceeded")
				}
			}
			if len(stack) == 0 {
				return nil, errors.New("TTML element imbalance")
			}
			stack = stack[:len(stack)-1]
		}
	}
	sort.SliceStable(doc.Cues, func(i, j int) bool { return doc.Cues[i].StartMS < doc.Cues[j].StartMS })
	return doc, nil
}

func ttmlTextAllowed(stack []timedNode) bool {
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i].name == "p" {
			return true
		}
		if stack[i].name != "span" {
			return false
		}
	}
	return false
}
func ttmlTime(s string, frames, ticks float64) (int64, error) {
	if strings.Count(s, ":") == 3 {
		p := strings.Split(s, ":")
		base, e := parseTimestamp(strings.Join(p[:3], ":"))
		if e != nil {
			return 0, e
		}
		f, e := strconv.ParseFloat(p[3], 64)
		if e != nil || f < 0 {
			return 0, errors.New("invalid TTML frame time")
		}
		return base + int64(f*1000/frames), nil
	}
	if strings.Contains(s, ":") {
		return parseTimestamp(s)
	}
	units := []struct {
		unit  string
		scale float64
	}{{"ms", 1}, {"h", 3600000}, {"m", 60000}, {"s", 1000}, {"f", 1000 / frames}, {"t", 1000 / ticks}}
	for _, u := range units {
		if strings.HasSuffix(s, u.unit) {
			v, e := strconv.ParseFloat(strings.TrimSuffix(s, u.unit), 64)
			n := v * u.scale
			if e != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) || n >= math.MaxInt64 {
				return 0, errors.New("invalid TTML offset")
			}
			return int64(n), nil
		}
	}
	return 0, fmt.Errorf("invalid TTML timestamp %q", s)
}

func parseCAP(b []byte) (*Document, error) {
	if len(b) < 128 || b[0] != 0xea || b[1] != 0x22 || b[2] > 3 {
		return nil, errors.New("invalid Cheetah CAP header")
	}
	var blocks [][]byte
	for pos := 128; pos < len(b); {
		n := int(b[pos])
		if n == 0 {
			pos++
			continue
		}
		if n > len(b)-pos {
			return nil, errors.New("truncated CAP block")
		}
		block := b[pos : pos+n]
		pos += n
		if n < 2 {
			continue
		}
		header := 12
		if block[1]&0x20 != 0 {
			header = 16
		}
		if n <= header+1 {
			continue
		}
		blocks = append(blocks, block)
	}
	doc := &Document{}
	if len(blocks) == 0 {
		return doc, nil
	}
	base := blocks[0][2]
	stamp := func(p []byte) (int64, error) {
		if len(p) < 4 || p[0] < base || p[1] > 59 || p[2] > 59 {
			return 0, errors.New("invalid CAP timestamp")
		}
		ms := int64(p[3]) * 1000 / 30
		if ms > 999 {
			ms = 999
		}
		return int64(p[0]-base)*3600000 + int64(p[1])*60000 + int64(p[2])*1000 + ms, nil
	}
	special := []string{"♪", "á", "é", "í", "ó", "ú", "â", "ê", "î", "ô", "û", "à", "è", "Ñ", "ñ", "ç", "¢", "£", "¿", "½", "®"}
	for i, block := range blocks {
		start, e := stamp(block[2:])
		if e != nil {
			return nil, e
		}
		end := start + 2000
		header := 12
		if block[1]&0x20 != 0 {
			end, e = stamp(block[6:])
			header = 16
		} else if i+1 < len(blocks) {
			end, e = stamp(blocks[i+1][2:])
		}
		if e != nil {
			return nil, e
		}
		if end <= start {
			continue
		}
		var text strings.Builder
		for _, ch := range block[header : len(block)-1] {
			switch {
			case ch == 0:
				text.WriteByte('\n')
			case ch >= 0x81 && ch <= 0x95:
				text.WriteString(special[ch-0x81])
			case ch >= 0x20 && ch < 0xc0:
				if ch < 0x80 {
					text.WriteByte(ch)
				} else {
					text.WriteRune(rune(ch))
				}
			}
		}
		doc.Cues = append(doc.Cues, Cue{StartMS: start, EndMS: end, Text: strings.TrimSpace(text.String())})
	}
	return doc, nil
}

func (d *Document) Movie(language string) *media.Movie {
	t := &media.Track{ID: 1, Type: "subtitle", Codec: "wvtt", Timescale: 1000, Language: language, Default: true}
	header := d.Header
	if !strings.HasPrefix(header, "WEBVTT") {
		header = "WEBVTT\n\n"
	}
	t.CodecConfig = box("vttC", []byte(header))
	entry := make([]byte, 8)
	binary.BigEndian.PutUint16(entry[6:], 1)
	t.SampleEntry = box("wvtt", append(entry, t.CodecConfig...))
	for _, c := range d.Cues {
		duration := c.EndMS - c.StartMS
		if duration <= 0 || duration > math.MaxUint32 {
			continue
		}
		t.Samples = append(t.Samples, media.Sample{DTS: c.StartMS, PTS: c.StartMS, Duration: uint32(duration), Size: uint32(len(c.Text)), Keyframe: true, Payload: &media.SamplePayload{Data: []byte(c.Text), CueID: c.ID, CueSettings: c.Settings}})
		if c.EndMS > t.Duration {
			t.Duration = c.EndMS
		}
	}
	return &media.Movie{Timescale: 1000, Duration: t.Duration, Tracks: []*media.Track{t}}
}
func box(typ string, b []byte) []byte {
	out := make([]byte, len(b)+8)
	binary.BigEndian.PutUint32(out, uint32(len(out)))
	copy(out[4:], typ)
	copy(out[8:], b)
	return out
}
func timestamp(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	return fmt.Sprintf("%02d:%02d:%02d.%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
}

// WebVTT preserves the media timeline in cue timestamps; cues spanning segment
// boundaries are repeated in each segment as required for segmented WebVTT.
func WebVTT(m *media.Movie, seg media.Segment) ([]byte, error) {
	var b strings.Builder
	if m == nil {
		return nil, errors.New("nil subtitle media")
	}
	header := "WEBVTT\n\n"
	for _, t := range m.Tracks {
		if t.Type == "subtitle" && len(t.CodecConfig) >= 8 && string(t.CodecConfig[4:8]) == "vttC" && bytes.HasPrefix(t.CodecConfig[8:], []byte("WEBVTT")) {
			header = string(t.CodecConfig[8:])
			break
		}
	}
	b.WriteString(strings.TrimRight(header, "\r\n") + "\n\n")
	for _, t := range m.Tracks {
		if t.Type != "subtitle" {
			continue
		}
		for _, s := range t.Samples {
			start := media.Rescale(s.PTS, t.Timescale, 1000)
			end := media.Rescale(s.PTS+int64(s.Duration), t.Timescale, 1000)
			if end <= seg.StartMS || start >= seg.EndMS {
				continue
			}
			data, e := t.ReadSample(s)
			if e != nil {
				return nil, e
			}
			if s.Payload != nil && s.Payload.CueID != "" {
				b.WriteString(s.Payload.CueID)
				b.WriteByte('\n')
			}
			fmt.Fprintf(&b, "%s --> %s", timestamp(start), timestamp(end))
			if s.Payload != nil && s.Payload.CueSettings != "" {
				b.WriteByte(' ')
				b.WriteString(s.Payload.CueSettings)
			}
			b.WriteByte('\n')
			b.Write(data)
			b.WriteString("\n\n")
		}
	}
	return []byte(b.String()), nil
}

func TTML(m *media.Movie, seg media.Segment) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><tt xmlns="http://www.w3.org/ns/ttml"><body><div>`)
	if m == nil {
		return nil, errors.New("nil subtitle media")
	}
	for _, t := range m.Tracks {
		if t.Type != "subtitle" {
			continue
		}
		for _, s := range t.Samples {
			start := media.Rescale(s.PTS, t.Timescale, 1000)
			end := media.Rescale(s.PTS+int64(s.Duration), t.Timescale, 1000)
			if end <= seg.StartMS || start >= seg.EndMS {
				continue
			}
			data, e := t.ReadSample(s)
			if e != nil {
				return nil, e
			}
			fmt.Fprintf(&b, `<p begin="%s" end="%s">`, timestamp(start), timestamp(end))
			lines := bytes.Split(data, []byte{'\n'})
			for i, line := range lines {
				if i > 0 {
					b.WriteString("<br/>")
				}
				if e = xml.EscapeText(&b, line); e != nil {
					return nil, e
				}
			}
			b.WriteString("</p>")
		}
	}
	b.WriteString("</div></body></tt>")
	return b.Bytes(), nil
}

// CueSample builds the ISO WebVTT sample payload for fragmented MP4 outputs.
func CueSample(s media.Sample, text []byte) []byte {
	var b []byte
	if s.Payload != nil && s.Payload.CueID != "" {
		b = append(b, box("iden", []byte(s.Payload.CueID))...)
	}
	if s.Payload != nil && s.Payload.CueSettings != "" {
		b = append(b, box("sttg", []byte(s.Payload.CueSettings))...)
	}
	b = append(b, box("payl", text)...)
	return box("vttc", b)
}
