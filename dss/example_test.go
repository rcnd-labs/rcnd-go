package dss_test

import (
	"fmt"
	"time"

	"github.com/rcnd-labs/rcnd-go/dss"
)

func ExampleLRUCacheStore() {
	// 항목 수 상한이 있는 캐시. 상한을 넘으면 가장 오래 쓰지 않은 항목부터 제거한다.
	c := dss.NewLRUCacheStore[string](2)
	c.Put("a", "1")
	c.Put("b", "2")
	c.Get("a")      // a 를 최근에 사용한 것으로 만든다
	c.Put("c", "3") // 상한(2)을 넘으므로 가장 오래 쓰지 않은 b 가 제거된다

	_, hasB := c.Get("b")
	a, hasA := c.Get("a")
	fmt.Println(c.Len(), hasA, a, hasB)
	// Output: 2 true 1 false
}

func ExampleMapStore() {
	// 느슨한 형(JSON, 설정 맵)의 값을 원하는 형으로 읽는다. 변환할 수 없으면 기본값과 false 를 돌려준다.
	m := dss.NewMapStore(map[string]any{"port": " 8080 ", "debug": "Y", "name": "svc"})

	port, ok := m.GetInt("port", 80)
	debug := m.GetBoolVal("debug")
	_, okName := m.GetInt("name", -1)

	fmt.Println(port, ok, debug, okName)
	// Output: 8080 true true false
}

func ExampleCacheStore() {
	// 전체 크기 상한(바이트)과 항목별 유효기간을 함께 갖는 캐시. 값의 크기는 SizeOf 로 알려 준다.
	c, _ := dss.NewCacheStore(dss.CacheStoreConfig[[]byte]{
		MaxBytes:   1 << 20, // 1MiB. 항목 비용은 값 크기 + 키 길이 + 고정 비용(기본 64)
		SizeOf:     func(b []byte) int64 { return int64(len(b)) },
		DefaultTTL: time.Minute,
	})

	load := func(key string) []byte { return []byte("value of " + key) } // 저장소에서 읽는 일

	get := func(key string) []byte {
		if v, ok := c.Get(key); ok {
			return v
		}
		tok := c.Begin(key)       // 저장소를 읽기 전에 표를 받는다
		v := load(key)            // 읽는 사이에 다른 요청이 갱신하고 Clear 할 수 있다
		c.PutIfCurrent(tok, v, 0) // 그 사이 같은 키가 무효화되었다면 저장하지 않는다
		return v
	}

	fmt.Println(string(get("a")), c.Len())
	fmt.Println(string(get("a")), c.Stats().Hits)

	c.Clear("a") // 쓰는 쪽은 커밋이 끝난 뒤에 Clear 한다
	_, ok := c.Get("a")
	fmt.Println(ok)
	// Output:
	// value of a 1
	// value of a 1
	// false
}
