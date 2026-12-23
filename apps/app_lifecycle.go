package apps

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/rcnd-labs/rcnd-go/logs"
)

type AppState string

// application life cycle : created, preparing, running, stopping, finalizing, destroyed
//
//	CREATED → PREPARING → RUNNING → STOPPING → FINALIZING → DESTROYED
//
// Prepare 가 실패하면 RUNNING, STOPPING 을 거치지 않고 PREPARING → FINALIZING 으로 전이한다.
// 상태는 한 방향으로만 바뀌며 되돌리지 않는다.
const (
	AppCreated    AppState = "CREATED"
	AppPreparing  AppState = "PREPARING"
	AppRunning    AppState = "RUNNING"
	AppStopping   AppState = "STOPPING"
	AppFinalizing AppState = "FINALIZING"
	AppDestroyed  AppState = "DESTROYED"
)

// stateOrder : 상태의 진행 순서. 전이는 순서가 앞으로 갈 때만 허용한다.
var stateOrder = map[AppState]int{
	AppCreated:    0,
	AppPreparing:  1,
	AppRunning:    2,
	AppStopping:   3,
	AppFinalizing: 4,
	AppDestroyed:  5,
}

// getState : 현재 상태 (시그널 고루틴과 메인 흐름이 함께 바꾸므로 잠금으로 보호한다)
func (v *appSvc) getState() AppState {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.state
}

// advance : 상태를 to 로 전이한다. to 가 현재 상태보다 앞(또는 같은) 단계이면 아무것도 하지 않고 false 를 반환한다.
// (예 : 시그널로 STOPPING 이 된 뒤 메인 흐름이 RUNNING 으로 되돌리지 못한다)
func (v *appSvc) advance(to AppState) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if stateOrder[to] <= stateOrder[v.state] {
		return false
	}
	v.state = to
	return true
}

// advanceFrom : 현재 상태가 from 일 때만 to 로 전이한다. (RUNNING 일 때만 STOPPING 이 되는 경우 등)
func (v *appSvc) advanceFrom(from, to AppState) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.state != from {
		return false
	}
	v.state = to
	return true
}

// DefaultShutdownTimeout : shutdown_timeout 의 기본값
const DefaultShutdownTimeout = 30 * time.Second

// rootCtx : 루트 컨텍스트
func (v *appSvc) rootCtx() context.Context {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.ctx
}

// setRoot : 루트 컨텍스트(AppInfo 를 담은 것)와 shutdown_timeout 을 정한다. (취소 함수는 그대로 쓴다)
func (v *appSvc) setRoot(ctx context.Context, shutdownTimeout time.Duration) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.ctx = ctx
	v.shutdownTimeout = shutdownTimeout
}

// parseShutdownTimeout : shutdown_timeout 설정값을 해석한다. 비어 있으면 기본값, 양수가 아니거나 duration 이 아니면 오류.
func parseShutdownTimeout(s string) (time.Duration, error) {
	if s == "" {
		return DefaultShutdownTimeout, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("apps: invalid shutdown_timeout %q: %w", s, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("apps: invalid shutdown_timeout %q: must be positive", s)
	}
	return d, nil
}

// getShutdownTimeout : shutdown_timeout (설정을 읽기 전에는 기본값)
func (v *appSvc) getShutdownTimeout() time.Duration {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.shutdownTimeout
}

// requestStop : 종료를 요청한다. RUNNING 이면 STOPPING 으로 전환하고 루트 컨텍스트를 취소한다.
// 여러 번 호출해도 안전하다. (취소된 컨텍스트를 다시 취소해도 영향이 없다)
func (v *appSvc) requestStop() {
	v.advanceFrom(AppRunning, AppStopping)
	v.cancel()
}

// finishMain : 메인 흐름(CreateAndRun)이 Runner 를 마쳤음을 알린다. 여러 번 호출해도 한 번만 알린다.
func (v *appSvc) finishMain() {
	v.mainDoneOnce.Do(func() { close(v.mainDone) })
}

// runShutdown : 종료 처리. 시그널, Stop, 정상 종료가 모두 이 함수를 거치며 한 번만 실행된다.
// 이미 실행 중이면 끝날 때까지 기다린 뒤 반환한다.
//
//  1. RUNNING 이면 STOPPING 으로 전환
//  2. 루트 컨텍스트 취소 (하위 컨텍스트 모두에 전파)
//  3. FINALIZING 으로 전환하고 Finalizer 를 등록 순서대로 실행
//  4. 앱이 만든 로그 파일을 닫는다 (Finalizer 안에서도 로그를 남길 수 있도록 마지막에)
//  5. DESTROYED
//
// Finalizer 에는 루트 컨텍스트의 값은 유지하되 취소는 떼어낸 컨텍스트를 넘긴다.
// 마감(shutdown_timeout)은 모든 Finalizer 가 공유하며, 마감이 지나도 Finalizer 를 강제로 중단하지는 않는다.
func (v *appSvc) runShutdown() {
	v.destroyOnce.Do(func() {
		start := time.Now()

		v.requestStop()
		v.advance(AppFinalizing)
		stopped := time.Since(start)

		fctx, fcancel := context.WithTimeout(context.WithoutCancel(v.rootCtx()), v.getShutdownTimeout())
		defer fcancel()

		for i, h := range v.finalizers {
			v.runFinalizer(fctx, i, h)
		}
		logs.InfoContext(fctx, "finalizers done", "count", len(v.finalizers), "stop", stopped.String(), "finalize", (time.Since(start) - stopped).String())

		if v.ownedLogger != nil {
			// Finalizer 에서도 로그를 남길 수 있도록 마지막에 닫는다. (다른 로거로 교체되었다면 기본 로거는 건드리지 않는다)
			if logs.Default() == v.ownedLogger {
				logs.SetDefault(nil)
			}
			v.ownedLogger.Close()
		}
		v.advance(AppDestroyed)
	})
}

// runFinalizer : Finalizer 하나를 실행한다. panic 은 recover 하여 오류로 남기고 다음 Finalizer 를 계속 실행한다.
// (앞 Finalizer 의 실패가 뒤 Finalizer 의 정리를 막지 않도록)
func (v *appSvc) runFinalizer(ctx context.Context, idx int, h FinalizeHandler) {
	defer func() {
		if r := recover(); r != nil {
			logs.ErrorContext(ctx, "finalizer panic recovered", "index", idx, "panic", fmt.Sprint(r))
			fmt.Fprintf(os.Stderr, "finalizer panic recovered (index=%d): %v\n", idx, r)
		}
	}()

	h(ctx)

	if ctx.Err() != nil {
		logs.WarnContext(ctx, "finalizer exceeded shutdown timeout", "index", idx, "timeout", v.getShutdownTimeout().String())
	}
}

// Destroy requests the termination of the application
// finalizer 는 한 번만 실행된다. (이미 실행 중이면 끝날 때까지 기다린 뒤 반환)
func Destroy() {
	if app != nil {
		app.runShutdown()
	}
}

// sigTarget : 시그널을 받을 핸들러. 앱마다 하나이고, 첫 시그널만 처리한다.
type sigTarget struct {
	h    func(os.Signal)
	once sync.Once
}

var (
	sigCurrent   atomic.Pointer[sigTarget] // 지금 시그널을 받을 앱의 핸들러
	sigStartOnce sync.Once                 // signal.Notify 와 수신 고루틴은 프로세스에서 한 번만 만든다.
)

// notifySignal : SIGINT, SIGTERM 을 받으면 h 를 호출한다. (h 마다 첫 시그널만 처리한다)
//
// 같은 프로세스에서 CreateAndRun 을 여러 번 불러도 수신 고루틴은 하나만 두고, 가장 나중에 등록한 h 만 호출한다.
func notifySignal(h func(os.Signal)) {
	sigCurrent.Store(&sigTarget{h: h})

	sigStartOnce.Do(func() {
		sigs := make(chan os.Signal, 1)
		signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)

		go func() {
			for sig := range sigs {
				if t := sigCurrent.Load(); t != nil {
					t.once.Do(func() { t.h(sig) })
				}
			}
		}()
	})
}

