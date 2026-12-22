package dss_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/rcnd-labs/rcnd-go/dss"
)

func TestLRUCacheStore_PutGet(t *testing.T) {
	c := dss.NewLRUCacheStore[int](2)

	if _, ok := c.Get("a"); ok {
		t.Fatalf("empty cache returned a value")
	}

	c.Put("a", 1)
	c.Put("b", 2)
	if got, ok := c.Get("a"); !ok || got != 1 {
		t.Errorf("Get(a) = %v, %v, want 1, true", got, ok)
	}
	if got, ok := c.Get("b"); !ok || got != 2 {
		t.Errorf("Get(b) = %v, %v, want 2, true", got, ok)
	}
	if c.Len() != 2 || c.Cap() != 2 {
		t.Errorf("Len, Cap = %d, %d, want 2, 2", c.Len(), c.Cap())
	}
}

func TestLRUCacheStore_EvictsLeastRecentlyUsed(t *testing.T) {
	tests := []struct {
		name    string
		steps   func(c *dss.LRUCacheStore[string])
		evicted []string
		kept    []string
	}{
		{
			name: "insertion order",
			steps: func(c *dss.LRUCacheStore[string]) {
				c.Put("a", "1")
				c.Put("b", "2")
				c.Put("c", "3")
			},
			evicted: []string{"a"},
			kept:    []string{"b", "c"},
		},
		{
			name: "Get refreshes recency",
			steps: func(c *dss.LRUCacheStore[string]) {
				c.Put("a", "1")
				c.Put("b", "2")
				c.Get("a")
				c.Put("c", "3")
			},
			evicted: []string{"b"},
			kept:    []string{"a", "c"},
		},
		{
			name: "Put on existing key refreshes recency and overwrites",
			steps: func(c *dss.LRUCacheStore[string]) {
				c.Put("a", "1")
				c.Put("b", "2")
				c.Put("a", "1x")
				c.Put("c", "3")
			},
			evicted: []string{"b"},
			kept:    []string{"a", "c"},
		},
		{
			name: "Contains does not refresh recency",
			steps: func(c *dss.LRUCacheStore[string]) {
				c.Put("a", "1")
				c.Put("b", "2")
				c.Contains("a")
				c.Put("c", "3")
			},
			evicted: []string{"a"},
			kept:    []string{"b", "c"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := dss.NewLRUCacheStore[string](2)
			tt.steps(c)
			for _, k := range tt.evicted {
				if c.Contains(k) {
					t.Errorf("%q should have been evicted", k)
				}
			}
			for _, k := range tt.kept {
				if !c.Contains(k) {
					t.Errorf("%q should have been kept", k)
				}
			}
			if c.Len() != 2 {
				t.Errorf("Len() = %d, want 2", c.Len())
			}
		})
	}
}

func TestLRUCacheStore_OverwriteValue(t *testing.T) {
	c := dss.NewLRUCacheStore[string](2)
	c.Put("a", "old")
	c.Put("a", "new")
	if got, _ := c.Get("a"); got != "new" {
		t.Errorf("Get(a) = %q, want new", got)
	}
	if c.Len() != 1 {
		t.Errorf("Len() = %d, want 1", c.Len())
	}
}

func TestLRUCacheStore_Clear(t *testing.T) {
	c := dss.NewLRUCacheStore[int](3)
	c.Put("a", 1)
	c.Put("b", 2)

	c.Clear("a")
	c.Clear("missing")
	c.Clear("")
	if c.Contains("a") || !c.Contains("b") || c.Len() != 1 {
		t.Errorf("Clear(a) left Len=%d, contains a=%v b=%v", c.Len(), c.Contains("a"), c.Contains("b"))
	}

	c.ClearAll()
	if c.Len() != 0 || c.Contains("b") {
		t.Errorf("ClearAll left Len=%d", c.Len())
	}

	c.Put("x", 9)
	if got, ok := c.Get("x"); !ok || got != 9 {
		t.Errorf("cache unusable after ClearAll: %v, %v", got, ok)
	}
}

func TestLRUCacheStore_InvalidInput(t *testing.T) {
	for _, capacity := range []int{0, -1} {
		c := dss.NewLRUCacheStore[int](capacity)
		c.Put("a", 1)
		if c.Len() != 0 || c.Contains("a") {
			t.Errorf("capacity %d stored an item", capacity)
		}
	}

	c := dss.NewLRUCacheStore[int](1)
	c.Put("", 1)
	if c.Len() != 0 {
		t.Errorf("empty key was stored")
	}
	if _, ok := c.Get(""); ok {
		t.Errorf("Get with empty key returned a value")
	}
}

func TestLRUCacheStore_ZeroValueStored(t *testing.T) {
	c := dss.NewLRUCacheStore[int](1)
	c.Put("z", 0)
	if got, ok := c.Get("z"); !ok || got != 0 {
		t.Errorf("Get(z) = %v, %v, want 0, true (zero value must be distinguishable from a miss)", got, ok)
	}
}

func TestLRUCacheStore_Concurrent(t *testing.T) {
	c := dss.NewLRUCacheStore[int](8)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := range 500 {
				k := fmt.Sprintf("k%d", (g*31+i)%20)
				c.Put(k, i)
				c.Get(k)
				c.Contains(k)
				if i%97 == 0 {
					c.Clear(k)
				}
			}
		}(g)
	}
	wg.Wait()
	if c.Len() > c.Cap() {
		t.Errorf("Len() = %d exceeds Cap() = %d", c.Len(), c.Cap())
	}
}
