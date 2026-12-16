package hds_test

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"go-vod/internal/media"
	"go-vod/internal/packager/hds"
	"math"
	"testing"
)

func TestManifestAMFMetadataAndAlternateAudio(t *testing.T) {
	v := &media.Track{Type: "video", Codec: "avc1", Width: 640, Height: 360, Timescale: 1000, Duration: 1000, Bitrate: 800000, Samples: []media.Sample{{Size: 123, Duration: 40}}}
	a := &media.Track{Type: "audio", Codec: ".mp3", Channels: 2, SampleRate: 44100, Timescale: 44100, Duration: 44100, Bitrate: 128000, Language: "eng", Samples: []media.Sample{{Size: 47, Duration: 1152}}}
	set := &media.MediaSet{Sequences: []media.Sequence{{Movie: &media.Movie{Timescale: 1000, Duration: 1000, Tracks: []*media.Track{v}}}, {Movie: &media.Movie{Timescale: 1000, Duration: 1000, Tracks: []*media.Track{a}}}}}
	plans := [][]media.Segment{{{Index: 1, EndMS: 1000}}, {{Index: 1, EndMS: 1000}}}
	for _, live := range []bool{false, true} {
		doc, err := hds.Manifest(set, plans, hds.Options{Live: live})
		if err != nil {
			t.Fatal(err)
		}
		var manifest struct {
			Media []struct {
				Alternate string `xml:"alternate,attr"`
				Metadata  string `xml:"metadata"`
			} `xml:"media"`
		}
		if err := xml.Unmarshal(doc, &manifest); err != nil || len(manifest.Media) != 2 || manifest.Media[1].Alternate != "true" {
			t.Fatalf("missing alternate audio sequence: %v %s", err, doc)
		}
		for i, item := range manifest.Media {
			data, err := base64.StdEncoding.DecodeString(item.Metadata)
			if err != nil || len(data) < 18 || string(data[3:13]) != "onMetaData" || data[13] != 8 {
				t.Fatal("invalid AMF metadata envelope")
			}
			count := int(binary.BigEndian.Uint32(data[14:18]))
			values := map[string]float64{}
			pos := 18
			for n := 0; n < count; n++ {
				if pos+2 > len(data) {
					t.Fatal("truncated AMF name")
				}
				length := int(binary.BigEndian.Uint16(data[pos:]))
				pos += 2
				if pos+length+1 > len(data) {
					t.Fatal("truncated AMF value")
				}
				name := string(data[pos : pos+length])
				pos += length
				kind := data[pos]
				pos++
				switch kind {
				case 0:
					if pos+8 > len(data) {
						t.Fatal("truncated AMF number")
					}
					values[name] = math.Float64frombits(binary.BigEndian.Uint64(data[pos:]))
					pos += 8
				case 1:
					if pos >= len(data) {
						t.Fatal("truncated AMF boolean")
					}
					values[name] = float64(data[pos])
					pos++
				default:
					t.Fatalf("unsupported AMF field type %d", kind)
				}
			}
			if pos+3 != len(data) || data[pos+2] != 9 {
				t.Fatal("AMF count or end marker incorrect")
			}
			_, duration := values["duration"]
			if duration == live {
				t.Fatal("AMF duration must be absent for live")
			}
			if i == 0 && (values["width"] != 640 || values["height"] != 360 || values["framerate"] != 25 || values["videocodecid"] != 7 || values["filesize"] != 123) {
				t.Fatal(values)
			}
			if i == 1 && (values["audiocodecid"] != 2 || values["audiosamplerate"] != 44100 || values["stereo"] != 1 || values["filesize"] != 47) {
				t.Fatal(values)
			}
		}
	}
}
