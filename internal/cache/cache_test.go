package cache

import (
	"sync"
	"testing"
	"time"
)

func TestBoundedLRU(t *testing.T) {
	c := New[int](8)
	c.Put("a", 1, 4, 0)
	c.Put("b", 2, 4, 0)
	c.Get("a")
	c.Put("c", 3, 4, 0)
	if _, ok := c.Get("b"); ok {
		t.Fatal("oldest not evicted")
	}
	if s := c.Stats(); s.DataSize != 8 || s.Entries != 2 || s.Evicted != 1 {
		t.Fatalf("%+v", s)
	}
	c.Put("x", 4, 9, 0)
	if _, ok := c.Get("x"); ok {
		t.Fatal("oversize admitted")
	}
	c.Put("expired", 5, 1, time.Nanosecond)
	time.Sleep(time.Millisecond)
	if _, ok := c.Get("expired"); ok {
		t.Fatal("expired value returned")
	}
}
func TestConcurrentCache(t *testing.T) {
	c := New[int](100)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				c.Put("k", j, 1, 0)
				c.Get("k")
				c.Stats()
			}
		}()
	}
	wg.Wait()
}
