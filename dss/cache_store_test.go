package dss_test

import (
	"sync"
	"testing"
	"time"

	"github.com/rcnd-labs/rcnd-go/dss"
)

// 만료를 확인하는 테스트에서 쓰는 값. 짧은 TTL 로 등록한 뒤 expiryWait 만큼 기다린다.
const (
	shortTTL   = 10 * time.Millisecond
	expiryWait = 30 * time.Millisecond
)

func TestCacheStore_Get(t *testing.T) {
	tests := []struct {
		name  string
		setup func(v *dss.CacheStore[int])
		key   string
		want  *int // nil 이면 조회되지 않아야 한다
	}{
		{"empty key", func(v *dss.CacheStore[int]) { v.Put("a", new(1), time.Hour) }, "", nil},
		{"missing key", func(v *dss.CacheStore[int]) {}, "a", nil},
		{"registered", func(v *dss.CacheStore[int]) { v.Put("a", new(1), time.Hour) }, "a", new(1)},
		{"other key", func(v *dss.CacheStore[int]) { v.Put("a", new(1), time.Hour) }, "b", nil},
		{"overwritten", func(v *dss.CacheStore[int]) {
			v.Put("a", new(1), time.Hour)
			v.Put("a", new(2), time.Hour)
		}, "a", new(2)},
		{"expired", func(v *dss.CacheStore[int]) {
			v.Put("a", new(1), shortTTL)
			time.Sleep(expiryWait)
		}, "a", nil},
		{"zero value kept", func(v *dss.CacheStore[int]) { v.Put("a", new(0), time.Hour) }, "a", new(0)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := dss.NewCacheStore[int]()
			tt.setup(v)
			got := v.Get(tt.key)
			switch {
			case tt.want == nil && got != nil:
				t.Fatalf("Get(%q) = %d, want nil", tt.key, *got)
			case tt.want != nil && got == nil:
				t.Fatalf("Get(%q) = nil, want %d", tt.key, *tt.want)
			case tt.want != nil && *got != *tt.want:
				t.Fatalf("Get(%q) = %d, want %d", tt.key, *got, *tt.want)
			}
		})
	}
}

func TestCacheStore_GetReturnsStoredPointer(t *testing.T) {
	v := dss.NewCacheStore[int]()
	p := new(7)
	v.Put("a", p, time.Hour)
	if got := v.Get("a"); got != p {
		t.Fatalf("Get returned a different pointer: %p, want %p", got, p)
	}
}

func TestCacheStore_Put(t *testing.T) {
	tests := []struct {
		name    string
		key     string
		val     *int
		ttl     time.Duration
		wantLen int
		wantGet *int
	}{
		{"normal", "a", new(1), time.Hour, 1, new(1)},
		{"empty key is ignored", "", new(1), time.Hour, 0, nil},
		{"zero ttl is ignored", "a", new(1), 0, 0, nil},
		{"nil value is not stored", "a", nil, time.Hour, 0, nil},
		// 음수 TTL 은 이미 만료된 항목으로 저장되어 조회되지 않는다(GC 전까지 개수에는 포함).
		{"negative ttl is expired", "a", new(1), -time.Second, 1, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := dss.NewCacheStore[int]()
			v.Put(tt.key, tt.val, tt.ttl)
			if got := v.Len(); got != tt.wantLen {
				t.Fatalf("Len() = %d, want %d", got, tt.wantLen)
			}
			got := v.Get(tt.key)
			if (got == nil) != (tt.wantGet == nil) || (got != nil && *got != *tt.wantGet) {
				t.Fatalf("Get(%q) = %v, want %v", tt.key, got, tt.wantGet)
			}
		})
	}
}

func TestCacheStore_PutNilDeletesExisting(t *testing.T) {
	v := dss.NewCacheStore[int]()
	v.Put("a", new(1), time.Hour)
	v.Put("a", nil, time.Hour) // nil 값은 기존 항목을 지운다
	if v.Get("a") != nil || v.Len() != 0 {
		t.Fatalf("nil put must delete: get=%v len=%d", v.Get("a"), v.Len())
	}
}

func TestCacheStore_PutOverwriteRenewsTTL(t *testing.T) {
	v := dss.NewCacheStore[int]()
	v.Put("a", new(1), shortTTL)
	v.Put("a", new(2), time.Hour) // 같은 키를 더 긴 TTL 로 다시 등록
	time.Sleep(expiryWait)
	if got := v.Get("a"); got == nil || *got != 2 {
		t.Fatalf("Get after overwrite = %v, want 2", got)
	}
}

