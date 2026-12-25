package dss

import (
	"container/heap"
	"container/list"
	"errors"
	"hash/maphash"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultEntryOverhead = 64
	defaultMaxTombstones = 4096
)

// CacheStoreConfig : CacheStore 의 설정
type CacheStoreConfig[T any] struct {
	// MaxBytes : 저장소 전체의 크기 상한(바이트). 1 이상이어야 한다.
	MaxBytes int64
	// SizeOf : 값 하나의 크기(바이트). 필수. 음수를 돌려주면 0 으로 센다. 잠금 밖에서 호출한다.
	SizeOf func(val T) int64
	// EntryOverhead : 항목마다 더하는 고정 비용(바이트). 항목 비용은 SizeOf(값) + len(키) + EntryOverhead 이다.
	// 0 이면 기본값 64, 음수이면 더하지 않는다. 작은 값을 많이 넣어도 키와 자료구조 비용 때문에 메모리가 상한을 넘지 않게 한다.
	EntryOverhead int64
	// DefaultTTL : Put 의 ttl 이 0 일 때 쓰는 유효기간. 0 이면 만료하지 않는다.
	DefaultTTL time.Duration
	// Shards : 잠금을 나누는 개수. 0 이면 1. 1 이면 잠금 하나로 전역 LRU 와 상한이 정확하다.
	// 늘리면 잠금 경합이 줄지만 상한을 샤드 수로 나눠 샤드마다 따로 관리하므로 근사 LRU 가 되고,
	// 항목 하나의 최대 크기도 MaxBytes/Shards 가 된다. 가장 큰 값보다 MaxBytes/Shards 가 크게 정한다.
	Shards int
	// MaxTombstones : PutIfCurrent 를 위해 무효화 기록을 두는 키의 최대 개수(전체). 0 이면 기본값 4096.
	// 넘으면 오래된 기록부터 버리고, 그 시점 이전에 받은 표(Begin)는 모두 거절한다. 거절이 늘 뿐 옛 값이 들어가지는 않는다.
	MaxTombstones int
	// Now : 현재 시각. 테스트에서 바꾼다. nil 이면 time.Now.
	Now func() time.Time
}

// CacheStoreStats : CacheStore 의 지표
type CacheStoreStats struct {
	Hits        uint64 // Get 이 값을 돌려준 횟수
	Misses      uint64 // Get 이 값을 돌려주지 못한 횟수 (없음, 만료)
	Evictions   uint64 // 공간이 모자라 밀려난 항목 수
	Expirations uint64 // 유효기간이 지나 정리된 항목 수
	Rejections  uint64 // 저장하지 않은 Put 수 (상한 초과, 무효가 된 표)
	Bytes       int64  // 지금 저장된 항목의 비용 합계 (만료분 제외)
	MaxBytes    int64  // 상한
	Items       int    // 지금 저장된 항목 수 (만료분 제외)
}

// CacheToken : 저장소에서 값을 읽기 전에 받는 표. PutIfCurrent 에 넘긴다. 값 타입이며 잠금을 쥐고 있지 않다.
type CacheToken struct {
	owner any
	key   string
	shard int
	seq   uint64
}

// CacheStore : 전체 크기 상한(바이트)과 항목별 유효기간(TTL)을 함께 갖는 캐시 저장소
//   - 항목 비용이 합계 상한(MaxBytes)을 넘으면 가장 오래 사용하지 않은 항목부터 제거. 상한보다 큰 항목 하나는 저장하지 않음
//   - 만료된 항목은 조회되지 않는다. 쓰기와 조회 때마다 만료 시각순으로 정리하므로 크기 계산에 남지 않는다 (백그라운드 고루틴 없음)
//   - 잠금은 샤드마다 하나. 지표 카운터는 atomic 이다.
//   - 저장소에서 읽는 사이에 갱신이나 삭제가 끝났다면 늦게 도착한 옛 값을 넣지 않도록 Begin, PutIfCurrent 를 쓴다
//
// 읽어 와서 채우는 흐름 (쓰는 쪽은 커밋이 끝난 뒤에 Clear 를 부른다)
//
//	if v, ok := c.Get(key); ok { return v }
//	tok := c.Begin(key)                // 저장소를 읽기 전에 받는다
//	v := loadFromStore(key)
//	c.PutIfCurrent(tok, v, ttl)        // tok 이후 같은 키에 Put, Clear, ClearAll 이 있었으면 저장하지 않는다
type CacheStore[T any] struct {
	cfg    CacheStoreConfig[T]
	shards []*cacheShard[T]
	seed   maphash.Seed

	hits, misses, evictions, expirations, rejections atomic.Uint64
}

