package apps_test

// 루트 컨텍스트, 상태 전이, 종료 처리(Finalizer 컨텍스트·panic 격리·마감), 시그널 흐름, shutdown_timeout 을 검증한다.
// app_svc_test.go 와 같은 방식으로 시나리오마다 별도 프로세스에서 실행한다.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rcnd-labs/rcnd-go/apps"
	"github.com/rcnd-labs/rcnd-go/ctxs"
)

// savedRoot : Prepare 에서 받은 루트 컨텍스트 (Finalizer 시나리오에서 취소 여부를 확인한다)
var savedRoot context.Context

func errName(err error) string {
	if err == nil {
		return "nil"
	}
	return err.Error()
}

// buildLifecycleScenario : buildScenario 가 모르는 시나리오를 만든다.
func buildLifecycleScenario(name string, opts []apps.AppOption, runner apps.RunHandler) ([]apps.AppOption, apps.RunHandler, bool) {
	saveRoot := apps.WithPreparer(func(ctx context.Context, _ *apps.BaseAppConf) error {
		savedRoot = ctx
		return nil
	})

	switch name {
	// ----- 루트 컨텍스트와 상태 -----
	case "ctx-appinfo": // Prepare 와 Runner 가 같은 루트 컨텍스트를 받고 AppInfo 가 담겨 있다
		opts = append(opts, apps.WithPreparer(func(ctx context.Context, _ *apps.BaseAppConf) error {
			info, ok := ctxs.GetAppInfo(ctx)
			fmt.Printf("PREPARE ok=%v app_id=%q instance_ok=%v stage=%q state=%s\n",
				ok, info.AppID, info.InstanceID == apps.InstanceID() && info.InstanceID != "", info.Stage, apps.State())
			savedRoot = ctx
			return nil
		}))
		runner = func(ctx context.Context) error {
			info, _ := ctxs.GetAppInfo(ctx)
			fmt.Printf("RUN same_root=%v app_id=%q err=%s state=%s\n", ctx == savedRoot, info.AppID, errName(ctx.Err()), apps.State())
			return nil
		}
	case "state-flow": // 정상 종료 : Finalizer 시점에는 루트 컨텍스트가 취소되어 있고 상태는 FINALIZING
		opts = append(opts, saveRoot, apps.WithFinalizer(func(ctx context.Context) {
			fmt.Printf("FIN state=%s root=%s\n", apps.State(), errName(savedRoot.Err()))
		}))
	case "state-signal": // 시그널 : 루트 컨텍스트가 취소될 때 이미 STOPPING
		runner = func(ctx context.Context) error {
			ready()
			<-ctx.Done()
			fmt.Printf("CANCELED state=%s\n", apps.State())
			return ctx.Err()
		}
	case "state-prepare-fail": // Prepare 실패 : RUNNING 을 거치지 않고 FINALIZING, 루트 컨텍스트는 취소된다
		opts = append(opts, saveRoot,
			apps.WithPreparer(func(context.Context, *apps.BaseAppConf) error { return errors.New("prepare failed") }),
			apps.WithFinalizer(func(context.Context) {
				fmt.Printf("FIN state=%s root=%s\n", apps.State(), errName(savedRoot.Err()))
			}))
		runner = func(context.Context) error { fmt.Println("runner-ran"); return nil }
	case "state-server-stop": // 서버 모드 Stop : 루트 컨텍스트가 취소되어 실행 중인 모듈이 정리를 시작한다
		opts = append(opts, apps.WithRunAs(apps.RunAsServer), saveRoot, apps.WithFinalizer(func(context.Context) {
			fmt.Printf("FIN state=%s root=%s\n", apps.State(), errName(savedRoot.Err()))
		}))
		runner = func(context.Context) error {
			time.AfterFunc(200*time.Millisecond, func() { apps.Stop(0) })
			return nil
		}
	case "server-signal-ctx": // 서버 모드 시그널 : Runner 가 띄운 고루틴이 취소를 받는다
		opts = append(opts, apps.WithRunAs(apps.RunAsServer))
		runner = func(ctx context.Context) error {
			go func() {
				<-ctx.Done()
				fmt.Println("MODULE canceled")
			}()
			ready()
			return nil
		}
		opts = append(opts, apps.WithFinalizer(func(context.Context) { time.Sleep(100 * time.Millisecond) })) // 고루틴 출력 대기

	// ----- Finalizer 컨텍스트 -----
	case "fin-ctx": // 취소되지 않았고 마감이 있으며 앱 정보가 유지된다
		opts = append(opts, saveRoot, apps.WithFinalizer(func(ctx context.Context) {
			dl, hasDl := ctx.Deadline()
			remaining := time.Until(dl)
			info, ok := ctxs.GetAppInfo(ctx)
			fmt.Printf("FINCTX err=%s root=%s has_deadline=%v remaining_ok=%v appinfo=%v app_id=%q\n",
				errName(ctx.Err()), errName(savedRoot.Err()), hasDl, remaining > 0 && remaining <= 5*time.Second, ok, info.AppID)
		}))
	case "fin-panic": // 앞 Finalizer 의 panic 이 뒤 Finalizer 를 막지 않는다 (등록 순서 유지)
		opts = append(opts,
			apps.WithFinalizer(func(context.Context) { fmt.Println("fin-a"); panic("boom") }),
			apps.WithFinalizer(func(context.Context) { fmt.Println("fin-b") }),
		)
	case "fin-slow": // 마감을 넘겨도 강제로 중단하지 않고, 끝나면 경고를 남긴다
		opts = append(opts,
			apps.WithLoggerInitializer(apps.DefaultLoggerInitializer()),
			apps.WithFinalizer(func(context.Context) { time.Sleep(600 * time.Millisecond); fmt.Println("fin-slow-done") }),
		)

	// ----- 시그널 -----
	case "sig-ignore-ctx": // 취소를 무시하는 Runner : shutdown_timeout 을 넘기면 강제 종료
		runner = func(context.Context) error { ready(); time.Sleep(15 * time.Second); return nil }
	case "sig-nil-on-cancel": // 취소되면 nil 을 반환
		runner = func(ctx context.Context) error { ready(); <-ctx.Done(); return nil }
	case "sig-err-on-cancel": // 취소되면 취소가 아닌 오류를 반환
		runner = func(ctx context.Context) error { ready(); <-ctx.Done(); return errors.New("boom") }
	case "sig-exit-error-on-cancel": // 코드를 지정한 ExitError 는 시그널 코드보다 우선
		runner = func(ctx context.Context) error { ready(); <-ctx.Done(); return apps.NewExitError(9, ctx.Err()) }
	case "sig-prepare": // Prepare 실행 중 시그널
		opts = append(opts, apps.WithPreparer(func(ctx context.Context, _ *apps.BaseAppConf) error {
			ready()
			<-ctx.Done()
			return ctx.Err()
		}))
		runner = func(context.Context) error { fmt.Println("runner-ran"); return nil }

	// ----- 설정 -----
	case "conf-shutdown-timeout":
		runner = func(context.Context) error {
			fmt.Printf("SHUTDOWN_TIMEOUT %s\n", apps.GetBaseAppConf().ShutdownTimeout)
			return nil
		}

	// ----- 기동 로그 -----
	case "start-log":
		opts = append(opts, apps.WithLoggerInitializer(apps.DefaultLoggerInitializer()), apps.WithVersion("1.2.3", "b45"), apps.WithRunAs(apps.RunAsNormal))

	default:
		return buildWailsScenario(name, opts, runner)
	}

	return opts, runner, true
}

