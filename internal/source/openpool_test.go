package source

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenPool(t *testing.T) {
	file := filepath.Join(t.TempDir(), "x.mp4")
	if err := os.WriteFile(file, []byte("012345"), 0600); err != nil {
		t.Fatal(err)
	}
	if NewOpenPool(0) != nil {
		t.Fatal("disabled pool allocated")
	}
	for _, p := range []*OpenPool{nil, NewOpenPool(1)} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := p.Open(ctx, file+".missing"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected error %v", err)
		}
		// Keep the first handle open while opening a second file. Holding
		// a slot until Close would deadlock a multi-clip request.
		for range 2 {
			r, err := p.Open(ctx, file)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			var b [2]byte
			if n, err := r.ReadAt(b[:], 1); err != nil || n != 2 || string(b[:]) != "12" {
				t.Fatal(n, err, b)
			}
		}
	}
}

func TestOpenPoolCanceledWait(t *testing.T) {
	p := NewOpenPool(1)
	p.slots <- struct{}{}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	if r, err := p.Open(ctx, "missing"); r != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(r, err)
	}
	<-p.slots
	if _, err := p.Open(ctx, "missing"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := p.Open(t.Context(), filepath.Join(t.TempDir(), "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(p.slots) != 0 {
		t.Fatal("leaked slot")
	}
}
