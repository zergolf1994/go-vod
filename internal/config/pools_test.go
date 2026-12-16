package config

import (
	"encoding/json"
	"math"
	"testing"
)

func TestPoolValidation(t *testing.T) {
	var p Pools
	if err := json.Unmarshal([]byte(`{"vod_output_buffer_pool":{"size":65536,"count":16},"vod_open_file_thread_pool":8}`), &p); err != nil {
		t.Fatal(err)
	}
	if p.OutputBufferPool.Size != 65536 || p.OutputBufferPool.Count != 16 || p.OpenFileWorkers != 8 {
		t.Fatal("pool values lost")
	}
	for _, valid := range []Pools{{}, p, {OutputBufferPool: OutputBufferPool{4 << 20, 16}, OpenFileWorkers: 4096}, {OutputBufferPool: OutputBufferPool{1, 4096}}} {
		if err := valid.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	for _, invalid := range []Pools{
		{OpenFileWorkers: -1}, {OpenFileWorkers: 4097},
		{OutputBufferPool: OutputBufferPool{0, 1}}, {OutputBufferPool: OutputBufferPool{1, 0}},
		{OutputBufferPool: OutputBufferPool{-1, 1}}, {OutputBufferPool: OutputBufferPool{1, -1}},
		{OutputBufferPool: OutputBufferPool{4 << 20, 17}}, {OutputBufferPool: OutputBufferPool{1, 4097}},
		{OutputBufferPool: OutputBufferPool{4<<20 + 1, 1}}, {OutputBufferPool: OutputBufferPool{math.MaxInt, math.MaxInt}},
	} {
		if err := invalid.Validate(); err == nil {
			t.Errorf("accepted %+v", invalid)
		}
	}
}

func TestPoolJSONConfig(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		valid bool
	}{
		{`{"vod_output_buffer_pool":{"size":65536,"count":16},"vod_open_file_thread_pool":8}`, true},
		{`{"vod_output_buffer_pool":{"size":1}}`, false},
		{`{"vod_output_buffer_pool":{"name":"x","size":1024,"count":1}}`, false},
		{`{"vod_output_buffer_pool":"64k 16"}`, false},
		{`{"vod_open_file_thread_pool":"default"}`, false},
		{`{"vod_open_file_thread_pool":4097}`, false},
	} {
		c := Defaults()
		scope, err := parseScope([]byte(tc.raw))
		if err == nil {
			err = scope.apply(&c)
		}
		if err == nil {
			err = c.Validate()
		}
		if tc.valid != (err == nil) {
			t.Fatalf("%s: %v", tc.raw, err)
		}
		if tc.valid && (c.OpenFileWorkers != 8 || c.OutputBufferPool.Count != 16 || c.OutputBufferPool.Size != 65536) {
			t.Fatal("pool config values were lost")
		}
	}
}
