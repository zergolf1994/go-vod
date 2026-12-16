package media

import (
	"bytes"
	"testing"
)

type countedMovieReader struct {
	*bytes.Reader
	after int64
	reads int
}

func (r *countedMovieReader) ReadAt(p []byte, off int64) (int, error) {
	if off == r.after {
		r.reads++
	}
	return r.Reader.ReadAt(p, off)
}
func TestMoovReadsNextHeader(t *testing.T) {
	data := indexedFixture()
	rd := &countedMovieReader{Reader: bytes.NewReader(append(data, testBox("free")...)), after: int64(len(data))}
	if _, err := Parse(rd, rd.Size(), ParseOptions{}); err != nil {
		t.Fatal(err)
	}
	if rd.reads != 0 {
		t.Fatal("unnecessary round trip for box after moov")
	}
}
