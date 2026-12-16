package config

import "errors"

// Pools applies to one media engine. Zero values use normal Go file opens and
// the standard library's response copy behavior.
type Pools struct {
	OutputBufferPool OutputBufferPool `json:"vod_output_buffer_pool"`
	OpenFileWorkers  int              `json:"vod_open_file_thread_pool"`
}

type OutputBufferPool struct {
	Size  int `json:"size"`
	Count int `json:"count"`
}

func (p Pools) Validate() error {
	if p.OpenFileWorkers < 0 || p.OpenFileWorkers > 4096 {
		return errors.New("vod_open_file_thread_pool must be 0..4096 concurrent open operations")
	}
	b := p.OutputBufferPool
	if b.Size == 0 && b.Count == 0 {
		return nil
	}
	if b.Size < 1 || b.Size > 4<<20 || b.Count < 1 || b.Count > 4096 {
		return errors.New("vod_output_buffer_pool requires size 1..4194304 bytes and count 1..4096, or both zero")
	}
	if b.Size > (64<<20)/b.Count {
		return errors.New("vod_output_buffer_pool cannot exceed 64 MiB per engine")
	}
	return nil
}
