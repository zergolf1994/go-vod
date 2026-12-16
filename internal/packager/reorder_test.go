package packager

import (
	"bytes"
	"encoding/hex"
	"github.com/Eyevinn/mp4ff/avc"
	"testing"
)

func TestSignalImplicitAVCReordering(t *testing.T) {
	nal, _ := hex.DecodeString("2764001fac5650781ae9a808080810")
	b := avcSeekSPS(nal)
	s, err := avc.ParseSPSNALUnit(b, true)
	if err != nil || s.VUI == nil || !s.VUI.BitstreamRestrictionFlag || s.VUI.MaxNumReorderFrames != 11 || s.VUI.MaxDecFrameBuffering != 11 || s.Width != 480 || s.Height != 848 || s.NumRefFrames != 4 {
		t.Fatalf("SPS %+v (%v), %x", s, err, b)
	}
	if !bytes.Equal(b, avcSeekSPS(b)) {
		t.Fatal("explicit restriction rewritten")
	}
	for _, bad := range [][]byte{nil, {0x67}, nal[:len(nal)-2], append(bytes.Clone(nal), 0), append(bytes.Clone(nal), 0, 0x80)} {
		if !bytes.Equal(avcSeekSPS(bad), bad) {
			t.Fatal("invalid SPS modified")
		}
	}
}