// cacheEntry : 저장된 항목
type cacheEntry[T any] struct {
	key      string
	val      T
	cost     int64
	expireAt time.Time     // 0 이면 만료 없음
	elem     *list.Element // 사용 순서 목록의 위치
	heapIdx  int           // 만료 힙의 위치. 만료 시각이 없으면 -1
}

// cacheShard : 잠금 하나가 지키는 구간
type cacheShard[T any] struct {
	mu       sync.Mutex
	maxBytes int64
	bytes    int64
	items    map[string]*cacheEntry[T]
	lru      *list.List // 앞쪽이 가장 최근에 사용한 항목
	exp      expHeap[T]

	// PutIfCurrent 용 무효화 기록. seq 는 무효화(Put, Clear, ClearAll)마다 올라간다.
	// 표는 Begin 시점의 seq 를 갖고, 그 뒤에 같은 키가 무효화되었거나(tomb) 하한(floor)보다 낮으면 거절된다.
	seq      uint64
	floor    uint64
	tomb     map[string]*list.Element
	tombList *list.List // 앞쪽이 가장 오래된 기록
	maxTomb  int
}

type tombstone struct {
	key string
	seq uint64
}

// expHeap : 만료 시각이 이른 항목이 앞에 오는 힙
type expHeap[T any] []*cacheEntry[T]

func (h expHeap[T]) Len() int           { return len(h) }
func (h expHeap[T]) Less(i, j int) bool { return h[i].expireAt.Before(h[j].expireAt) }
func (h expHeap[T]) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].heapIdx, h[j].heapIdx = i, j
}
func (h *expHeap[T]) Push(x any) {
	e := x.(*cacheEntry[T])
	e.heapIdx = len(*h)
	*h = append(*h, e)
}
func (h *expHeap[T]) Pop() any {
	old := *h
	n := len(old)
	e := old[n-1]
	old[n-1] = nil
	*h = old[:n-1]
	e.heapIdx = -1
	return e
}

