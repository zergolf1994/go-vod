package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Reader interface {
	io.ReaderAt
	io.Closer
	Size() int64
	Identity() string
}
type HTTPError struct{ Status int }

func (e *HTTPError) Error() string { return fmt.Sprintf("upstream returned HTTP %d", e.Status) }

type Local struct {
	*os.File
	size     int64
	identity string
	modified time.Time
}

var ErrChanged = errors.New("source changed during read")

func (f *Local) ReadAt(p []byte, off int64) (int, error) {
	check := func() error {
		st, err := f.File.Stat()
		if err != nil {
			return err
		}
		if st.Size() != f.size || !st.ModTime().Equal(f.modified) {
			return ErrChanged
		}
		return nil
	}
	if err := check(); err != nil {
		return 0, err
	}
	n, err := f.File.ReadAt(p, off)
	if changed := check(); changed != nil {
		return 0, changed
	}
	return n, err
}

func (f *Local) Size() int64      { return f.size }
func (f *Local) Identity() string { return f.identity }
func OpenLocal(path string) (Reader, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	st, e := f.Stat()
	if e != nil {
		f.Close()
		return nil, e
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("source is not a regular file")
	}
	return &Local{File: f, size: st.Size(), identity: fmt.Sprintf("%s:%d:%d", path, st.Size(), st.ModTime().UnixNano()), modified: st.ModTime()}, nil
}

func WithinRoot(root, name string) (string, error) {
	abs, e := filepath.Abs(root)
	if e != nil {
		return "", e
	}
	p := filepath.Join(abs, filepath.FromSlash(name))
	real, e := filepath.EvalSymlinks(p)
	if e != nil {
		return "", e
	}
	base, e := filepath.EvalSymlinks(abs)
	if e != nil {
		return "", e
	}
	rel, e := filepath.Rel(base, real)
	if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", os.ErrPermission
	}
	return real, nil
}

// MaxHTTPBufferSize limits the prefetched prefix and the lazy block cache
// separately. Small blocks are also capped at 16 entries per reader.
const MaxHTTPBufferSize = 4 << 20

type Remote struct {
	ctx               context.Context
	cancel            context.CancelFunc
	client            *http.Client
	url               string
	headers           map[string]string
	size              int64
	etag, modified    string
	freshUntil        time.Time
	storageVeto       atomic.Bool
	invalidateProbe   func()
	prefix, blockSize int64
	mu                sync.Mutex
	blocks            map[int64][]byte
	order             []int64
	span              atomic.Pointer[mediaSpan]
}

func (r *Remote) Size() int64 { return r.size }
func (r *Remote) hasStrongETag() bool {
	return len(r.etag) >= 2 && r.etag[0] == '"' && r.etag[len(r.etag)-1] == '"'
}
func (r *Remote) Cacheable() bool {
	return r.hasStrongETag() || r.modified != ""
}
func (r *Remote) Identity() string {
	return fmt.Sprintf("%s:%d:%s:%s", r.url, r.size, r.etag, r.modified)
}
func (r *Remote) Close() error {
	r.cancel()
	r.mu.Lock()
	r.span.Store(nil)
	r.blocks = nil
	r.order = nil
	r.mu.Unlock()
	return nil
}

// OpenHTTP retains the one-byte size probe and file-aligned 256 KiB blocks.
func OpenHTTP(ctx context.Context, client *http.Client, raw string, headers map[string]string) (Reader, error) {
	return openHTTP(ctx, client, raw, headers, 0, 256<<10)
}

// OpenHTTPBuffered keeps the initial range for metadata and fetches additional
// blocks on demand, starting immediately after this prefix without overlap.
func OpenHTTPBuffered(ctx context.Context, client *http.Client, raw string, headers map[string]string, initial, block int64) (Reader, error) {
	if initial < 1 || initial > MaxHTTPBufferSize || block < 1 || block > MaxHTTPBufferSize {
		return nil, fmt.Errorf("HTTP initial read and block sizes must each be 1..%d bytes", MaxHTTPBufferSize)
	}
	return openHTTP(ctx, client, raw, headers, initial, block)
}