// ---------------------------------------------------------------------------
// 루트 컨텍스트와 상태
// ---------------------------------------------------------------------------

func TestRootContextCarriesAppInfo(t *testing.T) {
	r := run(t, "ctx-appinfo")
	requireExit(t, r, 0)
	// app_id 설정이 없으면 앱 이름, stage 는 설정(기본 local)
	requireContains(t, r.stdout, `PREPARE ok=true app_id="apptest" instance_ok=true stage="local" state=PREPARING`, "prepare")
	requireContains(t, r.stdout, `RUN same_root=true app_id="apptest" err=nil state=RUNNING`, "run")
}

func TestRootContextAppInfoFromConfig(t *testing.T) {
	r := runEnv(t, "ctx-appinfo", []string{"APP_ID=myapp"}, "--stage=dev")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, `app_id="myapp"`, "prepare")
	requireContains(t, r.stdout, `stage="dev"`, "prepare")
}

func TestStateAtFinalizeAfterNormalExit(t *testing.T) {
	r := run(t, "state-flow")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, "FIN state=FINALIZING root=context canceled", "finalizer")
}

func TestStateStoppingOnSignal(t *testing.T) {
	skipIfNoSignals(t)
	p := startScenario(t, "state-signal")
	p.waitReady()
	p.signal(syscall.SIGTERM)
	r := p.wait(10 * time.Second)
	requireExit(t, r, apps.ExitCodeSigTerm)
	requireContains(t, r.stdout, "CANCELED state=STOPPING", "stdout")
}

