// Package drm implements media encryption independently of HTTP and NGINX.
package drm

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go-vod/internal/media"
	"io"
	"strings"
)

type PSSH struct {
	UUID string `json:"uuid"`
	Data []byte `json:"data"`
}
type Info struct {
	KeyID []byte `json:"key_id"`
	Key   []byte `json:"key"`
	IV    []byte `json:"iv,omitempty"`
	PSSH  []PSSH `json:"pssh,omitempty"`
}

func ParseInfo(data []byte) ([]Info, error) { return Parse(data) }

// DeriveKey preserves nginx-vod's legacy MD5 of the resolved secret expression.
// When no secret is configured, pass the mapped URI as seed.
func DeriveKey(seed string) []byte { sum := md5.Sum([]byte(seed)); return sum[:] }
func DeriveFMP4IV(seed string) []byte {
	salt := []byte{0xa7, 0xc6, 0x17, 0xab, 0x52, 0x2c, 0x40, 0x3c, 0xf6, 0x8a}
	sum := md5.Sum(append(salt, []byte(seed)...))
	return sum[:]
}

// Parse accepts the legacy DRM-service array response or a single key object.
func Parse(data []byte) ([]Info, error) {
	if len(data) > 1<<20 {
		return nil, errors.New("DRM response exceeds 1 MiB")
	}
	var out []Info
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil, errors.New("empty DRM response")
	}
	var err error
	if data[0] == '[' {
		err = json.Unmarshal(data, &out)
	} else {
		var one Info
		err = json.Unmarshal(data, &one)
		out = []Info{one}
	}
	if err != nil {
		return nil, fmt.Errorf("DRM response: %w", err)
	}
	if len(out) == 0 || len(out) > 256 {
		return nil, errors.New("invalid DRM key count")
	}
	for _, v := range out {
		if len(v.Key) != 16 || len(v.KeyID) != 16 {
			return nil, errors.New("DRM key and key_id must decode to 16 bytes")
		}
		if len(v.IV) != 0 && len(v.IV) != 16 {
			return nil, errors.New("DRM IV must decode to 16 bytes")
		}
		for _, pssh := range v.PSSH {
			if _, e := UUID(pssh.UUID); e != nil {
				return nil, e
			}
		}
	}
	return out, nil
}

func UUID(s string) ([]byte, error) {
	s = strings.ReplaceAll(s, "-", "")
	b, e := hex.DecodeString(s)
	if e != nil || len(b) != 16 {
		return nil, errors.New("invalid DRM system UUID")
	}
	return b, nil
}
func DecodeKey(s string) ([]byte, error) {
	var b []byte
	var e error
	if len(s) == 32 || len(s) == 48 || len(s) == 64 {
		b, e = hex.DecodeString(s)
	} else {
		b, e = base64.StdEncoding.DecodeString(s)
	}
	if e != nil || (len(b) != 16 && len(b) != 24 && len(b) != 32) {
		return nil, errors.New("invalid AES key")
	}
	return b, nil
}

func SequenceIV(sequence uint64) []byte {
	b := make([]byte, 16)
	binary.BigEndian.PutUint64(b[8:], sequence)
	return b
}

// AES128Encrypt applies PKCS#7 padding as required for whole HLS segments.
func AES128Encrypt(data, key, iv []byte) ([]byte, error) {
	if len(key) != 16 {
		return nil, errors.New("HLS AES-128 key must be 16 bytes")
	}
	if len(iv) != 16 {
		return nil, errors.New("AES-CBC IV must be 16 bytes")
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	pad := 16 - len(data)%16
	out := make([]byte, len(data)+pad)
	copy(out, data)
	for i := len(data); i < len(out); i++ {
		out[i] = byte(pad)
	}
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, out)
	return out, nil
}
func AES128Decrypt(data, key, iv []byte) ([]byte, error) {
	if len(key) != 16 || len(iv) != 16 || len(data) == 0 || len(data)%16 != 0 {
		return nil, errors.New("invalid AES-128 ciphertext/key/IV length")
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	out := append([]byte(nil), data...)
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, out)
	pad := int(out[len(out)-1])
	valid := subtle.ConstantTimeLessOrEq(1, pad) & subtle.ConstantTimeLessOrEq(pad, 16)
	for i := 0; i < 16; i++ {
		check := subtle.ConstantTimeLessOrEq(i+1, pad)
		eq := subtle.ConstantTimeByteEq(out[len(out)-1-i], byte(pad))
		valid &= (1 - check) | eq
	}
	if valid != 1 {
		return nil, errors.New("invalid AES-CBC padding")
	}
	return out[:len(out)-pad], nil
}

