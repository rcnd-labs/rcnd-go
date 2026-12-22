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
	// 만료 시간(TTL)이 있는 캐시. 만료된 항목은 조회되지 않는다.
	c := dss.NewCacheStore[string]()
	v := "value"
	c.Put("k", &v, time.Hour)
	c.Put("old", &v, -time.Second) // 이미 만료된 항목

	got := c.Get("k")
	fmt.Println(*got, c.Get("old") == nil)
	// Output: value true
}