func TestCacheStore_Clear(t *testing.T) {
	tests := []struct {
		name     string
		key      string
		wantLen  int
		wantGone string // 사라져야 하는 키
	}{
		{"registered key", "a", 1, "a"},
		{"empty key is ignored", "", 2, ""},
		{"missing key is ignored", "zzz", 2, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := dss.NewCacheStore[int]()
			v.Put("a", new(1), time.Hour)
			v.Put("b", new(2), time.Hour)
			v.Clear(tt.key)
			if got := v.Len(); got != tt.wantLen {
				t.Fatalf("Len() = %d, want %d", got, tt.wantLen)
			}
			if tt.wantGone != "" && v.Get(tt.wantGone) != nil {
				t.Fatalf("%q must be cleared", tt.wantGone)
			}
			if v.Get("b") == nil {
				t.Fatal("other keys must remain")
			}
		})
	}
}

func TestCacheItem_IsExpired(t *testing.T) {
	tests := []struct {
		name string
		item *dss.CacheItem[int]
		want bool
	}{
		{"nil item", nil, true},
		{"zero value", &dss.CacheItem[int]{}, true}, // 만료 시각이 0 이므로 이미 지났다
		{"future", &dss.CacheItem[int]{Item: new(1), Expires: time.Now().Add(time.Hour)}, false},
		{"past", &dss.CacheItem[int]{Item: new(1), Expires: time.Now().Add(-time.Second)}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.item.IsExpired(); got != tt.want {
				t.Fatalf("IsExpired() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCacheStore_ClearAll(t *testing.T) {
	tests := []struct {
		name  string
		items int
	}{
		{"empty store", 0},
		{"one item", 1},
		{"many items", 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := dss.NewCacheStore[int]()
			for i := range tt.items {
				v.Put(string(rune('a'+i)), new(i), time.Hour)
			}
			v.ClearAll()
			if got := v.Len(); got != 0 {
				t.Fatalf("Len() after ClearAll = %d, want 0", got)
			}
			// 비운 뒤에도 다시 쓸 수 있다.
			v.Put("x", new(1), time.Hour)
			if v.Get("x") == nil {
				t.Fatal("store must be usable after ClearAll")
			}
		})
	}
}

func TestCacheStore_Len(t *testing.T) {
	tests := []struct {
		name  string
		setup func(v *dss.CacheStore[int])
		want  int
	}{
		{"empty", func(v *dss.CacheStore[int]) {}, 0},
		{"two items", func(v *dss.CacheStore[int]) {
			v.Put("a", new(1), time.Hour)
			v.Put("b", new(2), time.Hour)
		}, 2},
		{"same key counts once", func(v *dss.CacheStore[int]) {
			v.Put("a", new(1), time.Hour)
			v.Put("a", new(2), time.Hour)
		}, 1},
		// 만료된 항목은 조회되지 않지만 GC 전까지 개수에는 포함된다.
		{"expired counts until GC", func(v *dss.CacheStore[int]) {
			v.Put("a", new(1), shortTTL)
			time.Sleep(expiryWait)
		}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := dss.NewCacheStore[int]()
			tt.setup(v)
			if got := v.Len(); got != tt.want {
				t.Fatalf("Len() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestCacheStore_GC(t *testing.T) {
	tests := []struct {
		name      string
		expired   int
		valid     int
		wantLen   int
		wantValid bool
	}{
		{"empty store", 0, 0, 0, false},
		{"only valid", 0, 2, 2, true},
		{"only expired", 3, 0, 0, false},
		{"mixed", 2, 2, 2, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := dss.NewCacheStore[int]()
			for i := range tt.expired {
				v.Put("e"+string(rune('0'+i)), new(i), shortTTL)
			}
			for i := range tt.valid {
				v.Put("v"+string(rune('0'+i)), new(i), time.Hour)
			}
			time.Sleep(expiryWait)

			v.GC()

			if got := v.Len(); got != tt.wantLen {
				t.Fatalf("Len() after GC = %d, want %d", got, tt.wantLen)
			}
			if tt.wantValid && v.Get("v0") == nil {
				t.Fatal("valid items must survive GC")
			}
		})
	}
}

// 여러 고루틴이 동시에 접근해도 안전해야 한다(-race 로 검증).
func TestCacheStore_Concurrent(t *testing.T) {
	v := dss.NewCacheStore[int]()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			key := string(rune('a' + i%4))
			for j := range 200 {
				v.Put(key, new(j), time.Hour)
				v.Get(key)
				v.Len()
				if j%50 == 0 {
					v.GC()
					v.Clear(key)
				}
			}
		})
	}
	wg.Wait()
	v.ClearAll()
	if v.Len() != 0 {
		t.Fatalf("Len() = %d, want 0", v.Len())
	}
}
