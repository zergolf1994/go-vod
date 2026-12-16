package handlers

import (
	"io"
	"net/http"
	"sync"

	"go-vod/internal/config"
)

// allocated counts all live buffers (in use plus idle). An idle-only cache
// would allow concurrent transfers to allocate an unbounded number of buffers.
type outputPool struct {
	mu                     sync.Mutex
	size, limit, allocated int
	idle                   [][]byte
}

func newOutputPool(c config.Config) *outputPool {
	b := c.OutputBufferPool
	if b.Size == 0 || b.Count == 0 || c.Pools.Validate() != nil {
		return nil
	}
	return &outputPool{size: b.Size, limit: b.Count}
}

func (p *outputPool) take() []byte {
	p.mu.Lock()
	if n := len(p.idle); n > 0 {
		b := p.idle[n-1]
		p.idle[n-1] = nil
		p.idle = p.idle[:n-1]
		p.mu.Unlock()
		return b
	}
	if p.allocated >= p.limit {
		p.mu.Unlock()
		return nil
	}
	p.allocated++
	p.mu.Unlock()
	return make([]byte, p.size)
}

func (p *outputPool) put(b []byte) {
	p.mu.Lock()
	p.idle = append(p.idle, b)
	p.mu.Unlock()
}

func (p *outputPool) wrap(w http.ResponseWriter) http.ResponseWriter {
	if p == nil {
		return w
	}
	return pooledWriter{ResponseWriter: w, pool: p}
}

type pooledWriter struct {
	http.ResponseWriter
	pool *outputPool
}

func (w pooledWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// ServeContent calls io.CopyN, which selects ReadFrom when available. Hide
// WriterTo and ReaderFrom during the buffered copy so it uses our scratch
// space. On saturation delegate to the usual copy path without waiting.
func (w pooledWriter) ReadFrom(src io.Reader) (int64, error) {
	b := w.pool.take()
	if b == nil {
		return io.Copy(w.ResponseWriter, src)
	}
	defer w.pool.put(b)
	return io.CopyBuffer(struct{ io.Writer }{w.ResponseWriter}, struct{ io.Reader }{src}, b)
}
