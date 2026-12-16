package services

import (
	"bytes"
	"testing"
	"testing/synctest"
	"time"

	"go-vod/internal/config"
)

type metadataInput struct{ *bytes.Reader }

func (r *metadataInput) Close() error     { return nil }
func (r *metadataInput) Identity() string { return "movie" }

func TestMetadataYearAndLRU(t *testing.T) {
	data := fixtureMP4(t, 1, 0x31)
	synctest.Test(t, func(t *testing.T) {
		c := config.Defaults()
		c.MetadataCacheTTLSeconds = 31536000
		budget := int64(4000)
		c.MetadataCacheBytes = &budget
		e, err := New(c)
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		read := func(k string) {
			_, err := e.sourceMetadata(t.Context(), &metadataInput{bytes.NewReader(data)}, k, true)
			if err != nil {
				t.Fatal(err)
			}
		}
		read("first")
		read("second")
		time.Sleep(364 * 24 * time.Hour)
		read("first")
		read("third")
		if _, ok := e.Metadata.Get("second"); ok {
			t.Fatal("old metadata not evicted")
		}
		if st := e.Metadata.Stats(); st.FetchHit != 1 || st.Entries != 2 || st.Evicted != 1 {
			t.Fatal(st)
		}
		time.Sleep(2 * 24 * time.Hour)
		read("first")
		if e.Metadata.Stats().FetchHit != 2 {
			t.Fatal("TTL not refreshed on access")
		}
		time.Sleep(365 * 24 * time.Hour)
		read("first")
		if e.Metadata.Stats().StoreOK != 4 {
			t.Fatal("metadata not reloaded at expiry")
		}
	})
}
func TestSourceMetadataOwnership(t *testing.T) {
	data := fixtureMP4(t, 1, 0x31)
	for _, tc := range []struct {
		name      string
		budget    int64
		versioned bool
	}{
		{"cached", 16 << 10, true},
		{"oversize", 1024, true},
		{"disabled", 0, true},
		{"unversioned", 16 << 10, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := engineFor(t, t.TempDir(), func(c *config.Config) { c.MetadataCacheBytes = &tc.budget })
			var previous *int64
			for i := 0; i < 3; i++ {
				reader := &metadataInput{bytes.NewReader(data)}
				m, err := e.sourceMetadata(t.Context(), reader, reader.Identity(), tc.versioned)
				if err != nil {
					t.Fatal(err)
				}
				tr := m.Tracks[0]
				if tr.Reader != reader || tr.Samples[0].Reader != nil {
					t.Fatal("wrong source reader")
				}
				if tr.Samples[0].DTS != 0 || &tr.Samples[0].DTS == previous {
					t.Fatal("shared mutable sample index")
				}
				if _, err := tr.ReadSample(tr.Samples[0]); err != nil {
					t.Fatal(err)
				}
				previous = &tr.Samples[0].DTS
				*previous = 123
				tr.Reader = nil
			}
			s := e.Metadata.Stats()
			if tc.name == "cached" {
				if s.StoreOK != 1 || s.FetchHit != 2 || s.Entries != 1 {
					t.Fatalf("cache was not reused: %+v", s)
				}
				cached, ok := e.Metadata.Get("movie")
				if !ok || cached.Tracks[0].Reader != nil || cached.Tracks[0].Samples[0].DTS != 0 {
					t.Fatal("cache retains request-specific state")
				}
			} else if s.Entries != 0 || s.FetchHit != 0 || (tc.versioned && s.StoreErr != 3) || (!tc.versioned && (s.StoreErr != 0 || s.FetchMiss != 0)) {
				t.Fatalf("unexpected metadata reuse: %+v", s)
			}
		})
	}
}
