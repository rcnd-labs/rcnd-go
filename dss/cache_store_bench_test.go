package dss_test

import (
	"fmt"
	"testing"

	"github.com/rcnd-labs/rcnd-go/dss"
)

func benchCache(b *testing.B, shards int) *dss.CacheStore[[]byte] {
	b.Helper()
	c, err := dss.NewCacheStore(dss.CacheStoreConfig[[]byte]{
		MaxBytes: 256 << 20, SizeOf: func(v []byte) int64 { return int64(len(v)) }, Shards: shards,
	})
	if err != nil {
		b.Fatal(err)
	}
	for i := range 10000 {
		c.Put(fmt.Sprintf("svc/key-%d", i), make([]byte, 256), 0)
	}
	return c
}

func BenchmarkCacheStoreGetHit(b *testing.B) {
	for _, shards := range []int{1, 16} {
		b.Run(fmt.Sprintf("shards=%d", shards), func(b *testing.B) {
			c := benchCache(b, shards)
			keys := make([]string, 10000)
			for i := range keys {
				keys[i] = fmt.Sprintf("svc/key-%d", i)
			}
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				i := 0
				for pb.Next() {
					c.Get(keys[i%len(keys)])
					i++
				}
			})
		})
	}
}

func BenchmarkCacheStoreBeginPutIfCurrent(b *testing.B) {
	c := benchCache(b, 1)
	v := make([]byte, 256)
	keys := make([]string, 50000)
	for i := range keys {
		keys[i] = fmt.Sprintf("svc/miss-%d", i)
	}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		key := keys[i%len(keys)]
		c.PutIfCurrent(c.Begin(key), v, 0)
	}
}
