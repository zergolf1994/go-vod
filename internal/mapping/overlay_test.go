package mapping

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestOverlayMatchesCObjectArrayRules(t *testing.T) {
	a := []byte(`{"sequences":[{"label":"old","clips":[{"type":"source","path":"one"},{"type":"source","path":"two"}]},{"id":"keep"}],"durations":[1000,2000],"timeOffset":9007199254740993}`)
	b := []byte(`{"sequences":[{"label":"new","clips":[{"path":"changed"}]}],"durations":[4000],"cache":false}`)
	want := []byte(`{"sequences":[{"label":"new","clips":[{"type":"source","path":"changed"},{"type":"source","path":"two"}]},{"id":"keep"}],"durations":[4000],"timeOffset":9007199254740993,"cache":false}`)
	got, err := Overlay(a, b)
	if err != nil {
		t.Fatal(err)
	}
	var x, y map[string]json.RawMessage
	_ = json.Unmarshal(got, &x)
	_ = json.Unmarshal(want, &y)
	// Compact both through a token-preserving decoder to ignore object ordering.
	decode := func(data []byte) any {
		var value any
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if e := dec.Decode(&value); e != nil {
			t.Fatal(e)
		}
		return value
	}
	if !reflect.DeepEqual(decode(got), decode(want)) {
		t.Fatalf("overlay %s", got)
	}
}
