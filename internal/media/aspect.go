package media

import (
	"github.com/Eyevinn/mp4ff/avc"
	"github.com/Eyevinn/mp4ff/hevc"
)

// The decoded bitstream SAR takes precedence. A container pasp is retained as
// fallback when the bitstream does not signal an aspect ratio.
func readBitstreamAspect(t *Track) {
	if len(t.CodecConfig) < 8 {
		return
	}
	conf := append([]byte(nil), t.CodecConfig[8:]...)
	switch t.Codec {
	case "avc1", "avc3":
		if len(conf) < 7 {
			return
		}
		conf[4] |= 3
		cfg, err := avc.DecodeAVCDecConfRec(conf)
		if err != nil {
			return
		}
		for _, nal := range cfg.SPSnalus {
			sps, err := avc.ParseSPSNALUnit(nal, false)
			if err == nil && sps.VUI != nil && sps.VUI.SampleAspectRatioWidth > 0 && sps.VUI.SampleAspectRatioHeight > 0 {
				t.PixelAspectRatioNum, t.PixelAspectRatioDen = uint32(sps.VUI.SampleAspectRatioWidth), uint32(sps.VUI.SampleAspectRatioHeight)
				return
			}
		}
	case "hvc1", "hev1":
		if len(conf) < 23 {
			return
		}
		conf[21] |= 3
		cfg, err := hevc.DecodeHEVCDecConfRec(conf)
		if err != nil {
			return
		}
		for _, nal := range cfg.GetNalusForType(hevc.NALU_SPS) {
			sps, err := hevc.ParseSPSNALUnit(nal)
			if err == nil && sps.VUI != nil && sps.VUI.SampleAspectRatioWidth > 0 && sps.VUI.SampleAspectRatioHeight > 0 {
				t.PixelAspectRatioNum, t.PixelAspectRatioDen = uint32(sps.VUI.SampleAspectRatioWidth), uint32(sps.VUI.SampleAspectRatioHeight)
				return
			}
		}
	}
}
