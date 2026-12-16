package mapping

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

type Selection struct {
	Video, Audio, Subtitle []uint32
	Explicit               bool
}
type Request struct {
	DirectURL                    string `json:"-"`
	Friendly                     bool   `json:"-"`
	Protocol, Source, File, Base string
	TransformFile                string // canonical thumbnail/sprite/volume filename without selectors
	Sources                      []string
	ClipFrom, ClipTo             int64
	HasClipFrom, HasClipTo       bool
	PathSelection                Selection
	Selection                    Selection
	FileSelections               map[int]Selection
	SequenceSelections           map[string]Selection
	Files                        []int
	SequenceIDs                  []string
	Languages                    []string
	Shift                        map[string]int64
	Speed                        float64
	Segment                      int
	ClipIndex                    int
	Version                      uint32 // URL xN is one-based; zero means omitted
	PTSDelay                     uint32
}

var shiftToken = regexp.MustCompile(`^([vas])(-?[0-9]+)(?:-|$)`)
var hdsFragment = regexp.MustCompile(`^(.*)-Seg([0-9]+)-Frag([0-9]+)$`)
var thumbFile = regexp.MustCompile(`^thumb-?([+-]?[0-9]+)((?:-w[0-9]+)?(?:-h[0-9]+)?)(.*)\.(jpg|jpeg)$`)
var spriteFile = regexp.MustCompile(`^sprite-?([1-9][0-9]*)((?:-w[0-9]+)?(?:-h[0-9]+)?)(.*)\.(jpg|jpeg)$`)