// NewCacheStore : 새로운 CacheStore 객체 생성. 설정이 잘못되었으면 error
func NewCacheStore[T any](cfg CacheStoreConfig[T]) (*CacheStore[T], error) {
	if cfg.MaxBytes < 1 {
		return nil, errors.New("dss: CacheStoreConfig.MaxBytes must be >= 1")
	}
	if cfg.SizeOf == nil {
		return nil, errors.New("dss: CacheStoreConfig.SizeOf is required")
	}
	if cfg.Shards < 0 || cfg.MaxTombstones < 0 || cfg.DefaultTTL < 0 {
		return nil, errors.New("dss: CacheStoreConfig.Shards, MaxTombstones and DefaultTTL must not be negative")
	}
	if cfg.Shards == 0 {
		cfg.Shards = 1
	}
	if cfg.MaxTombstones == 0 {
		cfg.MaxTombstones = defaultMaxTombstones
	}
	if cfg.EntryOverhead == 0 {
		cfg.EntryOverhead = defaultEntryOverhead
	} else if cfg.EntryOverhead < 0 {
		cfg.EntryOverhead = 0
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	perShard := cfg.MaxBytes / int64(cfg.Shards)
	if perShard < 1 {
		return nil, errors.New("dss: CacheStoreConfig.MaxBytes is smaller than Shards")
	}

	c := &CacheStore[T]{cfg: cfg, seed: maphash.MakeSeed(), shards: make([]*cacheShard[T], cfg.Shards)}
	maxTomb := max(1, cfg.MaxTombstones/cfg.Shards)
	for i := range c.shards {
		c.shards[i] = &cacheShard[T]{
			maxBytes: perShard,
			items:    map[string]*cacheEntry[T]{},
			lru:      list.New(),
			tomb:     map[string]*list.Element{},
			tombList: list.New(),
			maxTomb:  maxTomb,
		}
	}
	return c, nil
}

func (c *CacheStore[T]) shardIndex(key string) int {
	if len(c.shards) == 1 {
		return 0
	}
	return int(maphash.String(c.seed, key) % uint64(len(c.shards)))
}

// cost : 항목 하나의 비용
func (c *CacheStore[T]) cost(key string, val T) int64 {
	n := max(c.cfg.SizeOf(val), 0)
	return n + int64(len(key)) + c.cfg.EntryOverhead
}

// expiry : ttl 을 만료 시각으로 바꾼다. ttl 이 0 이면 DefaultTTL, 그래도 0 이면 만료 없음(zero Time).
func (c *CacheStore[T]) expiry(ttl time.Duration, now time.Time) time.Time {
	if ttl == 0 {
		ttl = c.cfg.DefaultTTL
	}
	if ttl <= 0 {
		return time.Time{}
	}
	return now.Add(ttl)
}

// Get : 'Key' 기준으로 값 조회. 만료된 항목은 조회되지 않는다. 조회된 항목은 가장 최근에 사용한 항목이 된다.
func (c *CacheStore[T]) Get(key string) (T, bool) {
	var zero T
	if len(key) == 0 {
		c.misses.Add(1)
		return zero, false
	}
	now := c.cfg.Now()
	s := c.shards[c.shardIndex(key)]

	s.mu.Lock()
	c.purgeExpired(s, now)
	e, ok := s.items[key]
	if !ok {
		s.mu.Unlock()
		c.misses.Add(1)
		return zero, false
	}
	s.lru.MoveToFront(e.elem)
	v := e.val
	s.mu.Unlock()

	c.hits.Add(1)
	return v, true
}

// Put : 값을 저장한다. 같은 Key 가 있으면 덮어쓴다. 저장했으면 true.
//   - ttl : 0 이면 DefaultTTL(그것도 0 이면 만료 없음), 음수이면 저장하지 않고 기존 값만 지운다.
//   - 항목 비용이 상한(샤드를 쓰면 샤드 몫)보다 크면 저장하지 않고 false. 이때도 같은 Key 의 기존 값은 지운다. (옛 값이 남지 않게)
//   - 같은 Key 에 대해 이전에 받은 표(Begin)를 모두 무효로 만든다.
func (c *CacheStore[T]) Put(key string, val T, ttl time.Duration) bool {
	if len(key) == 0 {
		return false
	}
	cost := c.cost(key, val)
	now := c.cfg.Now()
	s := c.shards[c.shardIndex(key)]

	s.mu.Lock()
	defer s.mu.Unlock()

	c.invalidate(s, key)
	if ttl < 0 {
		c.remove(s, key)
		return false
	}
	return c.store(s, key, val, cost, c.expiry(ttl, now), now)
}

// Begin : 저장소에서 값을 읽기 전에 표를 받는다. 읽은 값은 PutIfCurrent 로 넣는다.
// 표를 받은 뒤 같은 Key 에 Put, Clear, ClearAll 이 있으면 그 표로는 저장되지 않는다.
// 읽기 전에 받아야 한다. (쓰는 쪽이 커밋을 끝낸 뒤 Clear 하므로, 읽기 전에 받은 표는 읽은 값이 옛 값이면 반드시 무효가 된다)
func (c *CacheStore[T]) Begin(key string) CacheToken {
	idx := c.shardIndex(key)
	s := c.shards[idx]

	s.mu.Lock()
	seq := s.seq
	s.mu.Unlock()

	return CacheToken{owner: c, key: key, shard: idx, seq: seq}
}

// PutIfCurrent : tok 를 받은 뒤 같은 Key 가 무효화되지 않았을 때만 저장한다. 저장했으면 true.
//   - ttl : Put 과 같은 규칙이다. 음수이면 아무것도 하지 않고 false.
//   - 성공한 PutIfCurrent 는 다른 표를 무효로 만들지 않는다. 무효화는 Put, Clear, ClearAll 만 한다.
//   - 이 저장소에서 받은 표가 아니거나 Key 가 비어 있으면 false.
func (c *CacheStore[T]) PutIfCurrent(tok CacheToken, val T, ttl time.Duration) bool {
	if tok.owner != any(c) || len(tok.key) == 0 || ttl < 0 {
		return false
	}
	cost := c.cost(tok.key, val)
	now := c.cfg.Now()
	s := c.shards[tok.shard]

	s.mu.Lock()
	defer s.mu.Unlock()

	if tok.seq < s.floor {
		c.rejections.Add(1)
		return false
	}
	if el, ok := s.tomb[tok.key]; ok && el.Value.(*tombstone).seq > tok.seq {
		c.rejections.Add(1)
		return false
	}
	return c.store(s, tok.key, val, cost, c.expiry(ttl, now), now)
}

// Clear : 특정 항목을 Key 를 기준으로 삭제. 같은 Key 에 대해 이전에 받은 표(Begin)를 모두 무효로 만든다.
func (c *CacheStore[T]) Clear(key string) {
	if len(key) == 0 {
		return
	}
	s := c.shards[c.shardIndex(key)]

	s.mu.Lock()
	defer s.mu.Unlock()

	c.invalidate(s, key)
	c.remove(s, key)
}

// ClearAll : 저장된 모든 항목을 삭제한다. 이전에 받은 모든 표(Begin)를 무효로 만든다.
func (c *CacheStore[T]) ClearAll() {
	for _, s := range c.shards {
		s.mu.Lock()
		s.items = map[string]*cacheEntry[T]{}
		s.lru.Init()
		s.exp = nil
		s.bytes = 0
		s.seq++
		s.floor = s.seq
		s.tomb = map[string]*list.Element{}
		s.tombList.Init()
		s.mu.Unlock()
	}
}

// Sweep : 유효기간이 지난 항목을 모두 정리하고 정리한 수를 돌려준다. 조회와 저장 때 이미 정리하므로 필수는 아니다.
func (c *CacheStore[T]) Sweep() int {
	now := c.cfg.Now()
	n := 0
	for _, s := range c.shards {
		s.mu.Lock()
		n += c.purgeExpired(s, now)
		s.mu.Unlock()
	}
	return n
}

// Len : 저장된 항목의 수 조회 (만료된 항목 제외)
func (c *CacheStore[T]) Len() int {
	return c.Stats().Items
}

// Cap : 크기 상한(바이트) 조회
func (c *CacheStore[T]) Cap() int64 {
	return c.cfg.MaxBytes
}

// Stats : 지표 조회. 만료된 항목을 먼저 정리한 뒤의 바이트 수와 항목 수를 돌려준다.
func (c *CacheStore[T]) Stats() CacheStoreStats {
	now := c.cfg.Now()
	st := CacheStoreStats{MaxBytes: c.cfg.MaxBytes}
	for _, s := range c.shards {
		s.mu.Lock()
		c.purgeExpired(s, now)
		st.Bytes += s.bytes
		st.Items += len(s.items)
		s.mu.Unlock()
	}
	st.Hits = c.hits.Load()
	st.Misses = c.misses.Load()
	st.Evictions = c.evictions.Load()
	st.Expirations = c.expirations.Load()
	st.Rejections = c.rejections.Load()
	return st
}

// ---------------------------------------------------------------------------
// 아래는 s.mu 를 잡은 상태에서만 부른다.
// ---------------------------------------------------------------------------

// store : 항목을 저장한다. 같은 Key 의 기존 항목은 먼저 지운다. 비용이 샤드 상한보다 크면 저장하지 않는다.
func (c *CacheStore[T]) store(s *cacheShard[T], key string, val T, cost int64, expireAt, now time.Time) bool {
	c.remove(s, key)
	if cost > s.maxBytes {
		c.rejections.Add(1)
		return false
	}
	c.purgeExpired(s, now)

	e := &cacheEntry[T]{key: key, val: val, cost: cost, expireAt: expireAt, heapIdx: -1}
	e.elem = s.lru.PushFront(e)
	s.items[key] = e
	s.bytes += cost
	if !expireAt.IsZero() {
		heap.Push(&s.exp, e)
	}

	for s.bytes > s.maxBytes {
		oldest := s.lru.Back()
		if oldest == nil || oldest == e.elem {
			break
		}
		c.detach(s, oldest.Value.(*cacheEntry[T]))
		c.evictions.Add(1)
	}
	return true
}

// remove : Key 의 항목을 지운다. (지표에는 세지 않는다)
func (c *CacheStore[T]) remove(s *cacheShard[T], key string) {
	if e, ok := s.items[key]; ok {
		c.detach(s, e)
	}
}

// detach : 항목을 목록, 맵, 만료 힙에서 빼고 크기 합계를 줄인다.
func (c *CacheStore[T]) detach(s *cacheShard[T], e *cacheEntry[T]) {
	s.lru.Remove(e.elem)
	delete(s.items, e.key)
	s.bytes -= e.cost
	if e.heapIdx >= 0 {
		heap.Remove(&s.exp, e.heapIdx)
	}
}

// purgeExpired : 유효기간이 지난 항목을 정리하고 정리한 수를 돌려준다.
func (c *CacheStore[T]) purgeExpired(s *cacheShard[T], now time.Time) int {
	n := 0
	for len(s.exp) > 0 && !s.exp[0].expireAt.After(now) {
		c.detach(s, s.exp[0])
		c.expirations.Add(1)
		n++
	}
	return n
}

// invalidate : Key 의 이전 표를 모두 무효로 만든다. 기록은 maxTomb 개까지만 두고, 넘으면 오래된 기록을 버리며 하한을 올린다.
func (c *CacheStore[T]) invalidate(s *cacheShard[T], key string) {
	s.seq++
	if el, ok := s.tomb[key]; ok {
		el.Value.(*tombstone).seq = s.seq
		s.tombList.MoveToBack(el)
		return
	}
	s.tomb[key] = s.tombList.PushBack(&tombstone{key: key, seq: s.seq})
	for s.tombList.Len() > s.maxTomb {
		old := s.tombList.Front()
		t := old.Value.(*tombstone)
		s.floor = max(s.floor, t.seq)
		delete(s.tomb, t.key)
		s.tombList.Remove(old)
	}
}
