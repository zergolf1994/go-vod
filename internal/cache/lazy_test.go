package cache

import "testing"

func TestLazyAdmission(t *testing.T) {
	c := New[int](8)
	calls := 0
	create := func() int {
		calls++
		// Factories can run for a long time. They must not hold the LRU lock.
		_ = c.Stats()
		return 41
	}
	c.PutLazy("one", 8, 0, create)
	c.PutLazy("one", 9, 0, create)
	c.PutLazy("negative", -1, 0, create)
	disabled := New[int](0)
	disabled.PutLazy("disabled", 1, 0, create)
	if calls != 1 {
		t.Fatalf("created %d values for one admitted item", calls)
	}
	if v, ok := c.Get("one"); !ok || v != 41 {
		t.Fatal("rejected replacement displaced the current value")
	}
	if s := c.Stats(); s.StoreOK != 1 || s.StoreErr != 2 || s.DataSize != 8 || s.Entries != 1 {
		t.Fatalf("unexpected stats: %+v", s)
	}
	if s := disabled.Stats(); s.StoreErr != 1 || s.Entries != 0 {
		t.Fatalf("disabled cache admitted item: %+v", s)
	}
}
