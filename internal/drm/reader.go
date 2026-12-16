package drm

import (
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"io"
)

// CBCReader exposes plaintext random access to a whole-file AES-CBC source.
// It reads the previous ciphertext block for every noninitial range, retaining
// source seekability without downloading or decrypting the complete file.
type CBCReader struct {
	source io.ReaderAt
	block  cipher.Block
	iv     []byte
	size   int64
}

func NewCBCReader(r io.ReaderAt, size int64, key, iv []byte) (*CBCReader, error) {
	if r == nil || size < 16 || size%16 != 0 || len(iv) != 16 {
		return nil, errors.New("invalid encrypted source size/IV")
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		return nil, e
	}
	last := make([]byte, 16)
	if e = readAt(r, last, size-16); e != nil {
		return nil, e
	}
	chain := append([]byte(nil), iv...)
	if size > 16 {
		if e = readAt(r, chain, size-32); e != nil {
			return nil, e
		}
	}
	cipher.NewCBCDecrypter(block, chain).CryptBlocks(last, last)
	pad := int(last[15])
	if pad < 1 || pad > 16 {
		return nil, errors.New("invalid encrypted source padding")
	}
	for _, v := range last[16-pad:] {
		if int(v) != pad {
			return nil, errors.New("invalid encrypted source padding")
		}
	}
	return &CBCReader{source: r, block: block, iv: append([]byte(nil), iv...), size: size - int64(pad)}, nil
}
func (r *CBCReader) Size() int64 { return r.size }
func (r *CBCReader) ReadAt(dst []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative source offset")
	}
	if len(dst) == 0 {
		return 0, nil
	}
	if off >= r.size {
		return 0, io.EOF
	}
	requested := len(dst)
	if int64(len(dst)) > r.size-off {
		dst = dst[:r.size-off]
	}
	start := off / 16 * 16
	end := (off + int64(len(dst)) + 15) / 16 * 16
	chain := append([]byte(nil), r.iv...)
	if start > 0 {
		if e := readAt(r.source, chain, start-16); e != nil {
			return 0, e
		}
	}
	data := make([]byte, end-start)
	if e := readAt(r.source, data, start); e != nil {
		return 0, e
	}
	cipher.NewCBCDecrypter(r.block, chain).CryptBlocks(data, data)
	n := copy(dst, data[off-start:])
	if n < requested {
		return n, io.EOF
	}
	return n, nil
}
func readAt(r io.ReaderAt, p []byte, off int64) error {
	n, e := r.ReadAt(p, off)
	if n != len(p) {
		if e == nil {
			e = io.ErrUnexpectedEOF
		}
		return e
	}
	return nil
}
