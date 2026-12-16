package mapping

import (
	"reflect"
	"testing"
)

func TestEncodeDynamicMapping(t *testing.T) {
	for _, value := range []string{"none", "id1-2-1000-ads/a.mp4-2000-ads/b.mp4-4000-id2-1-0-c.mp4-900"} {
		input, err := DecodeDynamicMapping(value)
		if err != nil {
			t.Fatal(err)
		}
		got, err := EncodeDynamicMapping(input)
		if err != nil || got != value {
			t.Fatalf("got %q, err=%v", got, err)
		}
		again, err := DecodeDynamicMapping(got)
		if err != nil || !reflect.DeepEqual(input, again) {
			t.Fatalf("roundtrip failed: %v", err)
		}
	}
	clip := Clip{Type: "concat", Paths: []string{"a.mp4"}, BasePath: "ads/", Durations: []int64{1200}}
	if got, err := EncodeDynamicMapping(map[string]Clip{"spot": clip}); err != nil || got != "spot-1-0-ads/a.mp4-1200" {
		t.Fatal(got, err)
	}
	for _, uri := range []string{"", "a-b", "token?sig=secret", "http://user:pass@host/path", "bad\npath"} {
		clip.Paths[0] = uri
		clip.BasePath = ""
		if _, err := EncodeDynamicMapping(map[string]Clip{"spot": clip}); err == nil {
			t.Errorf("accepted %q", uri)
		}
	}
	clip.Paths[0] = "a"
	if _, err := EncodeDynamicMapping(map[string]Clip{"spot-2": clip}); err == nil {
		t.Error("accepted ambiguous ID")
	}
	clip.Offset = 4294967295
	if _, err := EncodeDynamicMapping(map[string]Clip{"spot": clip}); err == nil {
		t.Error("offset overflow accepted")
	}
}
