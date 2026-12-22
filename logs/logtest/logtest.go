// Package logtest 는 테스트 코드에서 logs 기본 로거를 간단히 초기화하는 도우미이다.
//
//	logtest.Init(t)                          // 디버그 로그를 해당 테스트의 t.Log 로 출력
//	logtest.Init(t, logs.WithLevel(slog.LevelInfo))
//	logtest.Init(t, logtest.Silent())       // 아무것도 출력하지 않음
//
// 기본 로거는 패키지 전역이므로 t.Parallel() 테스트에서는 쓰지 말고, logs.NewLogger 로 만든 로거를 주입한다.
package logtest

import (
	"strings"
	"sync"
	"testing"

	"github.com/rcnd-labs/rcnd-go/logs"
)

// Init 은 logs 기본 로거를 테스트용으로 초기화한다.
//
//   - 로그는 t.Log 로 출력된다. (통과한 테스트에서는 -v 일 때만, 실패한 테스트에서는 항상 보인다)
//   - 기본은 Debug 레벨이고 타임스탬프를 붙이지 않는다. opts 는 기본 설정 뒤에 적용되므로 바꿀 수 있다.
//   - 이전에 지정된 기본 로거와 기본 API 로거는 교체(해제)된다. logs.API 는 기본 로거로 기록된다.
//   - 테스트가 끝나면 기본 로거와 기본 API 로거를 자동으로 해제한다. 끝난 뒤에 백그라운드 goroutine 이 남긴 로그는 버린다.
func Init(t testing.TB, opts ...logs.LoggerOption) {
	t.Helper()

	w := &tbWriter{t: t}
	all := append([]logs.LoggerOption{
		logs.WithConsoleWriter(w),
		logs.WithConsoleTimestampFlag(false),
	}, opts...)

	logs.SetDefaultAPI(nil)
	logs.Init(nil, all...)

	t.Cleanup(func() {
		w.stop() // t.Log 는 테스트가 끝난 뒤 호출하면 패닉이므로 먼저 막는다
		logs.SetDefault(nil)
		logs.SetDefaultAPI(nil)
	})
}

// Silent 는 Init 에 넘기는 옵션으로, 아무것도 출력하지 않게 한다. (API 로그 포함)
func Silent() logs.LoggerOption {
	return logs.WithConsoleFlag(false)
}

// tbWriter 는 로그 한 줄을 t.Log 로 보내는 io.Writer 이다.
type tbWriter struct {
	mu      sync.Mutex
	t       testing.TB
	stopped bool
}

func (w *tbWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.stopped {
		w.t.Log(strings.TrimRight(string(p), "\n"))
	}
	return len(p), nil
}

func (w *tbWriter) stop() {
	w.mu.Lock()
	w.stopped = true
	w.mu.Unlock()
}