func TestPrepareFailureGoesToFinalizing(t *testing.T) {
	r := run(t, "state-prepare-fail")
	requireExit(t, r, apps.ExitCodeFail)
	requireContains(t, r.stdout, "FIN state=FINALIZING root=context canceled", "finalizer")
	if r.index("runner-ran") >= 0 {
		t.Fatalf("runner must not run after prepare failure\n%s", r.stdout)
	}
}

func TestServerStopCancelsRootContext(t *testing.T) {
	r := run(t, "state-server-stop")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, "FIN state=FINALIZING root=context canceled", "finalizer")
}

func TestServerSignalCancelsModules(t *testing.T) {
	skipIfNoSignals(t)
	p := startScenario(t, "server-signal-ctx")
	p.waitReady()
	p.signal(syscall.SIGINT)
	r := p.wait(10 * time.Second)
	requireExit(t, r, apps.ExitCodeSigInt)
	requireContains(t, r.stdout, "MODULE canceled", "stdout") // 상태는 메인 흐름이 곧바로 FINALIZING 으로 넘어가므로 확인하지 않는다
	if r.count("finalize") != 1 {
		t.Fatalf("finalize count = %d, want 1\n%s", r.count("finalize"), r.stdout)
	}
}

// ---------------------------------------------------------------------------
// Finalizer
// ---------------------------------------------------------------------------

func TestFinalizerContext(t *testing.T) {
	r := runEnv(t, "fin-ctx", []string{"APP_SHUTDOWN_TIMEOUT=5s"})
	requireExit(t, r, 0)
	// 루트는 취소되었지만 Finalizer 컨텍스트는 취소되지 않았고, 마감이 있으며, 앱 정보가 유지된다
	requireContains(t, r.stdout, `FINCTX err=nil root=context canceled has_deadline=true remaining_ok=true appinfo=true app_id="apptest"`, "finalizer")
}

func TestFinalizerPanicIsIsolated(t *testing.T) {
	r := run(t, "fin-panic")
	requireExit(t, r, 0)
	// 등록 순서 : 기본 finalize → fin-a(panic) → fin-b
	a, b, base := r.index("fin-a"), r.index("fin-b"), r.index("finalize")
	if base < 0 || a < 0 || b < 0 || !(base < a && a < b) {
		t.Fatalf("finalizers must run in registration order despite panic\n%s", r.stdout)
	}
	requireContains(t, r.stderr, "finalizer panic recovered", "stderr")
}

func TestFinalizerExceedingTimeoutIsNotAborted(t *testing.T) {
	r := runEnv(t, "fin-slow", []string{"APP_SHUTDOWN_TIMEOUT=200ms"})
	requireExit(t, r, 0)
	requireContains(t, r.stdout, "fin-slow-done", "stdout")                           // 강제로 중단하지 않는다
	requireContains(t, r.stdout, "[WARN] finalizer exceeded shutdown timeout", "log") // 마감 초과는 경고 레벨
}

// ---------------------------------------------------------------------------
// 시그널
// ---------------------------------------------------------------------------

func TestSignalDuringRunnerCanceledIsNotAnError(t *testing.T) {
	skipIfNoSignals(t)
	tests := []struct {
		scenario string
		want     int
		result   string // RESULT 줄에 포함되어야 하는 문자열
	}{
		{"sleep", apps.ExitCodeSigInt, "err=<nil>"},             // context.Canceled 반환 : 오류로 취급하지 않음
		{"sig-nil-on-cancel", apps.ExitCodeSigInt, "err=<nil>"}, // nil 반환
		{"sig-err-on-cancel", apps.ExitCodeFail, "err=boom"},    // 취소가 아닌 오류는 그대로
		{"sig-exit-error-on-cancel", 9, "code=9"},               // 지정한 종료 코드가 우선
		{"sig-prepare", apps.ExitCodeSigInt, "err=<nil>"},       // Prepare 가 취소로 반환
	}
	for _, tc := range tests {
		t.Run(tc.scenario, func(t *testing.T) {
			p := startScenario(t, tc.scenario)
			p.waitReady()
			p.signal(syscall.SIGINT)
			r := p.wait(10 * time.Second)
			requireExit(t, r, tc.want)
			requireContains(t, r.stdout, tc.result, "RESULT")
			if r.count("finalize") != 1 {
				t.Fatalf("finalize count = %d, want 1\n%s", r.count("finalize"), r.stdout)
			}
			if tc.scenario == "sig-prepare" && r.index("runner-ran") >= 0 {
				t.Fatalf("runner must not run after prepare was canceled\n%s", r.stdout)
			}
		})
	}
}