// onSignal : 시그널 수신 처리. 취소를 먼저 전파하고 메인 흐름이 정리할 시간을 준다.
//
//   - 서버 모드 : 종료 코드를 기록하고 루트 컨텍스트를 취소한 뒤 Stop 으로 WaitAsServer 를 깨운다.
//     종료 처리는 메인 흐름이 반환하면서 한다.
//   - 일반 모드 : 루트 컨텍스트를 취소하고 메인 흐름이 shutdown_timeout 안에 끝나기를 기다린다.
//     제때 끝나면 CreateAndRun 이 시그널 종료 코드를 반환한다.
//     넘기면 종료 처리를 직접 실행하고 os.Exit 로 끝낸다. (최후 수단)
func (v *appSvc) onSignal(s os.Signal) {
	code := signalExitCode(s)
	fmt.Printf("Signal received : %s\n", s.String())

	v.sigCode.Store(int32(code))
	v.requestStop()

	if v.runAs == RunAsServer {
		Stop(code)
		return
	}

	timer := time.NewTimer(v.getShutdownTimeout())
	defer timer.Stop()

	select {
	case <-v.mainDone:
	case <-timer.C:
		fmt.Fprintf(os.Stderr, "\n========================================\n")
		fmt.Fprintf(os.Stderr, "Shutdown timeout exceeded, forcing exit\n")
		v.runShutdown()
		fmt.Fprintf(os.Stderr, "========================================\n")
		os.Exit(code)
	}
}

// WaitAsServer start server move
// Stop 이 호출될 때까지 대기하고, Stop 에 전달된 종료 코드를 반환한다.
// (프로세스 종료는 호출자가 결정한다. CreateAndRun 은 이 코드를 그대로 반환한다.)
func WaitAsServer() int {
	fmt.Println("Server is running")

	exitCode := ExitCodeOK
	if app != nil {
		exitCode = <-app.stopCh
	}

	fmt.Println("Server is stopped")
	return exitCode
}

// Stop server
// 서버 모드의 WaitAsServer 에 정지를 요청한다. exitCode 는 CreateAndRun 이 반환하는 종료 코드가 된다.
// 서버 모드에서는 루트 컨텍스트도 함께 취소하여 실행 중인 모듈이 정리를 시작하게 한다.
// WaitAsServer 에 도달하기 전에 호출해도 막히지 않으며, 정지 요청은 한 번만 유효하다. (먼저 도착한 코드가 사용됨)
func Stop(exitCode int) {
	if app == nil {
		return
	}

	if app.runAs == RunAsServer {
		app.requestStop()
	}

	select {
	case app.stopCh <- exitCode:
		fmt.Printf("Send STOP to server (exit code=%d)\n", exitCode)
	default:
		fmt.Println("STOP already requested")
	}
}
