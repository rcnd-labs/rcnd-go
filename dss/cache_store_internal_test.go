package dss

// 내부 자료구조(사용 순서 목록, 맵, 만료 힙, 무효화 기록)가 서로 어긋나지 않는지 확인하므로 내부 테스트로 둔다.

import (
	"fmt"
	"math/rand"
	"testing"
	"time"
)

func checkShard[T any](t *testing.T, s *cacheShard[T]) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.items) != s.lru.Len() {
		t.Fatalf("items %d != lru %d", len(s.items), s.lru.Len())
	}
	var sum int64
	withTTL := 0
	for el := s.lru.Front(); el != nil; el = el.Next() {
		e := el.Value.(*cacheEntry[T])
		if s.items[e.key] != e || e.elem != el {
			t.Fatalf("entry %q not linked consistently", e.key)
		}
		sum += e.cost
		if !e.expireAt.IsZero() {
			withTTL++
			if e.heapIdx < 0 || e.heapIdx >= len(s.exp) || s.exp[e.heapIdx] != e {
				t.Fatalf("entry %q has bad heap index %d", e.key, e.heapIdx)
			}
		} else if e.heapIdx != -1 {
			t.Fatalf("entry %q without ttl is in the heap", e.key)
		}
	}
	if sum != s.bytes {
		t.Fatalf("bytes %d != sum of costs %d", s.bytes, sum)
	}
	if s.bytes > s.maxBytes {
		t.Fatalf("bytes %d > max %d", s.bytes, s.maxBytes)
	}
	if withTTL != len(s.exp) {
		t.Fatalf("heap %d != entries with ttl %d", len(s.exp), withTTL)
	}
	for i := 1; i < len(s.exp); i++ { // 힙 성질 : 부모가 자식보다 늦지 않다
		if s.exp[i].expireAt.Before(s.exp[(i-1)/2].expireAt) {
			t.Fatalf("heap order broken at %d", i)
		}
	}
	if len(s.tomb) != s.tombList.Len() || s.tombList.Len() > s.maxTomb {
		t.Fatalf("tombstones: map %d, list %d, max %d", len(s.tomb), s.tombList.Len(), s.maxTomb)
	}
	last := uint64(0)
	for el := s.tombList.Front(); el != nil; el = el.Next() { // 오래된 순서 = seq 오름차순
		tb := el.Value.(*tombstone)
		if s.tomb[tb.key] != el || tb.seq < last || tb.seq > s.seq {
			t.Fatalf("tombstone %q inconsistent", tb.key)
		}
		last = tb.seq
	}
}

func TestCacheStoreInternalInvariantsUnderRandomOps(t *testing.T) {
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	c, err := NewCacheStore(CacheStoreConfig[[]byte]{
		MaxBytes: 600, SizeOf: func(b []byte) int64 { return int64(len(b)) }, EntryOverhead: 4,
		DefaultTTL: 5 * time.Second, Shards: 3, MaxTombstones: 9, Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(1))
	toks := []CacheToken{}
	for i := range 20000 {
		key := fmt.Sprintf("k%d", rng.Intn(40))
		v := make([]byte, rng.Intn(120))
		switch rng.Intn(9) {
		case 0, 1:
			c.Put(key, v, time.Duration(rng.Intn(4))*time.Second-time.Second) // -1s, 0, 1s, 2s
		case 2, 3:
			c.Get(key)
		case 4:
			c.Clear(key)
		case 5:
			toks = append(toks, c.Begin(key))
		case 6:
			if len(toks) > 0 {
				j := rng.Intn(len(toks))
				c.PutIfCurrent(toks[j], v, time.Duration(rng.Intn(3))*time.Second)
			}
		case 7:
			now = now.Add(time.Duration(rng.Intn(1500)) * time.Millisecond)
			c.Sweep()
		default:
			if i%500 == 0 {
				c.ClearAll()
				toks = toks[:0]
			}
		}
		if i%50 == 0 {
			for _, s := range c.shards {
				checkShard(t, s)
			}
		}
	}
	for _, s := range c.shards {
		checkShard(t, s)
	}
}
