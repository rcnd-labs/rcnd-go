package logs_test

import (
	"context"
	"io"
	"testing"

	"github.com/rcnd-labs/rcnd-go/ctxs"
	"github.com/rcnd-labs/rcnd-go/logs"
)

// 컨텍스트 속성을 붙이는 핸들러의 처리 시간.
// Plain 은 컨텍스트 없는 호출(속성을 붙이지 않는 경우), Context 는 request_id 와 속성 2개가 있는 컨텍스트 호출이다.

func benchLogger(console, file bool) *logs.Logger {
	var fileOut io.Writer
	if file {
		fileOut = io.Discard
	}
	return logs.NewLogger(fileOut, logs.WithConsoleWriter(io.Discard), logs.WithConsoleFlag(console))
}

func benchCtx() context.Context {
	ctx := ctxs.WithRequestID(context.Background(), "0190b1c2-7d3e-7a10-8f4b-1c2d3e4f5a6b")
	ctx = ctxs.WithAttr(ctx, "module", "sync")
	return ctxs.WithAttr(ctx, "user", "kim")
}

func BenchmarkConsolePlain(b *testing.B) {
	l := benchLogger(true, false)
	b.ReportAllocs()
	for b.Loop() {
		l.Info("photo applied", "count", 3)
	}
}

func BenchmarkConsoleBackgroundContext(b *testing.B) {
	l := benchLogger(true, false)
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		l.InfoContext(ctx, "photo applied", "count", 3)
	}
}

func BenchmarkConsoleContext(b *testing.B) {
	l := benchLogger(true, false)
	ctx := benchCtx()
	b.ReportAllocs()
	for b.Loop() {
		l.InfoContext(ctx, "photo applied", "count", 3)
	}
}

// ConsolePassedAttrs 는 같은 속성을 호출 때마다 직접 넘기는 경우이다. (컨텍스트로 붙이는 방식과 비교)
func BenchmarkConsolePassedAttrs(b *testing.B) {
	l := benchLogger(true, false)
	b.ReportAllocs()
	for b.Loop() {
		l.Info("photo applied", "request_id", "0190b1c2-7d3e-7a10-8f4b-1c2d3e4f5a6b", "module", "sync", "user", "kim", "count", 3)
	}
}

func BenchmarkFilePlain(b *testing.B) {
	l := benchLogger(false, true)
	b.ReportAllocs()
	for b.Loop() {
		l.Info("photo applied", "count", 3)
	}
}

func BenchmarkFileBackgroundContext(b *testing.B) {
	l := benchLogger(false, true)
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		l.InfoContext(ctx, "photo applied", "count", 3)
	}
}

func BenchmarkFileContext(b *testing.B) {
	l := benchLogger(false, true)
	ctx := benchCtx()
	b.ReportAllocs()
	for b.Loop() {
		l.InfoContext(ctx, "photo applied", "count", 3)
	}
}

func BenchmarkFilePassedAttrs(b *testing.B) {
	l := benchLogger(false, true)
	b.ReportAllocs()
	for b.Loop() {
		l.Info("photo applied", "request_id", "0190b1c2-7d3e-7a10-8f4b-1c2d3e4f5a6b", "module", "sync", "user", "kim", "count", 3)
	}
}
