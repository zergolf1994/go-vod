package handlers

import (
	"context"
	"fmt"
	"io"
	"runtime/metrics"
	"time"
)

// All mounts share these slots. Bound waiting requests too, since players
// often abandon multiple outstanding ranges while the seek bar is dragged.
func newRequestStats(n int) *requestStats {
	n = max(1, n)
	return &requestStats{slots: make(chan struct{}, n), queue: make(chan struct{}, 2*n)}
}

func (s *requestStats) acquire(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case s.slots <- struct{}{}:
		return true
	default:
	}
	select {
	case s.queue <- struct{}{}:
		defer func() { <-s.queue }()
	default:
		return false
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return false
	case s.slots <- struct{}{}:
		if ctx.Err() != nil {
			s.release()
			return false
		}
		return true
	}
}
func (s *requestStats) release() { <-s.slots }

func (s *requestStats) resourceMetrics(w io.Writer) {
	samples := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/gc/gomemlimit:bytes"}, {Name: "/sched/goroutines:goroutines"}}
	metrics.Read(samples)
	fmt.Fprintf(w, "go_vod_active_requests %d\ngo_vod_queued_requests %d\ngo_vod_rejected_requests_total %d\ngo_vod_heap_bytes %d\ngo_vod_memory_limit_bytes %d\ngo_vod_goroutines %d\n", len(s.slots), len(s.queue), s.rejected.Load(), samples[0].Value.Uint64(), samples[1].Value.Uint64(), samples[2].Value.Uint64())
}
