package cache

// DeleteIf discards only the generation the caller observed. A late read
// failure must not evict a newer entry that reused the same key.
func DeleteIf[V comparable](c *Cache[V], key string, expected V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.items[key]; e != nil && e.Value.(entry[V]).value == expected {
		c.remove(e)
	}
}
