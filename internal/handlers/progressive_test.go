package handlers

import (
	"bytes"
	"io"
	"net/http"
	"testing"

	"go-vod/internal/config"
)

func TestProgressiveRangeBeyondResponseBufferLimit(t *testing.T) {
	c := config.Defaults()
	c.MediaRoot = fixture(t)
	c.MaxResponseBytes = 64
	s := serverFor(t, c)
	all, _ := get(t, s, "/mp4/av.mp4")
	if len(all) < 1024 {
		t.Fatal("fixture too small")
	}
	for _, tc := range []struct {
		method, interval string
		status           int
		expected         []byte
	}{
		{"GET", "bytes=500-999", 206, all[500:1000]},
		{"GET", "bytes=-20", 206, all[len(all)-20:]},
		{"HEAD", "", 200, nil},
		{"GET", "bytes=9999999999-", 416, nil},
	} {
		r, err := http.NewRequest(tc.method, s.URL+"/mp4/av.mp4", nil)
		if err != nil {
			t.Fatal(err)
		}
		if tc.interval != "" {
			r.Header.Set("Range", tc.interval)
		}
		res, err := s.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != tc.status {
			t.Fatalf("%s %s: status%d", tc.method, tc.interval, res.StatusCode)
		}
		if tc.status != 416 && !bytes.Equal(body, tc.expected) {
			t.Fatalf("%s %s: range payload mismatch", tc.method, tc.interval)
		}
	}
}
