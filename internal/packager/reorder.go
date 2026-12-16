package packager

import (
	"bytes"
	"github.com/Eyevinn/mp4ff/avc"
	mpbits "github.com/Eyevinn/mp4ff/bits"
	"math/bits"
)

// Some decoders learn the reorder window only after discarding a leading
// picture on a fresh TS seek. Signal the implicit AVC Annex A / E.2.1 DPB
// bound explicitly. Only modify the terminal VUI flag in a fully parsed
// progressive 4:2:0 SPS, never a slice or an existing restriction.
func avcSeekSPS(nal []byte) []byte {
	if len(nal) < 5 || len(nal) > 4096 || nal[0]&31 != 7 || nal[len(nal)-1] == 0 {
		return nal
	}
	s, err := avc.ParseSPSNALUnit(nal, true)
	if err != nil || s.VUI == nil || s.VUI.BitstreamRestrictionFlag || !s.FrameMbsOnlyFlag ||
		(s.Profile != 100 && s.Profile != 77) || s.ChromaFormatIDC != 1 || s.PicOrderCntType != 0 ||
		s.ProfileCompatibility&0x10 != 0 || s.Width == 0 || s.Height == 0 || s.Width > 16384 || s.Height > 16384 {
		return nal
	}
	// MaxDpbMbs from H.264 table A-1 for Main and High profile levels.
	maxMB := map[uint32]uint{10: 396, 11: 900, 12: 2376, 13: 2376, 20: 2376, 21: 4752, 22: 8100, 30: 8100, 31: 18000, 32: 20480, 40: 32768, 41: 32768, 42: 34816, 50: 110400, 51: 184320, 52: 184320}[s.Level]
	width := s.Width + 2*(s.FrameCropLeftOffset+s.FrameCropRightOffset)
	height := s.Height + 2*(s.FrameCropTopOffset+s.FrameCropBottomOffset)
	if width%16 != 0 || height%16 != 0 || width == 0 || height == 0 || width > 16384 || height > 16384 {
		return nal
	}
	depth := min(uint(16), maxMB/(width/16*(height/16)))
	if depth < 2 || depth < s.NumRefFrames {
		return nal
	}
	// Strip emulation prevention before locating rbsp_stop_one_bit.
	raw := make([]byte, 0, len(nal))
	zeros := 0
	for i, b := range nal {
		if zeros == 2 && b == 3 {
			if i+1 >= len(nal) || nal[i+1] > 3 {
				return nal
			}
			zeros = 0
			continue
		}
		raw = append(raw, b)
		if b == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	flag := len(raw)*8 - 2 - bits.TrailingZeros8(raw[len(raw)-1])
	if flag <= 0 || raw[flag/8]&(0x80>>uint(flag%8)) != 0 {
		return nal
	}
	var buf bytes.Buffer
	w := mpbits.NewEBSPWriter(&buf)
	for _, b := range raw[:flag/8] {
		w.Write(uint(b), 8)
	}
	if n := flag % 8; n != 0 {
		w.Write(uint(raw[flag/8])>>(8-n), n)
	}
	w.Write(3, 2) // restriction present, motion vectors over picture boundaries
	for _, v := range []uint{2, 1, 16, 16, depth, depth} {
		w.WriteExpGolomb(v)
	}
	w.WriteRbspTrailingBits()
	if w.AccError() != nil {
		return nal
	}
	// Reject ambiguous trailing bytes or extensions instead of guessing.
	out, err := avc.ParseSPSNALUnit(buf.Bytes(), true)
	if err != nil || out.VUI == nil || !out.VUI.BitstreamRestrictionFlag || out.VUI.MaxNumReorderFrames != depth || out.VUI.MaxDecFrameBuffering != depth {
		return nal
	}
	return buf.Bytes()
}