func openHTTP(ctx context.Context, client *http.Client, raw string, headers map[string]string, initial, block int64) (Reader, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return nil, errors.New("invalid HTTP source URL")
	}
	if ctx == nil || client == nil {
		return nil, errors.New("HTTP source requires a context and client")
	}
	ctx, cancel := context.WithCancel(ctx)
	r := &Remote{ctx: ctx, cancel: cancel, client: client, url: raw, headers: headers, blockSize: block, blocks: map[int64][]byte{}}
	b, e := r.fetch(r.ctx, 0, max(1, initial)-1, nil)
	if e != nil {
		cancel()
		return nil, e
	}
	if initial > 0 {
		r.prefix = int64(len(b))
		r.blocks[0] = b
	}
	return r, nil
}

func (r *Remote) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	if len(p) == 0 {
		return 0, nil
	}
	if span := r.span.Load(); span != nil && off >= span.start && off-span.start <= int64(len(span.data))-int64(len(p)) {
		if err := r.ctx.Err(); err != nil {
			return 0, err
		}
		return copy(p, span.data[off-span.start:]), nil
	}
	n := 0
	bulk := len(p) >= 1<<20 && r.blockSize >= 256<<10 && r.Cacheable()
	for len(p) > 0 && off < r.size {
		var base int64
		if off >= r.prefix {
			base = off - (off-r.prefix)%r.blockSize
		}
		// MP4 metadata can span many blocks. Consume the already-buffered
		// prefix/header normally, then batch only the caller's requested bytes.
		if bulk && base == off && off >= r.prefix {
			remaining := min(int64(len(p)), r.size-off)
			chunk := max(r.blockSize, min(int64(1<<20), (remaining+3)/4))
			if remaining >= chunk {
				length := min(remaining, 4*chunk)
				if err := r.readBatch(p[:length], off, chunk); err != nil {
					// Some servers cap range sizes or simultaneous requests.
					// Retry the same span once using ordinary serial blocks.
					if limitedRange(err) && r.ctx.Err() == nil {
						bulk = false
						continue
					}
					return n, err
				}
				n += int(length)
				off += length
				p = p[length:]
				continue
			}
		}
		b, e := r.block(base)
		if e != nil {
			return n, e
		}
		k := copy(p, b[off-base:])
		if k == 0 {
			return n, io.ErrUnexpectedEOF
		}
		n += k
		off += int64(k)
		p = p[k:]
	}
	if len(p) > 0 {
		return n, io.EOF
	}
	return n, nil
}

func (r *Remote) block(base int64) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.blocks == nil {
		return nil, os.ErrClosed
	}
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	if b := r.blocks[base]; b != nil {
		return b, nil
	}
	end := base + min(r.blockSize, r.size-base) - 1
	b, err := r.fetch(r.ctx, base, end, nil)
	if err != nil {
		return nil, err
	}
	if len(r.order) >= min(16, int(MaxHTTPBufferSize/r.blockSize)) {
		delete(r.blocks, r.order[0])
		r.order = r.order[1:]
	}
	r.blocks[base] = b
	r.order = append(r.order, base)
	return b, nil
}

