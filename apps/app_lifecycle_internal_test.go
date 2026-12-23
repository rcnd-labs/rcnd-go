package apps

// notifySignal 은 비공개 함수이므로 내부 테스트로 둔다.

import (
	"os"
	"runtime"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// 여러 번 등록해도 수신 고루틴은 늘지 않고, 가장 나중에 등록한 핸들러만 첫 시그널을 처리한다.
func TestNotifySignalSingleGoroutineLatestHandler(t *testing.T) {
	notifySignal(func(os.Signal) {}) // 수신 고루틴을 먼저 띄운다.
	base := runtime.NumGoroutine()

	var oldCalls, newCalls atomic.Int32
	notifySignal(func(os.Signal) { oldCalls.Add(1) })
	for range 20 {
		notifySignal(func(os.Signal) { oldCalls.Add(1) })
	}
	done := make(chan struct{})
	notifySignal(func(os.Signal) {
		if newCalls.Add(1) == 1 {
			close(done)
		}
	})

	if got := runtime.NumGoroutine(); got > base {
		t.Fatalf("고루틴이 늘었다: %d -> %d", base, got)
	}

	// signal.Notify 가 켜져 있으므로 자기 자신에게 보내도 프로세스는 끝나지 않는다.
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("핸들러가 호출되지 않았다")
	}

	// 같은 핸들러는 첫 시그널만 처리한다.
	_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
	time.Sleep(100 * time.Millisecond)
	if n := newCalls.Load(); n != 1 {
		t.Fatalf("핸들러 호출 %d 회, want 1", n)
	}
	if n := oldCalls.Load(); n != 0 {
		t.Fatalf("이전 핸들러가 %d 회 호출됐다", n)
	}
}
