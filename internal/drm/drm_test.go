package drm

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"go-vod/internal/media"
	"testing"
)

func hx(s string) []byte { b, _ := hex.DecodeString(s); return b }

func TestSampleAESEAC3DependentSyncframes(t *testing.T) {
	key, iv := bytes.Repeat([]byte{0x31}, 16), bytes.Repeat([]byte{0x67}, 16)
	var plain []byte
	for _, n := range []int{50, 64} {
		frame := bytes.Repeat([]byte{0x51}, n)
		frame[0], frame[1] = 0x0b, 0x77
		binary.BigEndian.PutUint16(frame[2:], uint16(n/2-1))
		plain = append(plain, frame...)
	}
	got, err := SampleAESEAC3(plain, key, iv, true)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(key)
	chain := cipher.NewCBCEncrypter(block, iv)
	want := append([]byte(nil), plain...)
	chain.CryptBlocks(want[16:48], want[16:48])
	chain.CryptBlocks(want[66:114], want[66:114])
	if !bytes.Equal(got, want) {
		t.Fatal("dependent syncframe chain or clear lead differs")
	}
	back, err := SampleAESEAC3(got, key, iv, false)
	if err != nil || !bytes.Equal(back, plain) {
		t.Fatalf("round trip %v", err)
	}
	if _, err := SampleAESEAC3(plain[:len(plain)-1], key, iv, true); err == nil {
		t.Fatal("truncated syncframe accepted")
	}
}

func TestEncryptedMultipartInit(t *testing.T) {
	child := &media.Movie{Tracks: []*media.Track{{Type: "video"}}}
	m := &media.Movie{Tracks: []*media.Track{{Type: "video"}}, Parts: []media.Part{{Movie: child}}}
	out, err := EncryptedInit(m, Info{KeyID: make([]byte, 16)}, "cbcs")
	if err != nil {
		t.Fatal(err)
	}
	SetClearLead(out, true)
	if len(out.Parts) != 1 || out.Parts[0].Movie.Tracks[0].Encryption == nil || !out.Parts[0].Movie.Tracks[0].ClearLead {
		t.Fatal("unprotected period metadata")
	}
	if child.Tracks[0].Encryption != nil || m.Tracks[0].ClearLead {
		t.Fatal("source metadata mutated")
	}
}
func TestCENCNISTCTRVector(t *testing.T) {
	key := hx("2b7e151628aed2a6abf7158809cf4f3c")
	iv := hx("f0f1f2f3f4f5f6f7f8f9fafbfcfdfeff")
	plain := hx("6bc1bee22e409f96e93d7e117393172aae2d8a571e03ac9c9eb76fac45af8e51")
	want := hx("874d6191b620e3261bef6864990db6ce9806f66b7970fdff8617187bb9fffdff")
	track := &media.Encryption{Scheme: "cenc", IVSize: 16}
	sample := &media.SampleEncryption{IV: iv}
	got, e := TransformSample(plain, track, sample, key, true)
	if e != nil || !bytes.Equal(got, want) {
		t.Fatalf("NIST CTR: %x %v", got, e)
	}
	back, e := TransformSample(got, track, sample, key, false)
	if e != nil || !bytes.Equal(back, plain) {
		t.Fatal("CTR decryption")
	}
}
func TestAES128NISTPrefixAndPadding(t *testing.T) {
	key := hx("2b7e151628aed2a6abf7158809cf4f3c")
	iv := hx("000102030405060708090a0b0c0d0e0f")
	plain := hx("6bc1bee22e409f96e93d7e117393172a")
	want := hx("7649abac8119b246cee98e9b12e9197d")
	got, e := AES128Encrypt(plain, key, iv)
	if e != nil || len(got) != 32 || !bytes.Equal(got[:16], want) {
		t.Fatalf("NIST CBC prefix %x %v", got, e)
	}
	back, e := AES128Decrypt(got, key, iv)
	if e != nil || !bytes.Equal(back, plain) {
		t.Fatal("CBC roundtrip")
	}
	got[len(got)-1] ^= 0x55
	if _, e = AES128Decrypt(got, key, iv); e == nil {
		t.Fatal("invalid padding accepted")
	}
}
func TestCBCSPatternAndSubsamples(t *testing.T) {
	plain := make([]byte, 400)
	for i := range plain {
		plain[i] = byte(i)
	}
	key := make([]byte, 16)
	iv := make([]byte, 16)
	track := &media.Encryption{Scheme: "cbcs", CryptBlocks: 1, SkipBlocks: 9}
	sample := &media.SampleEncryption{IV: iv, Subsamples: []media.Subsample{{Clear: 32, Encrypted: 368}}}
	cipher, e := TransformSample(plain, track, sample, key, true)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(cipher[:32], plain[:32]) || !bytes.Equal(cipher[48:192], plain[48:192]) || bytes.Equal(cipher[32:48], plain[32:48]) {
		t.Fatal("CBCS clear/encrypted pattern wrong")
	}
	back, e := TransformSample(cipher, track, sample, key, false)
	if e != nil || !bytes.Equal(back, plain) {
		t.Fatal("CBCS decryption failed")
	}
}
func TestLazyMovieEncryption(t *testing.T) {
	plain := []byte("compressed audio sample payload")
	m := &media.Movie{Timescale: 48000, Duration: 1024, Tracks: []*media.Track{{ID: 1, Type: "audio", Codec: "mp4a", Timescale: 48000, Samples: []media.Sample{{Size: uint32(len(plain)), Payload: &media.SamplePayload{Data: plain}, Duration: 1024}}}}}
	info := Info{Key: make([]byte, 16), KeyID: make([]byte, 16)}
	encrypted, e := EncryptMovie(context.Background(), m, info, "cenc")
	if e != nil {
		t.Fatal(e)
	}
	if encrypted.Tracks[0].Samples[0].InlineData() != nil {
		t.Fatal("encryption eagerly materialized data")
	}
	clear, e := DecryptMovie(encrypted, info.Key)
	if e != nil {
		t.Fatal(e)
	}
	got, e := clear.Tracks[0].ReadSample(clear.Tracks[0].Samples[0])
	if e != nil || !bytes.Equal(got, plain) {
		t.Fatalf("lazy roundtrip %q %v", got, e)
	}
	if m.Tracks[0].Encryption != nil {
		t.Fatal("source mutated")
	}
}

func TestCBCSourceRandomAccess(t *testing.T) {
	plain := make([]byte, 12345)
	for i := range plain {
		plain[i] = byte(i * 17)
	}
	key := make([]byte, 16)
	iv := SequenceIV(17)
	encrypted, e := AES128Encrypt(plain, key, iv)
	if e != nil {
		t.Fatal(e)
	}
	r, e := NewCBCReader(bytes.NewReader(encrypted), int64(len(encrypted)), key, iv)
	if e != nil {
		t.Fatal(e)
	}
	if r.Size() != int64(len(plain)) {
		t.Fatal("plaintext size")
	}
	for _, off := range []int{0, 1, 15, 16, 17, 8000, 12342} {
		n := 127
		if n > len(plain)-off {
			n = len(plain) - off
		}
		got := make([]byte, n)
		if _, e = r.ReadAt(got, int64(off)); e != nil || !bytes.Equal(got, plain[off:off+n]) {
			t.Fatalf("CBC range %d: %v", off, e)
		}
	}
}
