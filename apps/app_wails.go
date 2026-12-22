package apps

import (
	"fmt"

	"github.com/rcnd-labs/rcnd-go/logs"
)

// CloseGuard : 종료 허용 판단 핸들러. true 이면 종료를 허용하고, false 이면 종료를 취소한다.
// reason 은 호출 경로이다. ("quit" : Wails 의 ShouldQuit, "close" : 창의 WindowClosing 훅)
// 호출될 때마다 현재 상태로 판단해야 하며, 같은 시점이면 같은 결과를 내야 한다.
// (마지막 창을 닫으면 두 경로가 모두 호출된다)
type CloseGuard func(reason string) bool

// WithCloseGuard : 종료 허용 판단 핸들러를 등록한다. 여러 번 지정하면 마지막 것만 쓴다.
func WithCloseGuard(h CloseGuard) AppOption {
	return func(a *appSvc) {
		a.closeGuard = h
	}
}

// CanClose : 종료를 허용하는지 판단한다. Wails 의 ShouldQuit 와 창의 WindowClosing 훅이 호출한다.
//
//	Options.ShouldQuit : apps.CanClose("quit")
//	WindowClosing 훅   : if !apps.CanClose("close") { e.Cancel() }
//
// 상태를 바꾸지 않는다. 종료가 취소되면 앱은 계속 실행되어야 하므로 STOPPING 전환과 컨텍스트 취소는 Shutdown 에서만 한다.
// 등록된 CloseGuard 가 없으면 true 이다. 이미 종료 중(STOPPING 이후)이면 CloseGuard 를 호출하지 않고 true 를 반환한다.
// CloseGuard 가 panic 하면 오류를 남기고 true 를 반환한다. (종료를 영구히 막지 않기 위함)
func CanClose(reason string) bool {
	if app == nil {
		return true
	}
	return app.canClose(reason)
}

// Shutdown : 종료를 확정하고 종료 처리를 실행한다. Wails 의 OnShutdown 이 호출한다.
// 시그널, Stop, CreateAndRun 의 정상 종료와 겹쳐도 종료 처리는 한 번만 실행되며,
// 이미 실행 중이면 끝날 때까지 기다린 뒤 반환한다.
// (일부 플랫폼에서 app.Run() 이 반환되지 않을 수 있으므로 Finalizer 는 app.Run() 이후가 아니라 여기서 실행한다)
func Shutdown() {
	if app != nil {
		app.runShutdown()
	}
}

func (v *appSvc) canClose(reason string) (ok bool) {
	if stateOrder[v.getState()] >= stateOrder[AppStopping] {
		return true
	}

	v.mu.Lock()
	guard := v.closeGuard
	ctx := v.ctx
	v.mu.Unlock()
	if guard == nil {
		return true
	}

	defer func() {
		if r := recover(); r != nil {
			logs.ErrorContext(ctx, "close guard panic recovered", "reason", reason, "panic", fmt.Sprint(r))
			ok = true
		}
	}()
	return guard(reason)
}
