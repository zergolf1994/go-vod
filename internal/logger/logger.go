package logger

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
)

type rotating struct {
	mu   sync.Mutex
	file *os.File
	path string
	size int64
}

func (w *rotating) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.size+int64(len(p)) > 25<<20 {
		_ = w.file.Close()
		_ = os.Remove(w.path + ".1")
		if e := os.Rename(w.path, w.path+".1"); e != nil {
			return 0, e
		}
		f, e := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if e != nil {
			return 0, e
		}
		w.file = f
		w.size = 0
	}
	n, e := w.file.Write(p)
	w.size += int64(n)
	return n, e
}
func (w *rotating) Close() error { w.mu.Lock(); defer w.mu.Unlock(); return w.file.Close() }
func New(path string, levels ...string) (*slog.Logger, io.Closer, error) {
	level := slog.LevelInfo
	if len(levels) > 0 {
		if err := level.UnmarshalText([]byte(levels[0])); err != nil {
			return nil, nil, err
		}
	}
	options := &slog.HandlerOptions{Level: level}
	if path == "" {
		return slog.New(slog.NewJSONHandler(os.Stderr, options)), nil, nil
	}
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return nil, nil, e
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return nil, nil, e
	}
	st, e := f.Stat()
	if e != nil {
		f.Close()
		return nil, nil, e
	}
	w := &rotating{file: f, path: path, size: st.Size()}
	return slog.New(slog.NewJSONHandler(w, options)), w, nil
}
