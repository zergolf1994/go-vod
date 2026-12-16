package cache

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestGetSliding(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const ttl = 5 * time.Minute
		c := New[int](3)
		c.Put("active", 1, 1, ttl)
		c.Put("fixed", 2, 1, ttl)
		c.Put("permanent", 3, 1, 0)
		time.Sleep(4 * time.Minute)
		if v, ok := c.GetSliding("active", ttl); !ok || v != 1 {
			t.Fatal("live entry missed")
		}
		if _, ok := c.Get("fixed"); !ok {
			t.Fatal("ordinary access missed")
		}
		if _, ok := c.GetSliding("permanent", ttl); !ok {
			t.Fatal("permanent entry missed")
		}
		time.Sleep(time.Minute)
		if _, ok := c.GetSliding("fixed", ttl); ok {
			t.Fatal("ordinary access extended TTL or expired entry was revived")
		}
		if _, ok := c.Get("active"); !ok {
			t.Fatal("sliding access did not extend TTL")
		}
		time.Sleep(4 * time.Minute)
		if _, ok := c.GetSliding("active", ttl); ok {
			t.Fatal("entry survived a full idle interval")
		}
		if _, ok := c.Get("permanent"); !ok {
			t.Fatal("permanent entry gained an expiration")
		}
	})
}