// readBatch reads a contiguous MP4 index directly into disjoint parts of
// the caller's buffer. The per-reader lock limits outstanding requests and
// Close cancels the context before taking the same lock.
func (r *Remote) readBatch(dst []byte, off, chunk int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.blocks == nil {
		return os.ErrClosed
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(r.ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	for start := int64(0); start < int64(len(dst)); start += chunk {
		end := min(start+chunk, int64(len(dst)))
		wg.Go(func() {
			if _, err := r.fetch(ctx, off+start, off+end-1, dst[start:end]); err != nil {
				cancel(err)
			}
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}

// The first range establishes the source size and validators. All subsequent
// requests must refer to the same resource and return exactly the requested span.
func (r *Remote) fetch(ctx context.Context, base, end int64, dst []byte) ([]byte, error) {
	q, e := http.NewRequestWithContext(ctx, "GET", r.url, nil)
	if e != nil {
		return nil, e
	}
	for k, v := range r.headers {
		q.Header.Set(k, v)
	}
	q.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", base, end))
	q.Header.Set("Accept-Encoding", "identity")
	if r.hasStrongETag() {
		q.Header.Set("If-Match", r.etag)
	} else if r.modified != "" {
		q.Header.Set("If-Unmodified-Since", r.modified)
	}
	p, e := r.client.Do(q)
	if e != nil {
		return nil, e
	}
	defer p.Body.Close()
	if p.StatusCode != http.StatusPartialContent {
		r.vetoStorage()
		return nil, &HTTPError{p.StatusCode}
	}
	if enc := p.Header.Get("Content-Encoding"); enc != "" && !strings.EqualFold(enc, "identity") {
		r.vetoStorage()
		return nil, errors.New("compressed HTTP range response")
	}
	if until, allowed := probePolicy(p.Header); !allowed || p.Request != nil && p.Request.Response != nil {
		r.vetoStorage()
	} else if r.size == 0 {
		r.freshUntil = until
	}
	cr := p.Header.Get("Content-Range")
	if r.size == 0 {
		_, total, _ := strings.Cut(cr, "/")
		size, err := strconv.ParseInt(total, 10, 64)
		if err != nil || size < 1 {
			return nil, errors.New("invalid upstream Content-Range")
		}
		r.size = size
		r.etag = p.Header.Get("ETag")
		if modified := p.Header.Get("Last-Modified"); modified != "" {
			if _, err := http.ParseTime(modified); err == nil {
				r.modified = modified
			}
		}
		end = min(end, size-1)
	}
	if cr != fmt.Sprintf("bytes %d-%d/%d", base, end, r.size) {
		r.vetoStorage()
		return nil, errors.New("upstream range or size changed")
	}
	if r.etag != "" && p.Header.Get("ETag") != r.etag {
		r.vetoStorage()
		return nil, errors.New("upstream ETag changed")
	}
	if r.modified != "" && (!r.hasStrongETag() || r.invalidateProbe != nil || p.Header.Get("Last-Modified") != "") && p.Header.Get("Last-Modified") != r.modified {
		r.vetoStorage()
		return nil, errors.New("upstream Last-Modified changed")
	}
	length := end - base + 1
	if p.ContentLength >= 0 && p.ContentLength != length {
		r.vetoStorage()
		return nil, errors.New("upstream range length mismatch")
	}
	b := dst
	if b == nil {
		b = make([]byte, length)
	}
	if _, e = io.ReadFull(p.Body, b); e != nil {
		return nil, e
	}
	if p.ContentLength < 0 {
		var extra [1]byte
		if _, e = io.ReadFull(p.Body, extra[:]); e == nil {
			return nil, errors.New("overlong HTTP range response")
		} else if e != io.EOF {
			return nil, e
		}
	}
	return b, nil
}

// JoinURL preserves a configured base path and query and escapes path components.
func JoinURL(base, name, extra string) (string, error) {
	u, e := url.Parse(base)
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("invalid upstream URL")
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/" + strings.TrimPrefix(name, "/")
	q := u.Query()
	if extra != "" {
		x, e := url.ParseQuery(extra)
		if e != nil {
			return "", e
		}
		for k, vs := range x {
			for _, v := range vs {
				q.Add(k, v)
			}
		}
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}
func ParseRange(s string, size int64) (int64, int64, error) {
	if !strings.HasPrefix(s, "bytes=") || strings.Contains(s, ",") {
		return 0, 0, errors.New("unsupported range")
	}
	a, b, ok := strings.Cut(strings.TrimPrefix(s, "bytes="), "-")
	if !ok {
		return 0, 0, errors.New("invalid range")
	}
	var start, end int64
	var e error
	if a == "" {
		n, e := strconv.ParseInt(b, 10, 64)
		if e != nil || n <= 0 {
			return 0, 0, errors.New("invalid suffix range")
		}
		start = size - n
		if start < 0 {
			start = 0
		}
		end = size - 1
	} else {
		start, e = strconv.ParseInt(a, 10, 64)
		if e != nil {
			return 0, 0, e
		}
		end = size - 1
		if b != "" {
			end, e = strconv.ParseInt(b, 10, 64)
			if e != nil {
				return 0, 0, e
			}
		}
	}
	if start < 0 || start >= size || end < start {
		return 0, 0, errors.New("range not satisfiable")
	}
	if end >= size {
		end = size - 1
	}
	return start, end, nil
}
