package drm

import (
	"errors"
	"fmt"
	"github.com/Eyevinn/mp4ff/avc"
	"github.com/Eyevinn/mp4ff/hevc"
	"go-vod/internal/media"
)

type nalSubsampler struct {
	width      int
	hevc, cbcs bool
	avcSPS     map[uint32]*avc.SPS
	avcPPS     map[uint32]*avc.PPS
	hevcSPS    map[uint32]*hevc.SPS
	hevcPPS    map[uint32]*hevc.PPS
}

func newNALSubsampler(t *media.Track, scheme string) (*nalSubsampler, error) {
	p := &nalSubsampler{width: 4, hevc: t.Codec == "hvc1" || t.Codec == "hev1", cbcs: scheme == "cbcs"}
	if !p.hevc && t.Codec != "avc1" && t.Codec != "avc3" {
		if p.cbcs {
			return nil, errors.New("CBCS video requires AVC or HEVC")
		}
		return nil, nil
	}
	if len(t.CodecConfig) < 8 {
		return nil, errors.New("missing NAL decoder configuration")
	}
	conf := append([]byte(nil), t.CodecConfig[8:]...)
	if p.hevc {
		if len(conf) < 23 {
			return nil, errors.New("truncated HEVC decoder configuration")
		}
		p.width = int(conf[21]&3) + 1
		if !p.cbcs {
			return p, nil
		}
		conf[21] |= 3 // decoder parses parameter sets only; lengths use original width.
		cfg, err := hevc.DecodeHEVCDecConfRec(conf)
		if err != nil {
			return nil, err
		}
		p.hevcSPS = map[uint32]*hevc.SPS{}
		p.hevcPPS = map[uint32]*hevc.PPS{}
		for _, nal := range cfg.GetNalusForType(hevc.NALU_SPS) {
			sps, err := hevc.ParseSPSNALUnit(nal)
			if err != nil {
				return nil, err
			}
			p.hevcSPS[uint32(sps.SpsID)] = sps
		}
		for _, nal := range cfg.GetNalusForType(hevc.NALU_PPS) {
			pps, err := hevc.ParsePPSNALUnit(nal, p.hevcSPS)
			if err != nil {
				return nil, err
			}
			p.hevcPPS[pps.PicParameterSetID] = pps
		}
	} else {
		if len(conf) < 7 {
			return nil, errors.New("truncated AVC decoder configuration")
		}
		p.width = int(conf[4]&3) + 1
		if !p.cbcs {
			return p, nil
		}
		conf[4] |= 3
		cfg, err := avc.DecodeAVCDecConfRec(conf)
		if err != nil {
			return nil, err
		}
		p.avcSPS = map[uint32]*avc.SPS{}
		p.avcPPS = map[uint32]*avc.PPS{}
		for _, nal := range cfg.SPSnalus {
			sps, err := avc.ParseSPSNALUnit(nal, false)
			if err != nil {
				return nil, err
			}
			p.avcSPS[sps.ParameterID] = sps
		}
		for _, nal := range cfg.PPSnalus {
			pps, err := avc.ParsePPSNALUnit(nal, p.avcSPS)
			if err != nil {
				return nil, err
			}
			p.avcPPS[pps.PicParameterSetID] = pps
		}
	}
	return p, nil
}
func (p *nalSubsampler) ranges(data []byte) ([]media.Subsample, error) {
	var out []media.Subsample
	for pos := 0; pos < len(data); {
		if len(data)-pos < p.width {
			return nil, errors.New("truncated NAL length")
		}
		n := uint32(0)
		for _, b := range data[pos : pos+p.width] {
			n = n<<8 | uint32(b)
		}
		if n == 0 || uint64(n) > uint64(len(data)-pos-p.width) {
			return nil, errors.New("invalid NAL size")
		}
		nal := data[pos+p.width : pos+p.width+int(n)]
		typ := nal[0] & 31
		vcl := typ >= 1 && typ <= 5
		if p.hevc {
			typ = (nal[0] >> 1) & 63
			vcl = typ < 32
		}
		clear, protected := len(nal)+p.width, 0
		if vcl {
			if p.cbcs && !p.hevc && typ != 1 && typ != 5 {
				return nil, errors.New("CBCS does not support AVC data-partition slices")
			}
			header := 1
			if p.cbcs {
				var err error
				if p.hevc {
					var sh *hevc.SliceHeader
					sh, err = hevc.ParseSliceHeader(nal, p.hevcSPS, p.hevcPPS)
					if sh != nil {
						header = int(sh.Size)
					}
				} else {
					header, err = avc.SliceHeaderSize(nal, p.avcSPS, p.avcPPS)
				}
				if err != nil {
					return nil, fmt.Errorf("CBCS slice header: %w", err)
				}
			}
			if header < 1 || header > len(nal) {
				return nil, errors.New("invalid slice header length")
			}
			if !p.cbcs || len(nal)-header >= 16 {
				clear = header + p.width
				protected = len(nal) - header
			}
		}
		for clear > 65535 {
			out = append(out, media.Subsample{Clear: 65535})
			clear -= 65535
		}
		out = append(out, media.Subsample{Clear: uint16(clear), Encrypted: uint32(protected)})
		if len(out) > 65535 {
			return nil, errors.New("too many NAL subsamples")
		}
		pos += p.width + int(n)
	}
	return out, nil
}
