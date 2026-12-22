package apps_test

// Wails 어댑터(CloseGuard, CanClose, Shutdown)를 함수 호출로 시뮬레이션하여 검증한다.
// Wails 의 훅 호출은 Runner 안에서 흉내 낸다. (apps 는 Wails 를 import 하지 않는다)

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/rcnd-labs/rcnd-go/apps"
)

func buildWailsScenario(name string, opts []apps.AppOption, runner apps.RunHandler) ([]apps.AppOption, apps.RunHandler, bool) {
	switch name {
	case "wails-cancel-then-quit": // 가드가 거부하면 상태가 바뀌지 않고, 허용하면 Shutdown 에서 종료된다
		denies := 2
		opts = append(opts, apps.WithCloseGuard(func(reason string) bool {
			fmt.Printf("GUARD reason=%s\n", reason)
			if denies > 0 {
				denies--
				return false
			}
			return true
		}))
		runner = func(ctx context.Context) error {
			fmt.Printf("CAN close=%v state=%s ctx_err=%s\n", apps.CanClose("close"), apps.State(), errName(ctx.Err()))
			fmt.Printf("CAN quit=%v state=%s ctx_err=%s\n", apps.CanClose("quit"), apps.State(), errName(ctx.Err()))
			fmt.Printf("CAN close=%v state=%s ctx_err=%s\n", apps.CanClose("close"), apps.State(), errName(ctx.Err()))
			apps.Shutdown() // OnShutdown
			fmt.Printf("AFTER state=%s ctx_err=%s\n", apps.State(), errName(ctx.Err()))
			return nil
		}
	case "wails-no-guard": // 가드가 없으면 항상 허용
		runner = func(context.Context) error {
			fmt.Printf("CAN %v state=%s\n", apps.CanClose("quit"), apps.State())
			return nil
		}
	case "wails-guard-panic": // 가드 panic 은 허용으로 처리하고 오류를 남긴다
		opts = append(opts,
			apps.WithLoggerInitializer(apps.DefaultLoggerInitializer()),
			apps.WithCloseGuard(func(string) bool { panic("guard boom") }))
		runner = func(context.Context) error {
			fmt.Printf("CAN %v state=%s\n", apps.CanClose("close"), apps.State())
			return nil
		}
	case "wails-guard-after-stopping": // 종료 중이면 가드를 호출하지 않고 허용
		opts = append(opts, apps.WithCloseGuard(func(string) bool {
			fmt.Println("GUARD called")
			return false
		}))
		runner = func(context.Context) error {
			apps.Shutdown()
			fmt.Printf("CAN %v state=%s\n", apps.CanClose("quit"), apps.State())
			return nil
		}
	case "wails-shutdown-repeat": // 여러 경로(동시 호출 포함)에서 Shutdown 을 불러도 Finalizer 는 한 번
		runner = func(context.Context) error {
			var wg sync.WaitGroup
			for range 5 {
				wg.Go(apps.Shutdown)
			}
			wg.Wait()
			apps.Shutdown()
			apps.Destroy()
			fmt.Printf("DONE state=%s\n", apps.State())
			return nil
		}
	case "wails-last-guard-wins": // WithCloseGuard 를 여러 번 지정하면 마지막 것만 쓴다
		opts = append(opts,
			apps.WithCloseGuard(func(string) bool { fmt.Println("GUARD first"); return true }),
			apps.WithCloseGuard(func(string) bool { fmt.Println("GUARD second"); return true }))
		runner = func(context.Context) error {
			apps.CanClose("quit")
			return nil
		}
	case "wails-signal-overlap": // 시그널과 OnShutdown 이 겹치는 경우 (Wails 도 시그널을 처리한다)
		runner = func(ctx context.Context) error {
			ready()
			<-ctx.Done()
			apps.Shutdown()
			return ctx.Err()
		}
	default:
		return nil, nil, false
	}
	return opts, runner, true
}

func TestWailsCancelKeepsAppRunning(t *testing.T) {
	r := run(t, "wails-cancel-then-quit")
	requireExit(t, r, 0)
	// 거부된 두 번은 RUNNING 유지, 루트 컨텍스트도 취소되지 않음
	requireContains(t, r.stdout, "CAN close=false state=RUNNING ctx_err=nil", "first deny")
	requireContains(t, r.stdout, "CAN quit=false state=RUNNING ctx_err=nil", "second deny")
	// 허용되어도 CanClose 는 상태를 바꾸지 않는다
	requireContains(t, r.stdout, "CAN close=true state=RUNNING ctx_err=nil", "allow")
	// 종료는 Shutdown 에서 확정
	requireContains(t, r.stdout, "AFTER state=DESTROYED ctx_err=context canceled", "shutdown")
	// 가드는 두 경로의 이유를 그대로 받는다
	for _, want := range []string{"GUARD reason=close", "GUARD reason=quit"} {
		requireContains(t, r.stdout, want, "guard")
	}
	if n := strings.Count(r.stdout, "finalize\n"); n != 1 {
		t.Fatalf("finalizer ran %d times:\n%s", n, r.stdout)
	}
}

func TestWailsNoGuardAllowsClose(t *testing.T) {
	r := run(t, "wails-no-guard")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, "CAN true state=RUNNING", "stdout")
}

func TestWailsGuardPanicAllowsCloseAndLogs(t *testing.T) {
	r := run(t, "wails-guard-panic")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, "CAN true state=RUNNING", "stdout")
	requireContains(t, r.stdout, "[ERROR] close guard panic recovered", "log")
	requireContains(t, r.stdout, "guard boom", "log")
}

func TestWailsGuardNotCalledWhileStopping(t *testing.T) {
	r := run(t, "wails-guard-after-stopping")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, "CAN true state=DESTROYED", "stdout")
	if strings.Contains(r.stdout, "GUARD called") {
		t.Fatalf("guard must not be called while stopping:\n%s", r.stdout)
	}
}

func TestWailsShutdownRunsFinalizerOnce(t *testing.T) {
	r := run(t, "wails-shutdown-repeat")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, "DONE state=DESTROYED", "stdout")
	if n := strings.Count(r.stdout, "finalize\n"); n != 1 {
		t.Fatalf("finalizer ran %d times:\n%s", n, r.stdout)
	}
}

func TestWailsLastCloseGuardWins(t *testing.T) {
	r := run(t, "wails-last-guard-wins")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, "GUARD second", "stdout")
	if strings.Contains(r.stdout, "GUARD first") {
		t.Fatalf("first guard must be replaced:\n%s", r.stdout)
	}
}

// 앱을 만들기 전에는 아무것도 하지 않고 허용한다. (패키지 함수의 nil 방어)
func TestWailsFunctionsBeforeAppCreated(t *testing.T) {
	if !apps.CanClose("quit") {
		t.Fatal("CanClose must allow without app")
	}
	apps.Shutdown()
}

func TestWailsShutdownOverlapsSignal(t *testing.T) {
	skipIfNoSignals(t)
	p := startScenario(t, "wails-signal-overlap")
	p.waitReady()
	p.signal(syscall.SIGTERM)
	r := p.wait(10 * time.Second)
	requireExit(t, r, apps.ExitCodeSigTerm)
	if n := strings.Count(r.stdout, "finalize\n"); n != 1 {
		t.Fatalf("finalizer ran %d times:\n%s", n, r.stdout)
	}
}
