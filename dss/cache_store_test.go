package dss_test

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rcnd-labs/rcnd-go/dss"
)

type fakeNow struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeNow() *fakeNow { return &fakeNow{t: time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)} }
func (f *fakeNow) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}
func (f *fakeNow) Add(d time.Duration) {
	f.mu.Lock()
	f.t = f.t.Add(d)
	f.mu.Unlock()
}

func sizeOfBytes(b []byte) int64 { return int64(len(b)) }

// newCache : 비용을 "값 길이 + 키 길이" 로 단순하게 만든다. (EntryOverhead 음수 = 0)
func newCache(t *testing.T, maxBytes int64, mod ...func(*dss.CacheStoreConfig[[]byte])) *dss.CacheStore[[]byte] {
	t.Helper()
	cfg := dss.CacheStoreConfig[[]byte]{MaxBytes: maxBytes, SizeOf: sizeOfBytes, EntryOverhead: -1}
	for _, m := range mod {
		m(&cfg)
	}
	c, err := dss.NewCacheStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func val(n int) []byte { return []byte(strings.Repeat("v", n)) }

func TestCacheStoreConfigValidation(t *testing.T) {
	for name, cfg := range map[string]dss.CacheStoreConfig[[]byte]{
		"no max":         {SizeOf: sizeOfBytes},
		"no sizeof":      {MaxBytes: 10},
		"neg shards":     {MaxBytes: 10, SizeOf: sizeOfBytes, Shards: -1},
		"neg tombstones": {MaxBytes: 10, SizeOf: sizeOfBytes, MaxTombstones: -1},
		"neg ttl":        {MaxBytes: 10, SizeOf: sizeOfBytes, DefaultTTL: -time.Second},
		"shards > bytes": {MaxBytes: 3, SizeOf: sizeOfBytes, Shards: 4},
	} {
		if _, err := dss.NewCacheStore(cfg); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	c, err := dss.NewCacheStore(dss.CacheStoreConfig[[]byte]{MaxBytes: 10, SizeOf: sizeOfBytes})
	if err != nil || c.Cap() != 10 {
		t.Fatalf("defaults: %v, cap %d", err, c.Cap())
	}
}

func TestCacheStoreGetPutAndStats(t *testing.T) {
	c := newCache(t, 100)
	if _, ok := c.Get("a"); ok {
		t.Fatal("empty cache hit")
	}
	if !c.Put("a", val(9), 0) { // 비용 9 + 1
		t.Fatal("put failed")
	}
	got, ok := c.Get("a")
	if !ok || len(got) != 9 {
		t.Fatalf("get = %v, %v", got, ok)
	}
	c.Get("zz")
	st := c.Stats()
	if st.Hits != 1 || st.Misses != 2 || st.Bytes != 10 || st.Items != 1 || st.MaxBytes != 100 || c.Len() != 1 {
		t.Fatalf("stats = %+v", st)
	}
	if c.Put("", val(1), 0) {
		t.Fatal("empty key must not be stored")
	}
}

func TestCacheStoreCostIncludesKeyAndOverhead(t *testing.T) {
	c := newCache(t, 1000, func(cfg *dss.CacheStoreConfig[[]byte]) { cfg.EntryOverhead = 0 }) // 기본 64
	c.Put("key", val(10), 0)
	if b := c.Stats().Bytes; b != 10+3+64 {
		t.Fatalf("bytes = %d, want 77", b)
	}
	c2 := newCache(t, 1000, func(cfg *dss.CacheStoreConfig[[]byte]) { cfg.EntryOverhead = 8 })
	c2.Put("key", val(10), 0)
	if b := c2.Stats().Bytes; b != 21 {
		t.Fatalf("bytes = %d, want 21", b)
	}
	c3 := newCache(t, 1000) // 음수 : 더하지 않는다
	c3.Put("key", val(10), 0)
	if b := c3.Stats().Bytes; b != 13 {
		t.Fatalf("bytes = %d, want 13", b)
	}
	// 1 바이트 값을 많이 넣어도 키와 고정 비용 때문에 상한을 넘지 않는다.
	c4 := newCache(t, 6400, func(cfg *dss.CacheStoreConfig[[]byte]) { cfg.EntryOverhead = 0 })
	for i := range 1000 {
		c4.Put(fmt.Sprintf("k%04d", i), val(1), 0)
	}
	if st := c4.Stats(); st.Bytes > 6400 || st.Items > 6400/(1+5+64) {
		t.Fatalf("stats = %+v", st)
	}
}

func TestCacheStoreEvictsLeastRecentlyUsedByBytes(t *testing.T) {
	c := newCache(t, 30)
	c.Put("a", val(9), 0) // 10
	c.Put("b", val(9), 0) // 20
	c.Put("c", val(9), 0) // 30
	c.Get("a")            // a 가 최근. 오래된 순서: b, c, a
	c.Put("d", val(9), 0) // 40 > 30 : b 제거
	for k, want := range map[string]bool{"a": true, "b": false, "c": true, "d": true} {
		if _, ok := c.Get(k); ok != want {
			t.Fatalf("%s present = %v, want %v", k, ok, want)
		}
	}
	// 큰 항목 하나가 여러 작은 항목을 밀어낸다.
	c.Put("e", val(24), 0) // 25 : 30 안에 들려면 나머지를 비워야 한다
	st := c.Stats()
	if st.Bytes > 30 || st.Evictions < 3 {
		t.Fatalf("stats = %+v", st)
	}
	if _, ok := c.Get("e"); !ok {
		t.Fatal("new item must be kept")
	}
}

func TestCacheStoreOverwriteAdjustsBytes(t *testing.T) {
	c := newCache(t, 100)
	c.Put("a", val(30), 0)
	c.Put("a", val(10), 0)
	if st := c.Stats(); st.Bytes != 11 || st.Items != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestCacheStoreOversizedItemIsRejectedAndRemovesOld(t *testing.T) {
	c := newCache(t, 50)
	c.Put("a", val(5), 0)
	if c.Put("a", val(60), 0) {
		t.Fatal("oversized put must fail")
	}
	if _, ok := c.Get("a"); ok {
		t.Fatal("old value must not remain after an oversized put")
	}
	if st := c.Stats(); st.Rejections != 1 || st.Bytes != 0 {
		t.Fatalf("stats = %+v", st)
	}
	// 정확히 상한인 항목은 들어간다.
	if !c.Put("b", val(49), 0) { // 49 + 1 = 50
		t.Fatal("item equal to the limit must fit")
	}
}

func TestCacheStoreTTL(t *testing.T) {
	clk := newFakeNow()
	c := newCache(t, 100, func(cfg *dss.CacheStoreConfig[[]byte]) { cfg.Now = clk.Now })
	c.Put("a", val(9), time.Minute)
	c.Put("never", val(9), 0) // DefaultTTL 없음 : 만료 없음
	clk.Add(59 * time.Second)
	if _, ok := c.Get("a"); !ok {
		t.Fatal("not expired yet")
	}
	clk.Add(time.Second) // 정확히 만료 시각
	if _, ok := c.Get("a"); ok {
		t.Fatal("expired item must not be returned")
	}
	if _, ok := c.Get("never"); !ok {
		t.Fatal("item without ttl must stay")
	}
	st := c.Stats()
	if st.Expirations != 1 || st.Bytes != 14 || st.Items != 1 { // "never"(키 5 + 값 9)
		t.Fatalf("stats = %+v", st)
	}
}

func TestCacheStoreDefaultTTLAndNegativeTTL(t *testing.T) {
	clk := newFakeNow()
	c := newCache(t, 100, func(cfg *dss.CacheStoreConfig[[]byte]) {
		cfg.Now = clk.Now
		cfg.DefaultTTL = 10 * time.Second
	})
	c.Put("d", val(1), 0)         // DefaultTTL
	c.Put("l", val(1), time.Hour) // 명시한 ttl
	c.Put("x", val(1), time.Hour)
	if c.Put("x", val(1), -time.Second) { // 음수 : 저장하지 않고 기존 값을 지운다
		t.Fatal("negative ttl must not store")
	}
	if _, ok := c.Get("x"); ok {
		t.Fatal("negative ttl must remove the old value")
	}
	clk.Add(11 * time.Second)
	if _, ok := c.Get("d"); ok {
		t.Fatal("default ttl not applied")
	}
	if _, ok := c.Get("l"); !ok {
		t.Fatal("explicit ttl must win")
	}
}

// 만료된 항목이 크기 계산에 남아 살아 있는 항목을 밀어내지 않는다.
func TestCacheStoreExpiredItemsDoNotEvictLiveOnes(t *testing.T) {
	clk := newFakeNow()
	c := newCache(t, 30, func(cfg *dss.CacheStoreConfig[[]byte]) { cfg.Now = clk.Now })
	c.Put("live", val(5), 0)         // 9, 만료 없음
	c.Put("e1", val(5), time.Second) // 7
	c.Put("e2", val(5), time.Second) // 7, 합계 23
	clk.Add(2 * time.Second)         // e1, e2 만료 (아직 조회하지 않음)
	c.Put("new", val(5), 0)          // 8. 만료분(14)을 먼저 정리하지 않으면 31 > 30 이라 live 가 밀려난다
	if _, ok := c.Get("live"); !ok {
		t.Fatal("live item evicted although expired items were occupying space")
	}
	if st := c.Stats(); st.Evictions != 0 || st.Expirations != 2 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestCacheStoreSweepAndStatsPurgeExpired(t *testing.T) {
	clk := newFakeNow()
	c := newCache(t, 1000, func(cfg *dss.CacheStoreConfig[[]byte]) { cfg.Now = clk.Now; cfg.Shards = 4 })
	for i := range 20 {
		c.Put(fmt.Sprintf("k%d", i), val(5), time.Second)
	}
	c.Put("keep", val(5), 0)
	clk.Add(time.Minute)
	if n := c.Sweep(); n != 20 {
		t.Fatalf("sweep = %d, want 20", n)
	}
	if c.Sweep() != 0 {
		t.Fatal("second sweep must find nothing")
	}
	if c.Len() != 1 {
		t.Fatalf("len = %d", c.Len())
	}
}

func TestCacheStoreClear(t *testing.T) {
	c := newCache(t, 100)
	c.Put("a", val(5), 0)
	c.Put("b", val(5), 0)
	c.Clear("a")
	c.Clear("zz")
	c.Clear("")
	if _, ok := c.Get("a"); ok {
		t.Fatal("a must be gone")
	}
	if st := c.Stats(); st.Items != 1 || st.Bytes != 6 || st.Evictions != 0 {
		t.Fatalf("stats = %+v", st)
	}
	c.ClearAll()
	if st := c.Stats(); st.Items != 0 || st.Bytes != 0 {
		t.Fatalf("after ClearAll: %+v", st)
	}
	if !c.Put("c", val(5), 0) {
		t.Fatal("must work after ClearAll")
	}
}

// ---------------------------------------------------------------------------
// Begin, PutIfCurrent
// ---------------------------------------------------------------------------

func TestPutIfCurrentStoresWhenNothingChanged(t *testing.T) {
	c := newCache(t, 100)
	tok := c.Begin("a")
	if !c.PutIfCurrent(tok, val(5), 0) {
		t.Fatal("must store")
	}
	if v, ok := c.Get("a"); !ok || len(v) != 5 {
		t.Fatalf("get = %v, %v", v, ok)
	}
	// 같은 표를 다시 써도 된다. (무효화가 없었으므로)
	if !c.PutIfCurrent(tok, val(6), 0) {
		t.Fatal("token stays valid until the key is invalidated")
	}
}

func TestPutIfCurrentRejectedAfterInvalidation(t *testing.T) {
	for name, invalidate := range map[string]func(c *dss.CacheStore[[]byte]){
		"Put":               func(c *dss.CacheStore[[]byte]) { c.Put("a", val(1), 0) },
		"Put oversized":     func(c *dss.CacheStore[[]byte]) { c.Put("a", val(500), 0) },
		"Put negative ttl":  func(c *dss.CacheStore[[]byte]) { c.Put("a", val(1), -1) },
		"Clear":             func(c *dss.CacheStore[[]byte]) { c.Clear("a") },
		"ClearAll":          func(c *dss.CacheStore[[]byte]) { c.ClearAll() },
		"Clear then re-Put": func(c *dss.CacheStore[[]byte]) { c.Clear("a"); c.Put("a", val(1), 0) },
	} {
		c := newCache(t, 100, func(cfg *dss.CacheStoreConfig[[]byte]) { cfg.Shards = 2 })
		tok := c.Begin("a")
		invalidate(c)
		if c.PutIfCurrent(tok, val(5), 0) {
			t.Errorf("%s: stale put must be rejected", name)
		}
	}
}

// 삭제된 뒤 늦게 도착한 옛 값 : 비교할 기존 값이 없어도 거절된다.
func TestPutIfCurrentRejectsLateValueAfterDelete(t *testing.T) {
	c := newCache(t, 100)
	tok := c.Begin("a") // 읽기 시작
	c.Clear("a")        // 그 사이 갱신이 끝나고 Clear
	if c.PutIfCurrent(tok, val(5), 0) {
		t.Fatal("late old value must be rejected")
	}
	if _, ok := c.Get("a"); ok {
		t.Fatal("rejected value must not appear")
	}
	if c.Stats().Rejections != 1 {
		t.Fatalf("stats = %+v", c.Stats())
	}
	// 무효화 뒤에 받은 표는 유효하다.
	tok2 := c.Begin("a")
	if !c.PutIfCurrent(tok2, val(5), 0) {
		t.Fatal("token taken after the invalidation must work")
	}
}

func TestPutIfCurrentDoesNotInvalidateOtherTokensOrKeys(t *testing.T) {
	c := newCache(t, 100)
	t1, t2, other := c.Begin("a"), c.Begin("a"), c.Begin("b")
	if !c.PutIfCurrent(t1, val(5), 0) {
		t.Fatal("t1")
	}
	if !c.PutIfCurrent(t2, val(5), 0) { // 성공한 PutIfCurrent 는 같은 키의 다른 표를 무효로 만들지 않는다
		t.Fatal("t2 must stay valid after a successful PutIfCurrent")
	}
	c.Clear("a")
	if !c.PutIfCurrent(other, val(5), 0) { // 다른 키의 무효화는 영향이 없다
		t.Fatal("other key's token must stay valid")
	}
}

func TestPutIfCurrentTTLRules(t *testing.T) {
	clk := newFakeNow()
	c := newCache(t, 100, func(cfg *dss.CacheStoreConfig[[]byte]) {
		cfg.Now = clk.Now
		cfg.DefaultTTL = 10 * time.Second
	})
	if !c.PutIfCurrent(c.Begin("d"), val(1), 0) { // DefaultTTL
		t.Fatal("d")
	}
	if !c.PutIfCurrent(c.Begin("l"), val(1), time.Hour) {
		t.Fatal("l")
	}
	c.Put("x", val(1), 0)
	if c.PutIfCurrent(c.Begin("x"), val(1), -time.Second) { // 음수 : 저장하지 않는다. 기존 값은 그대로.
		t.Fatal("negative ttl must not store")
	}
	if _, ok := c.Get("x"); !ok {
		t.Fatal("negative ttl PutIfCurrent must not touch the existing value")
	}
	clk.Add(11 * time.Second)
	if _, ok := c.Get("d"); ok {
		t.Fatal("default ttl not applied")
	}
	if _, ok := c.Get("l"); !ok {
		t.Fatal("explicit ttl must win")
	}
}

func TestPutIfCurrentOversizedAndForeignToken(t *testing.T) {
	c := newCache(t, 50)
	if c.PutIfCurrent(c.Begin("a"), val(60), 0) {
		t.Fatal("oversized")
	}
	other := newCache(t, 50)
	if c.PutIfCurrent(other.Begin("a"), val(5), 0) {
		t.Fatal("token from another store must be rejected")
	}
	if c.PutIfCurrent(dss.CacheToken{}, val(5), 0) {
		t.Fatal("zero token must be rejected")
	}
	if c.PutIfCurrent(c.Begin(""), val(5), 0) {
		t.Fatal("empty key")
	}
}

// 무효화 기록이 넘치면 오래된 기록을 버리는 대신 그 이전에 받은 표를 모두 거절한다. 옛 값은 들어가지 않는다.
func TestPutIfCurrentTombstoneOverflowIsConservative(t *testing.T) {
	c := newCache(t, 10000, func(cfg *dss.CacheStoreConfig[[]byte]) { cfg.MaxTombstones = 4 })
	old := c.Begin("victim")
	c.Clear("victim")
	untouched := c.Begin("untouched") // 이 키는 무효화된 적이 없지만 기록 하한보다 앞선 표이다.
	for i := range 10 {               // 기록을 넘치게 한다.
		c.Clear(fmt.Sprintf("other%d", i))
	}
	if c.PutIfCurrent(old, val(5), 0) {
		t.Fatal("stale token must be rejected even after its tombstone was dropped")
	}
	if c.PutIfCurrent(untouched, val(5), 0) {
		t.Log("conservative rejection did not apply to this token") // 거절하지 않아도 틀리지는 않다
	}
	fresh := c.Begin("victim")
	if !c.PutIfCurrent(fresh, val(5), 0) {
		t.Fatal("token taken after the overflow must work")
	}
}

// 쓰는 쪽이 v++ 하고 Clear 한 뒤에 돌아온 값(committed)보다 오래된 값은 어느 시점에도 조회되지 않아야 한다.
func TestPutIfCurrentNeverServesValueOlderThanCommittedClear(t *testing.T) {
	c, err := dss.NewCacheStore(dss.CacheStoreConfig[int]{
		MaxBytes: 1 << 20, SizeOf: func(int) int64 { return 8 }, Shards: 4, MaxTombstones: 8, // 기록이 자주 넘치게
	})
	if err != nil {
		t.Fatal(err)
	}
	const keys = 4
	var version [keys]atomic.Int64   // 저장소(원본)의 값
	var committed [keys]atomic.Int64 // 쓰기가 끝나고 Clear 까지 반환한 값

	var wg sync.WaitGroup
	stop := make(chan struct{})
	var bad atomic.Int64

	for k := range keys { // 쓰는 쪽
		wg.Go(func() {
			key := fmt.Sprintf("k%d", k)
			for range 3000 {
				v := version[k].Add(1) // 커밋
				c.Clear(key)           // 커밋이 끝난 뒤 Clear
				committed[k].Store(v)
			}
		})
	}
	for range 8 { // 읽고 채우는 쪽
		wg.Go(func() {
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				k := i % keys
				key := fmt.Sprintf("k%d", k)
				floor := committed[k].Load()
				if v, ok := c.Get(key); ok {
					if int64(v) < floor {
						bad.Add(1)
					}
					continue
				}
				tok := c.Begin(key)    // 읽기 전에
				v := version[k].Load() // 저장소 읽기
				c.PutIfCurrent(tok, int(v), 0)
			}
		})
	}

	done := make(chan struct{})
	go func() {
		// 쓰는 쪽 4 개가 끝나면 읽는 쪽을 멈춘다.
		for {
			finished := true
			for k := range keys {
				if committed[k].Load() < 3000 {
					finished = false
				}
			}
			if finished {
				close(stop)
				close(done)
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	<-done
	wg.Wait()
	if n := bad.Load(); n != 0 {
		t.Fatalf("served %d values older than a committed Clear", n)
	}
}

// ---------------------------------------------------------------------------
// 동시성, 샤드
// ---------------------------------------------------------------------------

func TestCacheStoreShardsKeepGlobalLimitAndConsistency(t *testing.T) {
	clk := newFakeNow()
	const maxBytes = 4000
	c := newCache(t, maxBytes, func(cfg *dss.CacheStoreConfig[[]byte]) { cfg.Shards = 8; cfg.Now = clk.Now })

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for i := range 2000 {
				key := fmt.Sprintf("k%d", (g*7+i)%300)
				switch i % 5 {
				case 0:
					c.Put(key, val(1+i%40), time.Duration(i%3)*time.Second)
				case 1:
					c.Get(key)
				case 2:
					c.Clear(key)
				case 3:
					tok := c.Begin(key)
					c.PutIfCurrent(tok, val(1+i%40), 0)
				default:
					if i%100 == 4 {
						clk.Add(500 * time.Millisecond)
						c.Sweep()
					}
					c.Stats()
				}
			}
		})
	}
	wg.Wait()

	st := c.Stats()
	if st.Bytes > maxBytes || st.Bytes < 0 {
		t.Fatalf("bytes = %d, limit %d", st.Bytes, maxBytes)
	}
	if st.Items != c.Len() {
		t.Fatalf("items %d != len %d", st.Items, c.Len())
	}
	c.ClearAll()
	if st := c.Stats(); st.Bytes != 0 || st.Items != 0 {
		t.Fatalf("after ClearAll: %+v", st)
	}
}

// 샤드를 쓰면 항목 하나는 MaxBytes/Shards 까지만 들어간다.
func TestCacheStoreShardLimitsSingleItem(t *testing.T) {
	c := newCache(t, 100, func(cfg *dss.CacheStoreConfig[[]byte]) { cfg.Shards = 4 }) // 샤드 몫 25
	if c.Put("a", val(30), 0) {
		t.Fatal("item bigger than a shard's share must be rejected")
	}
	if !c.Put("a", val(24), 0) {
		t.Fatal("item within a shard's share must fit")
	}
}

func TestCacheStorePutOverwriteRenewsTTL(t *testing.T) {
	clk := newFakeNow()
	c := newCache(t, 100, func(cfg *dss.CacheStoreConfig[[]byte]) { cfg.Now = clk.Now })
	c.Put("a", val(1), 10*time.Second)
	clk.Add(8 * time.Second)
	c.Put("a", val(1), 10*time.Second) // 덮어쓰면 유효기간도 새로 시작한다
	clk.Add(8 * time.Second)
	if _, ok := c.Get("a"); !ok {
		t.Fatal("overwrite must renew the ttl")
	}
	clk.Add(3 * time.Second)
	if _, ok := c.Get("a"); ok {
		t.Fatal("must expire 10s after the overwrite")
	}
}
