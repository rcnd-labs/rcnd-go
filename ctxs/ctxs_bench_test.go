package ctxs_test

import (
	"context"
	"testing"
	"time"

	"github.com/rcnd-labs/rcnd-go/ctxs"
)

// Child 생성 (표준 context 직접 사용과 비교)
func BenchmarkStdWithCancel(b *testing.B) {
	parent := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		_, cancel := context.WithCancel(parent)
		cancel()
	}
}

func BenchmarkStdWithTimeout(b *testing.B) {
	parent := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		_, cancel := context.WithTimeout(parent, time.Hour)
		cancel()
	}
}

func BenchmarkNewChild_NoOptions(b *testing.B) {
	parent := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		_, cancel := ctxs.NewChild(parent)
		cancel()
	}
}

func BenchmarkNewChild_Timeout(b *testing.B) {
	parent := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		_, cancel := ctxs.NewChild(parent, ctxs.ChildTimeout(time.Hour))
		cancel()
	}
}

func BenchmarkNewChild_WithAttrAndTimeout(b *testing.B) {
	parent := ctxs.WithAttr(context.Background(), "a", 1)
	b.ReportAllocs()
	for b.Loop() {
		_, cancel := ctxs.NewChild(ctxs.WithAttr(parent, "module", "sync"), ctxs.ChildTimeout(time.Hour))
		cancel()
	}
}

// 값 조회 (앱 정보)
func BenchmarkGetAppInfo(b *testing.B) {
	ctx := ctxs.WithAppInfo(context.Background(), ctxs.AppInfo{AppID: "app"})
	for range 5 { // 조회 경로가 깊은 경우
		ctx, _ = ctxs.NewChild(ctx)
	}
	b.ReportAllocs()
	for b.Loop() {
		ctxs.GetAppInfo(ctx)
	}
}

func BenchmarkRequestID(b *testing.B) {
	ctx := ctxs.WithRequestID(context.Background(), "r1")
	b.ReportAllocs()
	for b.Loop() {
		ctxs.RequestID(ctx)
	}
}

func BenchmarkAttrs(b *testing.B) {
	ctx := ctxs.WithAttr(ctxs.WithAttr(context.Background(), "a", 1), "b", 2)
	b.ReportAllocs()
	for b.Loop() {
		ctxs.Attrs(ctx)
	}
}

func BenchmarkWithRequestID(b *testing.B) {
	parent := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		ctxs.WithRequestID(parent, "")
	}
}