// TransformSample applies CENC/cens CTR or CBCS/cbc1 CBC to the encrypted parts
// of a sample. Clear prefixes and incomplete CBC blocks remain untouched.
func TransformSample(data []byte, track *media.Encryption, sample *media.SampleEncryption, key []byte, encrypt bool) ([]byte, error) {
	if track == nil {
		return nil, errors.New("missing encryption description")
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	iv := track.ConstantIV
	if sample != nil && len(sample.IV) > 0 {
		iv = sample.IV
	}
	if len(iv) != 8 && len(iv) != 16 {
		return nil, errors.New("common encryption IV must be 8 or 16 bytes")
	}
	counter := make([]byte, 16)
	copy(counter, iv)
	out := append([]byte(nil), data...)
	parts := []media.Subsample{{Encrypted: uint32(len(data))}}
	if sample != nil && len(sample.Subsamples) > 0 {
		parts = sample.Subsamples
	}
	var stream cipher.Stream
	isCTR := track.Scheme == "cenc" || track.Scheme == "cens"
	if isCTR {
		stream = cipher.NewCTR(block, counter)
	} else if track.Scheme != "cbcs" && track.Scheme != "cbc1" {
		return nil, fmt.Errorf("unsupported encryption scheme %q", track.Scheme)
	}
	pos := 0
	for _, part := range parts {
		if uint64(pos)+uint64(part.Clear)+uint64(part.Encrypted) > uint64(len(out)) {
			return nil, errors.New("encryption subsample exceeds sample")
		}
		pos += int(part.Clear)
		end := pos + int(part.Encrypted)
		buf := out[pos:end]
		if isCTR {
			if track.Scheme == "cenc" || track.CryptBlocks == 0 && track.SkipBlocks == 0 {
				stream.XORKeyStream(buf, buf)
			} else {
				patternCTR(stream, buf, int(track.CryptBlocks), int(track.SkipBlocks))
			}
		} else {
			crypt := int(track.CryptBlocks)
			skip := int(track.SkipBlocks)
			if track.Scheme == "cbc1" || crypt == 0 && skip == 0 {
				crypt = len(buf) / 16
				skip = 0
			}
			if crypt == 0 && skip > 0 {
				return nil, errors.New("invalid CBC encryption pattern")
			}
			chain := append([]byte(nil), counter...)
			for off := 0; off+16 <= len(buf); {
				for j := 0; j < crypt && off+16 <= len(buf); j++ {
					chunk := buf[off : off+16]
					if encrypt {
						for k := range chunk {
							chunk[k] ^= chain[k]
						}
						block.Encrypt(chunk, chunk)
						copy(chain, chunk)
					} else {
						saved := append([]byte(nil), chunk...)
						block.Decrypt(chunk, chunk)
						for k := range chunk {
							chunk[k] ^= chain[k]
						}
						copy(chain, saved)
					}
					off += 16
				}
				if skip == 0 && crypt == 0 {
					break
				}
				off += skip * 16
			}
		}
		pos = end
	}
	return out, nil
}

func patternCTR(stream cipher.Stream, b []byte, crypt, skip int) {
	if crypt <= 0 {
		return
	}
	for off := 0; off < len(b); {
		n := crypt * 16
		if n > len(b)-off {
			n = len(b) - off
		}
		stream.XORKeyStream(b[off:off+n], b[off:off+n])
		off += n + skip*16
	}
}

// SampleAESAudio encrypts complete blocks after the first 16 audio bytes.
// AAC callers pass raw AAC payload (without its ADTS header).
func SampleAESAudio(data, key, iv []byte, encrypt bool) ([]byte, error) {
	if len(iv) != 16 || len(key) != 16 {
		return nil, errors.New("SAMPLE-AES requires 16-byte key and IV")
	}
	out := append([]byte(nil), data...)
	if len(out) < 32 {
		return out, nil
	}
	end := len(out) / 16 * 16
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	if encrypt {
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(out[16:end], out[16:end])
	} else {
		cipher.NewCBCDecrypter(block, iv).CryptBlocks(out[16:end], out[16:end])
	}
	return out, nil
}

// SampleAESEAC3 preserves the first 16 bytes and incomplete trailing block of
// each E-AC-3 syncframe, while carrying CBC chaining across dependent syncframes
// inside one MP4 sample. The IV resets only at the next MP4 sample.
func SampleAESEAC3(data, key, iv []byte, encrypt bool) ([]byte, error) {
	if len(key) != 16 || len(iv) != 16 {
		return nil, errors.New("SAMPLE-AES requires 16-byte key and IV")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	var mode cipher.BlockMode
	if encrypt {
		mode = cipher.NewCBCEncrypter(block, iv)
	} else {
		mode = cipher.NewCBCDecrypter(block, iv)
	}
	out := append([]byte(nil), data...)
	for pos := 0; pos < len(out); {
		if len(out)-pos < 7 || out[pos] != 0x0b || out[pos+1] != 0x77 {
			return nil, errors.New("invalid E-AC-3 syncframe header")
		}
		size := (int(binary.BigEndian.Uint16(out[pos+2:])&0x7ff) + 1) * 2
		if size < 7 || size > len(out)-pos {
			return nil, errors.New("invalid E-AC-3 syncframe size")
		}
		end := size / 16 * 16
		if end > 16 {
			mode.CryptBlocks(out[pos+16:pos+end], out[pos+16:pos+end])
		}
		pos += size
	}
	if len(out) == 0 {
		return nil, errors.New("empty E-AC-3 sample")
	}
	return out, nil
}

// SampleAESAVC transforms a raw H.264 NAL unit (no length/start-code prefix),
// removing and reinserting emulation-prevention bytes around the transform.
func SampleAESAVC(nal, key, iv []byte, encrypt bool) ([]byte, error) {
	if len(nal) == 0 {
		return nil, errors.New("empty NAL")
	}
	if len(key) != 16 || len(iv) != 16 {
		return nil, errors.New("SAMPLE-AES requires 16-byte key and IV")
	}
	typ := nal[0] & 31
	if typ != 1 && typ != 5 {
		return append([]byte(nil), nal...), nil
	}
	raw := append([]byte(nil), nal...)
	if !encrypt {
		raw = removeEmulation(nal)
	}
	if len(raw) <= 48 {
		return append([]byte(nil), nal...), nil
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	chain := append([]byte(nil), iv...)
	for off := 32; off+16 < len(raw); off += 160 {
		chunk := raw[off : off+16]
		if encrypt {
			for i := range chunk {
				chunk[i] ^= chain[i]
			}
			block.Encrypt(chunk, chunk)
			copy(chain, chunk)
		} else {
			save := append([]byte(nil), chunk...)
			block.Decrypt(chunk, chunk)
			for i := range chunk {
				chunk[i] ^= chain[i]
			}
			copy(chain, save)
		}
	}
	if encrypt {
		return addEmulation(raw), nil
	}
	return raw, nil
}
func removeEmulation(b []byte) []byte {
	out := make([]byte, 0, len(b))
	zeros := 0
	for i, c := range b {
		if zeros >= 2 && c == 3 && i+1 < len(b) && b[i+1] <= 3 {
			zeros = 0
			continue
		}
		out = append(out, c)
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return out
}
func addEmulation(b []byte) []byte {
	out := make([]byte, 0, len(b)+len(b)/32)
	zeros := 0
	for _, c := range b {
		if zeros >= 2 && c <= 3 {
			out = append(out, 3)
			zeros = 0
		}
		out = append(out, c)
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return out
}

// DecryptMovie returns a lazy clear view. Only requested samples are read and
// decrypted, keeping memory bounded for large remote source files.
func DecryptMovie(m *media.Movie, key []byte) (*media.Movie, error) {
	return DecryptMovieWithResolver(context.Background(), m, func([]byte) ([]byte, error) { return key, nil })
}
func DecryptMovieWithResolver(ctx context.Context, m *media.Movie, resolve func([]byte) ([]byte, error)) (*media.Movie, error) {
	if m == nil || resolve == nil {
		return nil, errors.New("missing media/key resolver")
	}
	out := &media.Movie{Timescale: m.Timescale, Duration: m.Duration, ClipStartMS: m.ClipStartMS}
	for _, t := range m.Tracks {
		nt := *t
		nt.Samples = append([]media.Sample(nil), t.Samples...)
		if t.Encryption != nil {
			key, e := resolve(t.Encryption.KeyID)
			if e != nil {
				return nil, e
			}
			if _, e = aes.NewCipher(key); e != nil {
				return nil, e
			}
			for i, s := range nt.Samples {
				if e = ctx.Err(); e != nil {
					return nil, e
				}
				if t.ClearLead && s.DescriptionIndex == 2 {
					nt.Samples[i].DescriptionIndex = 1
					continue
				}
				nt.Samples[i].Reader = &sampleReader{track: t, sample: s, description: t.Encryption, aux: s.Encryption, key: append([]byte(nil), key...)}
				nt.Samples[i].Offset = 0
				nt.Samples[i].Payload = nil
				nt.Samples[i].Encryption = nil
			}
			nt.Encryption = nil
			nt.ClearLead = false
			nt.SampleDescriptionIndex = 0
			nt.SampleEntry = ClearSampleEntry(t.SampleEntry, t.Codec, t.Type)
		}
		out.Tracks = append(out.Tracks, &nt)
	}
	return out, nil
}

type sampleReader struct {
	track          *media.Track
	sample         media.Sample
	description    *media.Encryption
	aux            *media.SampleEncryption
	key            []byte
	encrypt        bool
	singleNALWidth int // AVC NAL length field when using the CENC fast path
}

func (r *sampleReader) ReadAt(dst []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative sample offset")
	}
	if off >= int64(r.sample.Size) {
		if len(dst) == 0 {
			return 0, nil
		}
		return 0, io.EOF
	}
	data, e := r.track.ReadSample(r.sample)
	if e != nil {
		return 0, e
	}
	if width := r.singleNALWidth; width != 0 {
		// A wrong single-NAL assumption would encrypt subsequent length fields
		// and non-VCL units. Refuse to emit any bytes for such a sample.
		if len(data) <= width+1 || uint64(len(data)) != uint64(r.sample.Size) {
			return 0, errors.New("invalid single-NAL AVC sample size")
		}
		var n uint32
		for _, b := range data[:width] {
			n = n<<8 | uint32(b)
		}
		typ := data[width] & 31
		if n != r.sample.Size-uint32(width) || data[width]&0x80 != 0 || typ < 1 || typ > 5 {
			return 0, errors.New("single-NAL CENC requires exactly one AVC slice per frame")
		}
	}
	data, e = TransformSample(data, r.description, r.aux, r.key, r.encrypt)
	if e != nil {
		return 0, e
	}
	n := copy(dst, data[off:])
	if n < len(dst) {
		return n, io.EOF
	}
	return n, nil
}

func encryptionDescription(t *media.Track, info Info, scheme string) *media.Encryption {
	enc := &media.Encryption{Scheme: scheme, KeyID: append([]byte(nil), info.KeyID...), IVSize: 16}
	if scheme == "cbcs" && t.Type == "video" {
		enc.CryptBlocks = 1
		enc.SkipBlocks = 9
	}
	return enc
}

// EncryptedInit changes only track protection metadata; it reads no payloads.
func EncryptedInit(m *media.Movie, info Info, scheme string) (*media.Movie, error) {
	if m == nil || len(info.KeyID) != 16 || (scheme != "cenc" && scheme != "cbcs") {
		return nil, errors.New("invalid encrypted init parameters")
	}
	out := &media.Movie{Timescale: m.Timescale, Duration: m.Duration, ClipStartMS: m.ClipStartMS}
	for _, t := range m.Tracks {
		nt := *t
		if t.Type == "audio" || t.Type == "video" {
			nt.Encryption = encryptionDescription(t, info, scheme)
		}
		out.Tracks = append(out.Tracks, &nt)
	}
	for _, part := range m.Parts {
		child, err := EncryptedInit(part.Movie, info, scheme)
		if err != nil {
			return nil, err
		}
		part.Movie = child
		out.Parts = append(out.Parts, part)
	}
	return out, nil
}

// SetClearLead configures both stitched and per-clip protected init descriptions.
// Call on an EncryptedInit result; that view owns its metadata independently.
func SetClearLead(m *media.Movie, enabled bool) {
	if m == nil {
		return
	}
	for _, t := range m.Tracks {
		if t.Encryption != nil {
			t.ClearLead = enabled
		}
	}
	for _, part := range m.Parts {
		SetClearLead(part.Movie, enabled)
	}
}

// EncryptSegment restricts the view before preparing encryption, so CBCS NAL
// inspection and all cipher allocations are bounded by one segment.
func EncryptSegment(ctx context.Context, m *media.Movie, seg media.Segment, info Info, scheme string) (*media.Movie, error) {
	return EncryptSegmentWithNALThreshold(ctx, m, seg, info, scheme, 0)
}

// EncryptSegmentWithNALThreshold computes AVC CENC subsamples from sizes alone
// at or beyond the one-based threshold. Zero keeps full NAL inspection. The
// sample reader checks the assumption before emitting the encrypted payload.
func EncryptSegmentWithNALThreshold(ctx context.Context, m *media.Movie, seg media.Segment, info Info, scheme string, threshold int) (*media.Movie, error) {
	if threshold < 0 {
		return nil, errors.New("negative single-NAL segment threshold")
	}
	if m == nil {
		return nil, errors.New("nil movie")
	}
	selected := &media.Movie{Timescale: m.Timescale, Duration: m.Duration}
	for _, t := range m.Tracks {
		nt := *t
		if len(t.Samples) > 0 && t.Samples[0].DTS < 0 && -t.Samples[0].DTS > nt.DecodeTimeShift {
			nt.DecodeTimeShift = -t.Samples[0].DTS
		}
		nt.Samples = media.SamplesInSegment(t, seg)
		selected.Tracks = append(selected.Tracks, &nt)
	}
	return encryptMovie(ctx, selected, info, scheme, scheme == "cenc" && threshold > 0 && seg.Index >= threshold)
}

// ClearLeadSegment selects the unencrypted sample description in a protected
// init segment. The caller must set ClearLead on that init's encrypted tracks.
func ClearLeadSegment(m *media.Movie, seg media.Segment, info Info, scheme string) (*media.Movie, error) {
	out, e := EncryptedInit(m, info, scheme)
	if e != nil {
		return nil, e
	}
	for i, t := range out.Tracks {
		t.Samples = append([]media.Sample(nil), media.SamplesInSegment(m.Tracks[i], seg)...)
		if t.Encryption != nil {
			t.ClearLead = true
			t.SampleDescriptionIndex = 2
			for j := range t.Samples {
				t.Samples[j].Encryption = nil
				t.Samples[j].DescriptionIndex = 2
			}
		}
	}
	return out, nil
}

// ClearSampleEntry removes sinf and restores the original codec fourcc.
func ClearSampleEntry(entry []byte, codec, typ string) []byte {
	if len(entry) < 8 || len(codec) != 4 {
		return append([]byte(nil), entry...)
	}
	start := 16
	if typ == "video" {
		start = 86
	} else if typ == "audio" {
		start = 36
		if len(entry) >= 18 {
			version := binary.BigEndian.Uint16(entry[16:])
			if version == 1 {
				start = 52
			} else if version == 2 {
				start = 72
			}
		}
	}
	if len(entry) < start {
		return append([]byte(nil), entry...)
	}
	out := append([]byte(nil), entry[:start]...)
	copy(out[4:8], codec)
	for pos := start; pos+8 <= len(entry); {
		n := int(binary.BigEndian.Uint32(entry[pos:]))
		if n < 8 || n > len(entry)-pos {
			return append([]byte(nil), entry...)
		}
		if string(entry[pos+4:pos+8]) != "sinf" {
			out = append(out, entry[pos:pos+n]...)
		}
		pos += n
	}
	binary.BigEndian.PutUint32(out, uint32(len(out)))
	return out
}

// EncryptMovie creates per-sample IVs from a random nonce and monotonically
// increasing counter. Persist the returned view for repeatable segment responses.
// CENC preserves NAL framing; CBCS preserves parsed AVC/HEVC slice headers.
func EncryptMovie(ctx context.Context, m *media.Movie, info Info, scheme string) (*media.Movie, error) {
	return encryptMovie(ctx, m, info, scheme, false)
}

func encryptMovie(ctx context.Context, m *media.Movie, info Info, scheme string, singleNAL bool) (*media.Movie, error) {
	if m == nil || len(info.Key) != 16 || len(info.KeyID) != 16 {
		return nil, errors.New("invalid media encryption input")
	}
	if scheme != "cenc" && scheme != "cbcs" {
		return nil, errors.New("movie encryption supports cenc and cbcs")
	}
	nonce := make([]byte, 8)
	if _, e := io.ReadFull(rand.Reader, nonce); e != nil {
		return nil, e
	}
	counter := uint64(0)
	out := &media.Movie{Timescale: m.Timescale, Duration: m.Duration}
	for _, t := range m.Tracks {
		nt := *t
		nt.Samples = append([]media.Sample(nil), t.Samples...)
		if t.Type != "video" && t.Type != "audio" {
			out.Tracks = append(out.Tracks, &nt)
			continue
		}
		if t.Encryption != nil {
			return nil, errors.New("source is already encrypted")
		}
		enc := encryptionDescription(t, info, scheme)
		nt.Encryption = enc
		var nalParser *nalSubsampler
		if t.Type == "video" {
			var e error
			nalParser, e = newNALSubsampler(t, scheme)
			if e != nil {
				return nil, e
			}
		}
		var singleNALWidth int
		if singleNAL && nalParser != nil && (t.Codec == "avc1" || t.Codec == "avc3") {
			singleNALWidth = nalParser.width
		}
		for i, s := range nt.Samples {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			iv := append([]byte(nil), nonce...)
			iv = append(iv, SequenceIV(counter)[8:]...)
			counter++
			se := &media.SampleEncryption{IV: iv}
			if singleNALWidth != 0 {
				// Empty samples have no subsamples. For nonempty ones the clear
				// bytes are the NAL length field and one AVC header byte.
				if s.Size > 0 {
					clear := uint32(singleNALWidth + 1)
					if s.Size <= clear || uint64(s.Size)-uint64(singleNALWidth) >= uint64(1)<<(8*singleNALWidth) {
						return nil, errors.New("sample size cannot encode a single AVC slice")
					}
					se.Subsamples = []media.Subsample{{Clear: uint16(clear), Encrypted: s.Size - clear}}
				}
			} else if nalParser != nil {
				b, e := t.ReadSample(s)
				if e != nil {
					return nil, e
				}
				se.Subsamples, e = nalParser.ranges(b)
				if e != nil {
					return nil, e
				}
			}
			nt.Samples[i].Reader = &sampleReader{track: t, sample: s, description: enc, aux: se, key: append([]byte(nil), info.Key...), encrypt: true, singleNALWidth: singleNALWidth}
			nt.Samples[i].Offset = 0
			nt.Samples[i].Payload = nil
			nt.Samples[i].Encryption = se
		}
		out.Tracks = append(out.Tracks, &nt)
	}
	return out, nil
}

// PSSHBox builds a version-zero ISO PSSH box for manifest/init payloads.
func PSSHBox(p PSSH) ([]byte, error) {
	id, e := UUID(p.UUID)
	if e != nil {
		return nil, e
	}
	if len(p.Data) > 1<<20 {
		return nil, errors.New("PSSH payload too large")
	}
	out := make([]byte, 32+len(p.Data))
	binary.BigEndian.PutUint32(out, uint32(len(out)))
	copy(out[4:], "pssh")
	copy(out[12:], id)
	binary.BigEndian.PutUint32(out[28:], uint32(len(p.Data)))
	copy(out[32:], p.Data)
	return out, nil
}
