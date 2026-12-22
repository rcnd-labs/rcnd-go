package logs

import (
	"context"
	"log/slog"

	"github.com/rcnd-labs/rcnd-go/ctxs"
)

// ctxAttrs 는 컨텍스트에서 로그에 붙일 request_id 와 속성을 읽는다.
// 콘솔·파일 핸들러가 Handle 에서 호출하는 단일 출처이며, 컨텍스트를 읽는 규칙(예약 키, 순서)은 ctxs 가 정한다.
// 마스킹과 출력 형식은 각 핸들러가 자기 방식으로 적용한다.
//
// ctx 가 nil 이거나 값이 없으면 ("", nil) 이다. 반환한 속성 슬라이스는 읽기 전용이다.
func ctxAttrs(ctx context.Context) (requestID string, attrs []slog.Attr) {
	if ctx == nil {
		return "", nil
	}
	return ctxs.RequestID(ctx), ctxs.Attrs(ctx)
}
