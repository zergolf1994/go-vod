package dash_test

import (
	"encoding/xml"
	"go-vod/internal/media"
	"go-vod/internal/packager/dash"
	"strings"
	"testing"
)

func TestIndependentTrackTimelinesAndSparseURLs(t *testing.T) {
	video := &media.Track{ID: 1, Index: 3, Type: "video", Codec: "avc1", Timescale: 1000, Duration: 4000}
	audio := &media.Track{ID: 2, Index: 2, Type: "audio", Codec: "mp4a", Timescale: 1000, Duration: 4021}
	set := &media.MediaSet{Sequences: []media.Sequence{{Index: 4, Movie: &media.Movie{Timescale: 1000, Duration: 4021, Tracks: []*media.Track{video, audio}}}}}
	videoPlan := []media.Segment{{Index: 1, EndMS: 2000}, {Index: 3, StartMS: 2000, EndMS: 4000}}
	audioPlan := []media.Segment{{Index: 1, EndMS: 1003}, {Index: 2, StartMS: 1003, EndMS: 2006}, {Index: 3, StartMS: 2006, EndMS: 3009}, {Index: 4, StartMS: 3009, EndMS: 4000}, {Index: 5, StartMS: 4000, EndMS: 4021}}
	b, err := dash.Manifest(set, [][]media.Segment{videoPlan}, dash.Options{TrackSegments: func(sequence int, track *media.Track) ([]media.Segment, error) {
		if sequence != 0 {
			t.Fatalf("callback received sequence ordinal %d instead of slice index", sequence)
		}
		if track.Type == "audio" {
			return audioPlan, nil
		}
		return videoPlan, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Duration string `xml:"mediaPresentationDuration,attr"`
		Period   struct {
			Sets []struct {
				Type string `xml:"contentType,attr"`
				Rep  struct {
					List struct {
						URLs []struct {
							Media string `xml:"media,attr"`
						} `xml:"SegmentURL"`
					} `xml:"SegmentList"`
					Template struct {
						Media    string `xml:"media,attr"`
						Timeline struct {
							Entries []struct {
								Duration int `xml:"d,attr"`
							} `xml:"S"`
						} `xml:"SegmentTimeline"`
					} `xml:"SegmentTemplate"`
				} `xml:"Representation"`
			} `xml:"AdaptationSet"`
		} `xml:"Period"`
	}
	if err := xml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Duration != "PT4.021S" {
		t.Fatalf("audio tail omitted: %s", b)
	}
	if len(doc.Period.Sets) != 2 {
		t.Fatalf("missing representations: %s", b)
	}
	v, a := doc.Period.Sets[0], doc.Period.Sets[1]
	if len(v.Rep.List.URLs) != 2 || v.Rep.List.URLs[1].Media != "fragment-3-f4-v3-x3.m4s" {
		t.Fatalf("sparse/original selectors lost: %s", b)
	}
	if len(a.Rep.Template.Timeline.Entries) != 5 || a.Rep.Template.Timeline.Entries[0].Duration != 1003 || !strings.Contains(a.Rep.Template.Media, "-f4-a2") {
		t.Fatalf("audio inherited video plan: %s", b)
	}
}
