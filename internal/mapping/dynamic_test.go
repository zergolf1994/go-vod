package mapping

import "testing"

func TestDecodeDynamicMapping(t *testing.T) {
	m, err := DecodeDynamicMapping("ad-2-1200-/a.mp4-800-/b.mp4-400-main-1-0-https://cdn.test/c.mp4-5000")
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 2 || m["ad"].Type != "concat" || m["ad"].Offset != 1200 || len(m["ad"].Paths) != 2 || m["ad"].Paths[1] != "/b.mp4" || m["ad"].Durations[0] != 800 || len(m["ad"].ClipIDs) != 0 || m["main"].Durations[0] != 5000 {
		t.Fatalf("decoded: %+v", m)
	}
	for _, input := range []string{"none", "", "x-1-0-file.mp4-10-"} {
		if _, err := DecodeDynamicMapping(input); err != nil {
			t.Errorf("%q: %v", input, err)
		}
	}
}

func TestDecodeDynamicMappingRejectsMalformed(t *testing.T) {
	for _, input := range []string{"-", "id", "id-0-0-a-1", "id-129-0-a-1", "id-1-0", "id-2-0-a-1", "id-1--1-a-1", "id-1-+1-a-1", "id-1-4294967296-a-1", "id-1-4294967295-a-1", "id-1-0-a-0", "id-1-0-a-1junk", "id-1-0-a-1-id-1-0-b-1", "id-1-0-a-1--", "id-1-0-\x00-1"} {
		if _, err := DecodeDynamicMapping(input); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
}

func FuzzDecodeDynamicMapping(f *testing.F) {
	f.Add("ad-2-1200-/a.mp4-800-/b.mp4-400")
	f.Add("none")
	f.Fuzz(func(t *testing.T, value string) { _, _ = DecodeDynamicMapping(value) })
}
