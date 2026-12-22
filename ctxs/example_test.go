package ctxs_test

import (
	"context"
	"fmt"
	"time"

	"github.com/rcnd-labs/rcnd-go/ctxs"
)

func ExampleWithRequestID() {
	// 요청이 들어오는 지점에서 한 번 만든다. 외부에서 받은 ID가 있으면 이어서 쓴다.
	ctx := ctxs.WithRequestID(context.Background(), "req-1")
	fmt.Println(ctxs.RequestID(ctx))
	// Output: req-1
}

func ExampleNewChild() {
	ctx := ctxs.WithRequestID(context.Background(), "req-1")

	// 하위 모듈에 요청할 때 마감과 속성을 분리한다. 필요 없으면 받은 ctx 를 그대로 넘긴다.
	sub, cancel := ctxs.NewChild(ctxs.WithAttr(ctx, "module", "sync"), ctxs.ChildTimeout(5*time.Second))
	defer cancel()

	fmt.Println(ctxs.RequestID(sub), len(ctxs.Attrs(sub)), len(ctxs.Attrs(ctx)))
	// Output: req-1 1 0
}
