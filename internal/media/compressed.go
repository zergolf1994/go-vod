package media

import (
	"bytes"
	"compress/zlib"
	"errors"
	"io"
)

// QuickTime cmov contains a complete zlib-compressed moov atom. The expanded
// length is validated before allocation and again after reading/checksum.
func inflateMovie(moov *atom, remaining int64) error {
	boxes, err := children(moov.data)
	if err != nil {
		return err
	}
	cmov := find(boxes, "cmov")
	if cmov == nil {
		return nil
	}
	boxes, err = children(cmov.data)
	if err != nil {
		return err
	}
	dcom, cmvd := find(boxes, "dcom"), find(boxes, "cmvd")
	if dcom == nil || len(dcom.data) != 4 || string(dcom.data) != "zlib" {
		return errors.New("unsupported compressed moov method")
	}
	if cmvd == nil || len(cmvd.data) < 4 {
		return errors.New("missing compressed moov data")
	}
	n := int64(u32(cmvd.data))
	if n < 8 || n > remaining {
		return errors.New("expanded moov metadata limit exceeded")
	}
	zr, err := zlib.NewReader(bytes.NewReader(cmvd.data[4:]))
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(zr, n+1))
	closeErr := zr.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if int64(len(data)) != n {
		return errors.New("expanded moov length mismatch")
	}
	boxes, err = children(data)
	if err != nil {
		return err
	}
	inner := find(boxes, "moov")
	if inner == nil {
		return errors.New("compressed moov contains no moov")
	}
	innerBoxes, err := children(inner.data)
	if err != nil {
		return err
	}
	if find(innerBoxes, "cmov") != nil {
		return errors.New("nested compressed moov unsupported")
	}
	moov.data = inner.data
	return nil
}