func ParseRequest(raw string) (Request, error) {
	r := Request{FileSelections: map[int]Selection{}, SequenceSelections: map[string]Selection{}, Shift: map[string]int64{}, Speed: 1}
	if strings.ContainsAny(raw, "\x00\\") {
		return r, errors.New("invalid URL path")
	}
	p := strings.Split(strings.Trim(raw, "/"), "/")
	if len(p) < 2 {
		return r, errors.New("expected /protocol/source/item")
	}
	r.Protocol = p[0]
	switch r.Protocol {
	case "hls", "dash", "hds", "mss", "thumb", "sprite", "volume_map", "mp4":
	default:
		return r, errors.New("unknown protocol")
	}
	end := len(p) - 1
	r.File = p[end]
	if r.Protocol == "mss" && end > 1 && strings.HasPrefix(p[end-1], "QualityLevels(") {
		r.File = p[end-1] + "/" + p[end]
		end--
	}
	if r.Protocol == "mp4" {
		end = len(p)
		r.File = "clip.mp4"
	}
	var src []string
	for i := 1; i < end; i++ {
		v := p[i]
		switch v {
		case "clipFrom", "clipTo", "tracks", "shift", "speed", "lang":
			if i+1 >= end {
				return r, errors.New("missing path parameter")
			}
			i++
			a := p[i]
			switch v {
			case "clipFrom", "clipTo":
				n, e := strconv.ParseInt(a, 10, 64)
				if e != nil || n < 0 {
					return r, errors.New("invalid clip time")
				}
				if v == "clipFrom" {
					r.ClipFrom = n
					r.HasClipFrom = true
				} else {
					r.ClipTo = n
					r.HasClipTo = true
				}
			case "tracks":
				s, e := ParseSelection(a)
				if e != nil {
					return r, e
				}
				r.PathSelection = s
			case "lang":
				r.Languages = strings.Split(a, "-")
			case "speed":
				f, e := strconv.ParseFloat(a, 64)
				if e != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0.5 || f > 2 || math.Abs(f*100-math.Round(f*100)) > 1e-7 {
					return r, errors.New("invalid speed")
				}
				r.Speed = f
			case "shift":
				for a != "" {
					match := shiftToken.FindStringSubmatch(a)
					if match == nil {
						return r, errors.New("invalid shift")
					}
					n, e := strconv.ParseInt(match[2], 10, 64)
					if e != nil {
						return r, e
					}
					r.Shift[match[1]] = n
					a = a[len(match[0]):]
				}
			}
		default:
			if v == ".." || v == "." || v == "" {
				return r, errors.New("invalid source path")
			}
			src = append(src, v)
		}
	}
	r.Source = strings.Join(src, "/")
	if r.HasClipTo && r.ClipTo <= r.ClipFrom {
		return r, errors.New("clipTo must exceed clipFrom")
	}
	if r.Source == "" {
		return r, errors.New("missing source")
	}
	r.Sources = []string{r.Source}
	if strings.HasSuffix(r.Source, ".urlset") {
		parts := strings.Split(strings.TrimSuffix(r.Source, ".urlset"), ",")
		if len(parts) < 3 || len(parts) > 34 {
			return r, errors.New("invalid urlset")
		}
		r.Sources = nil
		for _, m := range parts[1 : len(parts)-1] {
			r.Sources = append(r.Sources, parts[0]+m+parts[len(parts)-1])
		}
	}
	base := strings.TrimSuffix(r.File, path.Ext(r.File))
	if r.Protocol == "thumb" || r.Protocol == "sprite" || r.Protocol == "volume_map" {
		r.TransformFile = r.File
		if r.Protocol == "sprite" && r.File == "sprite.vtt" {
			r.Base = "sprite"
			return r, nil
		}
		if r.Protocol == "volume_map" {
			if (base != "volume_map" && !strings.HasPrefix(base, "volume_map-")) || path.Ext(r.File) != ".csv" {
				return r, errors.New("invalid volume-map filename")
			}
			r.TransformFile = "volume_map.csv"
		} else {
			re := thumbFile
			if r.Protocol == "sprite" {
				re = spriteFile
			}
			match := re.FindStringSubmatch(r.File)
			if match == nil {
				return r, errors.New("invalid image filename")
			}
			if match[3] != "" && !strings.HasPrefix(match[3], "-") {
				return r, errors.New("invalid image selector")
			}
			r.TransformFile = r.Protocol + "-" + match[1] + match[2] + "." + match[4]
			base = r.Protocol + match[3]
		}
	}
	if r.Protocol == "hds" {
		if match := hdsFragment.FindStringSubmatch(r.File); match != nil {
			n, e := strconv.Atoi(match[3])
			if e != nil || n < 1 || match[2] != "1" {
				return r, errors.New("invalid HDS fragment number")
			}
			r.Segment = n
			base = match[1]
		}
	}
	toks := strings.Split(base, "-")
	r.Base = toks[0]
	if r.Base == "seg" || r.Base == "fragment" || r.Base == "iframe" {
		if len(toks) < 2 {
			return r, errors.New("missing segment number")
		}
		n, e := strconv.Atoi(toks[1])
		if e != nil || n < 1 {
			return r, errors.New("segment numbers start at 1")
		}
		r.Segment = n
		toks = append(toks[:1], toks[2:]...)
	}
	if r.Protocol == "mss" && strings.HasPrefix(r.File, "QualityLevels(") || r.Protocol == "mp4" {
		return r, nil
	}
	current := 0
	currentID := ""
	var group Selection
	flush := func() {
		if group.Explicit {
			if currentID != "" {
				r.SequenceSelections[currentID] = group
			} else if current == 0 {
				r.Selection = group
			} else {
				r.FileSelections[current] = group
			}
		}
		group = Selection{}
	}
	for _, s := range toks[1:] {
		if s == "" {
			return r, errors.New("empty selector")
		}
		switch s[0] {
		case 'i':
			n, e := strconv.ParseUint(s[1:], 10, 32)
			if e != nil || n == 0 || r.Segment == 0 || uint64(r.Segment)+n > math.MaxUint32 {
				return r, errors.New("invalid segment index shift")
			}
			r.Segment += int(n)
		case 'p':
			n, e := strconv.ParseUint(s[1:], 10, 32)
			if e != nil || n == 0 {
				return r, errors.New("invalid PTS delay")
			}
			r.PTSDelay = uint32(n)
		case 'x':
			n, e := strconv.ParseUint(s[1:], 10, 32)
			if e != nil || n == 0 {
				return r, errors.New("invalid version selector")
			}
			r.Version = uint32(n)
		case 'c':
			n, e := strconv.Atoi(s[1:])
			if e != nil || n < 1 {
				return r, errors.New("invalid clip selector")
			}
			r.ClipIndex = n
		case 'f':
			flush()
			currentID = ""
			n, e := strconv.Atoi(s[1:])
			if e != nil || n < 1 || n > 32 {
				return r, errors.New("invalid file selector")
			}
			current = n
			r.Files = append(r.Files, n)
		case 's':
			flush()
			current = 0
			currentID = s[1:]
			if currentID == "" || len(r.SequenceIDs) >= 32 {
				return r, errors.New("invalid sequence id")
			}
			r.SequenceIDs = append(r.SequenceIDs, s[1:])
		case 'l':
			r.Languages = append(r.Languages, s[1:])
		case 'v', 'a':
			ss, e := ParseSelection(s)
			if e != nil {
				return r, e
			}
			group.Explicit = true
			group.Video = append(group.Video, ss.Video...)
			group.Audio = append(group.Audio, ss.Audio...)
		default:
			return r, fmt.Errorf("unknown selector %q", s)
		}
	}
	flush()
	return r, nil
}
func ParseSelection(raw string) (Selection, error) {
	s := Selection{Explicit: true}
	for _, p := range strings.Split(raw, "-") {
		if len(p) < 2 {
			return s, errors.New("invalid track selector")
		}
		n, e := strconv.ParseUint(p[1:], 10, 32)
		if e != nil {
			return s, e
		}
		switch p[0] {
		case 'v':
			s.Video = append(s.Video, uint32(n))
		case 'a':
			s.Audio = append(s.Audio, uint32(n))
		case 's':
			s.Subtitle = append(s.Subtitle, uint32(n))
		default:
			return s, errors.New("unknown track selector")
		}
	}
	return s, nil
}
func (r Request) IncludesSequence(index int, id string) bool {
	if len(r.Files) == 0 && len(r.SequenceIDs) == 0 {
		return true
	}
	for _, n := range r.Files {
		if n == index {
			return true
		}
	}
	for _, s := range r.SequenceIDs {
		if s == id {
			return true
		}
	}
	return false
}
func (r Request) EscapedBasePath() string {
	p := "/" + r.Protocol + "/" + r.Source + "/"
	u := url.URL{Path: p}
	return u.EscapedPath()
}