func TestSignalForcedExitAfterShutdownTimeout(t *testing.T) {
	skipIfNoSignals(t)
	// 취소를 무시하는 Runner 는 shutdown_timeout 이 지나면 종료 처리를 직접 실행하고 os.Exit 으로 끝낸다
	p := startScenarioEnv(t, "sig-ignore-ctx", []string{"APP_SHUTDOWN_TIMEOUT=500ms"})
	p.waitReady()
	start := time.Now()
	p.signal(syscall.SIGTERM)
	r := p.wait(10 * time.Second)
	requireExit(t, r, apps.ExitCodeSigTerm)
	if elapsed := time.Since(start); elapsed < 400*time.Millisecond || elapsed > 5*time.Second {
		t.Fatalf("forced exit after %v, want about 500ms", elapsed)
	}
	if r.count("finalize") != 1 {
		t.Fatalf("finalize count = %d, want 1\n%s", r.count("finalize"), r.stdout)
	}
	requireContains(t, r.stderr, "Shutdown timeout exceeded", "stderr")
}

func TestRepeatedSignalsRunFinalizerOnce(t *testing.T) {
	skipIfNoSignals(t)
	p := startScenario(t, "sig-ignore-ctx") // 기본 마감 30s : 첫 시그널 처리 중에 반복 시그널이 와도 한 번만 처리
	p.waitReady()
	p.signal(syscall.SIGINT)
	p.signal(syscall.SIGINT)
	p.signal(syscall.SIGTERM)
	// 취소를 무시하는 Runner 라 종료하지 않으므로 강제로 끝낸다 (finalize 가 아직 실행되지 않았음을 확인)
	time.Sleep(300 * time.Millisecond)
	if n := p.snapshot().count("finalize"); n != 0 {
		t.Fatalf("finalize ran %d times before the Runner returned, want 0", n)
	}
	_ = p.cmd.Process.Kill()
	p.wait(5 * time.Second)
}

// ---------------------------------------------------------------------------
// shutdown_timeout 설정
// ---------------------------------------------------------------------------

func TestShutdownTimeoutConfig(t *testing.T) {
	tests := []struct {
		name string
		env  []string
		args []string
		want string
	}{
		{"default", nil, nil, "SHUTDOWN_TIMEOUT 30s"},
		{"flag", nil, []string{"--shutdownTimeout=45s"}, "SHUTDOWN_TIMEOUT 45s"},
		{"env", []string{"APP_SHUTDOWN_TIMEOUT=2m"}, nil, "SHUTDOWN_TIMEOUT 2m0s"},
		{"env overrides flag", []string{"APP_SHUTDOWN_TIMEOUT=7s"}, []string{"--shutdownTimeout=45s"}, "SHUTDOWN_TIMEOUT 7s"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := runEnv(t, "conf-shutdown-timeout", tc.env, tc.args...)
			requireExit(t, r, 0)
			requireContains(t, r.stdout, tc.want, "stdout")
		})
	}
}

func TestInvalidShutdownTimeoutStopsStartup(t *testing.T) {
	for _, v := range []string{"abc", "30", "0s", "-5s"} {
		t.Run(v, func(t *testing.T) {
			r := runEnv(t, "ok", []string{"APP_SHUTDOWN_TIMEOUT=" + v})
			requireExit(t, r, apps.ExitCodeFail)
			requireContains(t, r.stdout, "shutdown_timeout", "RESULT")
			if r.index("finalize") >= 0 {
				t.Fatalf("startup must stop before finalizers are involved\n%s", r.stdout)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 기동 로그
// ---------------------------------------------------------------------------

func TestStartLog(t *testing.T) {
	r := run(t, "start-log")
	requireExit(t, r, 0)
	for _, want := range []string{"app started", "app_id=apptest", "stage=local", "app_name=apptest", "app_version=1.2.3", "build_version=b45", "run_as=NORMAL", "instance_id="} {
		requireContains(t, r.stdout, want, "start log")
	}
}

func TestNoStartLogWithoutLogger(t *testing.T) {
	r := run(t, "no-loginit")
	requireExit(t, r, 0)
	if r.index("app started") >= 0 || strings.Contains(r.stdout, "app started") {
		t.Fatalf("start log must not be written without a logger\n%s", r.stdout)
	}
}
