package drm

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"testing"

	"go-vod/internal/media"
)

type nalReadCounter struct {
	*bytes.Reader
	reads int
}

func (r *nalReadCounter) ReadAt(b []byte, off int64) (int, error) {
	r.reads++
	return r.Reader.ReadAt(b, off)
}

func nalMovie(width int, data []byte) (*media.Movie, *nalReadCounter) {
	r := &nalReadCounter{Reader: bytes.NewReader(data)}
	conf := hx("0000000f617663430142001effe000")
	conf[12] = 0xfc | byte(width-1)
	t := &media.Track{Type: "video", Codec: "avc1", CodecConfig: conf, Timescale: 1000, Reader: r,
		Samples: []media.Sample{{Size: uint32(len(data)), Duration: 40, Keyframe: true}}}
	return &media.Movie{Timescale: 1000, Duration: 40, Tracks: []*media.Track{t}}, r
}

func nalInfo() Info {
	return Info{Key: hx("000102030405060708090a0b0c0d0e0f"), KeyID: make([]byte, 16)}
}

func TestSingleNALCENC(t *testing.T) {
	info := nalInfo()
	seg := media.Segment{Index: 2, EndMS: 40}
	for _, width := range []int{1, 2, 3, 4} {
		t.Run(fmt.Sprintf("width%d", width), func(t *testing.T) {
			nalu := append([]byte{0x65}, bytes.Repeat([]byte{0x91}, 73)...)
			size := binary.BigEndian.AppendUint32(nil, uint32(len(nalu)))
			data := append(size[4-width:], nalu...)
			m, counter := nalMovie(width, data)
			if width == 2 {
				m.Tracks[0].Codec = "avc3"
			}
			view, err := EncryptSegmentWithNALThreshold(context.Background(), m, seg, info, "cenc", 2)
			if err != nil {
				t.Fatal(err)
			}
			if counter.reads != 0 {
				t.Fatal("pre-read an AVC payload")
			}
			track := view.Tracks[0]
			sample := track.Samples[0]
			want := media.Subsample{Clear: uint16(width + 1), Encrypted: uint32(len(nalu) - 1)}
			if subs := sample.Encryption.Subsamples; len(subs) != 1 || subs[0] != want {
				t.Fatalf("unexpected subsamples: %+v", subs)
			}
			ciphertext, err := track.ReadSample(sample)
			if err != nil || counter.reads != 1 {
				t.Fatalf("payload reads %d: %v", counter.reads, err)
			}
			if !bytes.Equal(ciphertext[:want.Clear], data[:want.Clear]) || bytes.Equal(ciphertext, data) {
				t.Fatal("unexpected clear prefix or payload")
			}
			clear, err := TransformSample(ciphertext, track.Encryption, sample.Encryption, info.Key, false)
			if err != nil || !bytes.Equal(clear, data) {
				t.Fatalf("CENC round trip: %v", err)
			}
			if m.Tracks[0].Encryption != nil || m.Tracks[0].Samples[0].Encryption != nil {
				t.Fatal("source metadata was mutated")
			}
		})
	}
}

func TestSingleNALRejectsInvalidPayloadOnRead(t *testing.T) {
	seg := media.Segment{Index: 3, EndMS: 40}
	for name, data := range map[string][]byte{
		"two slices":       hx("000000026511000000024122"),
		"length too large": hx("000000046511"),
		"zero length":      hx("000000006511"),
		"non-slice":        hx("000000020611"),
		"forbidden bit":    hx("00000002e511"),
	} {
		t.Run(name, func(t *testing.T) {
			m, counter := nalMovie(4, data)
			view, err := EncryptSegmentWithNALThreshold(context.Background(), m, seg, nalInfo(), "cenc", 1)
			if err != nil || counter.reads != 0 {
				t.Fatalf("header preparation read payload or failed: %v", err)
			}
			sample := view.Tracks[0].Samples[0]
			if n, err := sample.Reader.ReadAt(make([]byte, 1), 1); err == nil || n != 0 {
				t.Fatalf("invalid sample disclosed %d bytes, err %v", n, err)
			}
		})
	}
	m, _ := nalMovie(4, hx("000000026511"))
	m.Tracks[0].Samples[0].Payload = &media.SamplePayload{Data: []byte{1}}
	view, err := EncryptSegmentWithNALThreshold(context.Background(), m, seg, nalInfo(), "cenc", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := view.Tracks[0].ReadSample(view.Tracks[0].Samples[0]); err == nil {
		t.Fatal("accepted mismatched sample metadata")
	}
}

func TestSingleNALBounds(t *testing.T) {
	seg := media.Segment{Index: 1, EndMS: 40}
	for _, size := range []uint32{1, 2, 257} {
		m, counter := nalMovie(1, nil)
		m.Tracks[0].Samples[0].Size = size
		if _, err := EncryptSegmentWithNALThreshold(context.Background(), m, seg, nalInfo(), "cenc", 1); err == nil || counter.reads != 0 {
			t.Fatalf("did not reject impossible size %d before reading", size)
		}
	}
	m, _ := nalMovie(4, nil)
	view, err := EncryptSegmentWithNALThreshold(context.Background(), m, seg, nalInfo(), "cenc", 1)
	if err != nil || len(view.Tracks[0].Samples[0].Encryption.Subsamples) != 0 {
		t.Fatalf("empty sample: %v", err)
	}
	if _, err := EncryptSegmentWithNALThreshold(context.Background(), m, seg, nalInfo(), "cenc", -1); err == nil {
		t.Fatal("negative threshold accepted")
	}
}

func TestSingleNALThresholdScope(t *testing.T) {
	seg := media.Segment{Index: 1, EndMS: 40}
	for _, tc := range []struct {
		scheme, codec string
		threshold     int
	}{
		{"cenc", "avc1", 0},
		{"cenc", "avc1", 2},
		{"cbcs", "avc1", 1},
		{"cenc", "hvc1", 1},
	} {
		t.Run(fmt.Sprintf("%s_%s_threshold%d", tc.scheme, tc.codec, tc.threshold), func(t *testing.T) {
			// Two non-VCL units need full inspection and no protected bytes.
			m, counter := nalMovie(4, hx("000000020611000000020922"))
			if tc.codec == "hvc1" {
				m, counter = nalMovie(4, hx("000000024001000000024201"))
				conf := make([]byte, 31)
				conf[29] = 3
				m.Tracks[0].CodecConfig = conf
				m.Tracks[0].Codec = tc.codec
			}
			view, err := EncryptSegmentWithNALThreshold(context.Background(), m, seg, nalInfo(), tc.scheme, tc.threshold)
			if err != nil {
				t.Fatal(err)
			}
			subs := view.Tracks[0].Samples[0].Encryption.Subsamples
			if counter.reads != 1 || len(subs) != 2 || subs[0].Encrypted != 0 || subs[1].Encrypted != 0 {
				t.Fatalf("unexpected NAL handling, reads=%d subs=%v", counter.reads, subs)
			}
		})
	}
}
