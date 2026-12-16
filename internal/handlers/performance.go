package handlers

import (
	"fmt"
	"io"
	"os"
	"sort"
	"sync"
	"time"
)

// The lock keeps the timestamp paired with its maximum across concurrent resets.
type timing struct {
	mu     sync.Mutex
	values measurements
}
type measurements struct{ sum, count, maximum, when int64 }
type timings struct{ resolve, render timing }

func (v *timing) observe(start time.Time) {
	now := time.Now()
	us := now.Sub(start).Microseconds()
	v.mu.Lock()
	defer v.mu.Unlock()
	b := &v.values
	b.sum += us
	b.count++
	if us > b.maximum || b.count == 1 {
		b.maximum = us
		b.when = now.Unix()
	}
}
func (v *timing) snapshot(reset bool) measurements {
	v.mu.Lock()
	defer v.mu.Unlock()
	b := v.values
	if reset {
		v.values = measurements{}
	}
	return b
}

// bindZone is only called at startup, before the route table is published.
func (s *Server) bindZone(zones map[string]*timings) {
	s.zones = zones
	s.perf = nil
	name := s.Engine.Config.PerfZone
	if name == "" || name == "off" {
		return
	}
	if zones[name] == nil {
		zones[name] = &timings{}
	}
	s.perf = zones[name]
}
func (s *Server) writeZones(w io.Writer, prom bool) {
	names := make([]string, 0, len(s.zones))
	for name := range s.zones {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		z := s.zones[name]
		if !prom {
			fmt.Fprintf(w, `<zone name="%s">`, name)
		}
		for _, action := range []struct {
			name    string
			counter *timing
		}{{"resolve", &z.resolve}, {"render", &z.render}} {
			v := action.counter.snapshot(false)
			if !prom {
				fmt.Fprintf(w, "<%s>", action.name)
			}
			for _, item := range []struct {
				label string
				value int64
			}{{"sum", v.sum}, {"count", v.count}, {"max", v.maximum}, {"max_time", v.when}, {"max_pid", int64(os.Getpid())}} {
				if prom {
					fmt.Fprintf(w, "vod_perf_counter_%s{action=%q,zone=%q} %d\n", item.label, action.name, name, item.value)
				} else {
					fmt.Fprintf(w, "<%s>%d</%s>", item.label, item.value, item.label)
				}
			}
			if !prom {
				fmt.Fprintf(w, "</%s>", action.name)
			}
		}
		if !prom {
			fmt.Fprint(w, "</zone>")
		}
	}
}
