package drm

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"go-vod/internal/media"
	"io"
)

// EncryptWebMSegment uses the WebM signal-byte layout's eight-byte sample IV.
// AES-CTR expands that IV as high64|zero64, as required by the WebM binding.
func EncryptWebMSegment(ctx context.Context, m *media.Movie, seg media.Segment, info Info) (*media.Movie, error) {
	if m == nil || len(info.Key) != 16 || len(info.KeyID) != 16 {
		return nil, errors.New("invalid WebM encryption parameters")
	}
	var seed [8]byte
	if _, err := io.ReadFull(rand.Reader, seed[:]); err != nil {
		return nil, err
	}
	value := binary.BigEndian.Uint64(seed[:])
	out := &media.Movie{Timescale: m.Timescale, Duration: m.Duration}
	for _, t := range m.Tracks {
		if t.Encryption != nil {
			return nil, errors.New("source is already encrypted")
		}
		nt := *t
		nt.Samples = append([]media.Sample(nil), media.SamplesInSegment(t, seg)...)
		nt.Encryption = &media.Encryption{Scheme: "cenc", KeyID: append([]byte(nil), info.KeyID...), IVSize: 8}
		for i, s := range nt.Samples {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			iv := make([]byte, 8)
			binary.BigEndian.PutUint64(iv, value)
			value++
			aux := &media.SampleEncryption{IV: iv}
			nt.Samples[i].Reader = &sampleReader{track: t, sample: s, description: nt.Encryption, aux: aux, key: append([]byte(nil), info.Key...), encrypt: true}
			nt.Samples[i].Offset = 0
			nt.Samples[i].Payload = nil
			nt.Samples[i].Encryption = aux
		}
		out.Tracks = append(out.Tracks, &nt)
	}
	return out, nil
}
