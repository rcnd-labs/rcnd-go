package apps_test

// apps 패키지는 전역 pflag, os.Args, 시그널 핸들러를 사용하므로 시나리오마다 별도 프로세스에서 실행한다.
// 테스트 바이너리 자신을 다시 실행(TestHelperProcess)하고, 종료 코드와 출력으로 검증한다.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/pflag"

	"github.com/rcnd-labs/rcnd-go/apps"
	"github.com/rcnd-labs/rcnd-go/logs"
)

const (
	envHelper   = "APPS_TEST_HELPER"
	envScenario = "APPS_TEST_SCENARIO"
	envArgs     = "APPS_TEST_ARGS"
	argSep      = "\x1f"

	markerReady = "READY"
)

// ---------------------------------------------------------------------------
// helper process : 시나리오별 앱 구성
// ---------------------------------------------------------------------------

func TestHelperProcess(t *testing.T) {
	if os.Getenv(envHelper) != "1" {
		t.Skip("helper process for subprocess tests")
	}

	// go test 가 붙인 -test.* 인자를 제거하고, 시나리오가 지정한 인자만 앱에 전달한다.
	args := []string{os.Args[0]}
	if v := os.Getenv(envArgs); v != "" {
		args = append(args, strings.Split(v, argSep)...)
	}
	os.Args = args

	opts, runner := buildScenario(os.Getenv(envScenario))

	code, err := apps.CreateAndRun("apptest", runner, opts...)
	fmt.Printf("RESULT code=%d err=%v\n", code, err)
	os.Exit(code)
}

func ready() {
	fmt.Println(markerReady)
}

func buildScenario(name string) ([]apps.AppOption, apps.RunHandler) {
	opts := []apps.AppOption{
		apps.WithConfigRequired(false),
		apps.WithFinalizer(func(context.Context) { fmt.Println("finalize") }),
	}
	runner := apps.RunHandler(func(context.Context) error { return nil })

	server := func() { opts = append(opts, apps.WithRunAs(apps.RunAsServer)) }

	switch name {
	case "ok":

	// ----- 종료 코드 -----
	case "runner-3":
		runner = func(context.Context) error { return apps.NewExitError(3, nil) }
	case "runner-0-err":
		runner = func(context.Context) error { return errors.New("runner failed") }
	case "runner-4-err":
		runner = func(context.Context) error { return apps.NewExitError(4, errors.New("runner failed")) }
	case "runner-wrapped-6": // %w 로 감싸도 코드가 보존됨
		runner = func(context.Context) error { return fmt.Errorf("wrap: %w", apps.NewExitError(6, errors.New("inner"))) }
	case "runner-exit0-err": // 코드 0 + Err 는 ExitCodeFail 로 보정
		runner = func(context.Context) error { return apps.NewExitError(0, errors.New("runner failed")) }
	case "prepare-exit-5":
		opts = append(opts, apps.WithPreparer(func(context.Context, *apps.BaseAppConf) error {
			return apps.NewExitError(5, errors.New("prepare failed"))
		}))
	case "prepare-fail":
		opts = append(opts, apps.WithPreparer(func(context.Context, *apps.BaseAppConf) error { return errors.New("prepare failed") }))
	case "bad-flag-default":
		opts = append(opts, apps.WithCustFlag(apps.FlagTypeBool, "x", "notbool", "x", ""))
	case "config-required":
		opts = append(opts, apps.WithConfigRequired(true))

	// ----- 시그널 : 비서버 -----
	case "sleep":
		runner = func(ctx context.Context) error { // 시그널이 오면 루트 컨텍스트가 취소되어 Runner 가 반환한다
			ready()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(15 * time.Second):
				return nil
			}
		}

	// ----- 시그널·Stop : 서버 -----
	case "server-wait": // WaitAsServer 에서 대기
		server()
		runner = func(context.Context) error { ready(); return nil }
	case "server-slow-prepare": // prepare 실행 중에 시그널
		server()
		opts = append(opts, apps.WithPreparer(func(context.Context, *apps.BaseAppConf) error {
			ready()
			time.Sleep(500 * time.Millisecond)
			return nil
		}))
	case "server-slow-runner": // runner 실행 중에 시그널
		server()
		runner = func(context.Context) error { ready(); time.Sleep(500 * time.Millisecond); return nil }
	case "server-stop0":
		server()
		runner = func(context.Context) error {
			time.AfterFunc(200*time.Millisecond, func() { apps.Stop(0) })
			return nil
		}
	case "server-stop7": // 먼저 도착한 코드가 사용됨
		server()
		runner = func(context.Context) error {
			time.AfterFunc(200*time.Millisecond, func() { apps.Stop(7); apps.Stop(9) })
			return nil
		}
	case "server-early-stop": // WaitAsServer 도달 전에 Stop
		server()
		runner = func(context.Context) error {
			apps.Stop(5)
			time.Sleep(200 * time.Millisecond)
			return nil
		}
	case "server-double-early-stop": // WaitAsServer 도달 전에 Stop 을 두 번 : 두 번째는 막히지 않고 무시되어야 함
		server()
		runner = func(context.Context) error {
			apps.Stop(5)
			apps.Stop(6)
			ready()
			return nil
		}
	case "server-runner-err": // error 를 반환하면 대기하지 않고 종료
		server()
		runner = func(context.Context) error { return apps.NewExitError(2, errors.New("runner failed")) }

	// ----- 서브커맨드 -----
	case "commands":
		runner = nil
		opts = append(opts,
			apps.WithPreparer(func(context.Context, *apps.BaseAppConf) error { fmt.Println("prepare:common"); return nil }),
			apps.WithCommand("apply", "apply tags",
				func(context.Context) error {
					fmt.Printf("run:apply data=%q dry=%v verbose=%v args=%v cmd=%s\n",
						apps.GetConfStr("data", ""), apps.GetConfBool("dry_run", false),
						apps.GetConfBool("verbose", false), apps.CommandArgs(), apps.CommandName())
					switch apps.GetConfStr("mode", "") {
					case "code3":
						return apps.NewExitError(3, nil)
					case "err":
						return errors.New("apply failed")
					case "prepare-fail":
						return nil
					}
					return nil
				},
				apps.WithCmdFlag(apps.FlagTypeString, "data", "", "csv path", ""),
				apps.WithCmdFlag(apps.FlagTypeString, "mode", "", "test mode", ""),
				apps.WithCmdFlag(apps.FlagTypeBool, "dry-run", false, "preview only", "dry_run"),
				apps.WithCmdPreparer(func(context.Context, *apps.BaseAppConf) error {
					fmt.Println("prepare:apply")
					if apps.GetConfStr("mode", "") == "prepare-fail" {
						return errors.New("apply prepare failed")
					}
					return nil
				})),
			apps.WithCommand("copy", "copy files",
				func(context.Context) error {
					fmt.Printf("run:copy tag=%q dry=%v\n", apps.GetConfStr("tag", ""), apps.GetConfBool("dry_run", false))
					return nil
				},
				apps.WithCmdFlag(apps.FlagTypeString, "tag", "", "tag key", ""),
				apps.WithCmdFlag(apps.FlagTypeBool, "dry-run", false, "preview only", "dry_run"),
				apps.WithCmdPreparer(func(context.Context, *apps.BaseAppConf) error { fmt.Println("prepare:copy"); return nil })),
		)

	// ----- 숨김 flag -----
	case "hidden":
		runner = nil
		opts = append(opts,
			apps.WithHiddenFlags("configName", "stage", "version"),
			apps.WithCustFlag(apps.FlagTypeString, "extra", "", "extra common flag", "extra", apps.Hidden()),
			apps.WithCommand("apply", "apply tags",
				func(context.Context) error {
					fmt.Printf("run:apply stage=%q extra=%q secret=%q data=%q\n",
						apps.GetConfStr("stage", ""), apps.GetConfStr("extra", ""), apps.GetConfStr("secret", ""), apps.GetConfStr("data", ""))
					return nil
				},
				apps.WithCmdFlag(apps.FlagTypeString, "data", "", "csv path", ""),
				apps.WithCmdFlag(apps.FlagTypeString, "secret", "", "hidden command flag", "", apps.Hidden())))
	case "hidden-unknown":
		runner = nil
		opts = append(opts, apps.WithHiddenFlags("nope"),
			apps.WithCommand("a", "a", func(context.Context) error { return nil }))
	case "hidden-order": // WithHiddenFlags 가 WithCustFlag 재정의보다 앞에 있어도 숨겨져야 한다
		runner = nil
		opts = append(opts,
			apps.WithHiddenFlags("stage"),
			apps.WithCustFlag(apps.FlagTypeString, "stage", "local", "runtime stage", "stage"),
			apps.WithCommand("a", "a", func(context.Context) error { return nil }))

	// ----- 서브커맨드 등록 오류 -----
	case "cmd-dup":
		runner = nil
		noop := func(context.Context) error { return nil }
		opts = append(opts, apps.WithCommand("a", "a", noop), apps.WithCommand("a", "again", noop))
	case "cmd-flag-conflict": // 공통 flag(verbose) 와 이름 충돌
		runner = nil
		opts = append(opts, apps.WithCommand("a", "a", func(context.Context) error { return nil },
			apps.WithCmdFlag(apps.FlagTypeBool, "verbose", false, "dup", "")))
	case "cmd-confkey-conflict": // 공통 설정 키(stage)와 충돌
		runner = nil
		opts = append(opts, apps.WithCommand("a", "a", func(context.Context) error { return nil },
			apps.WithCmdFlag(apps.FlagTypeString, "my-stage", "", "dup key", "stage")))
	case "cmd-with-runner": // runner 와 commands 동시 사용
		opts = append(opts, apps.WithCommand("a", "a", func(context.Context) error { return nil }))
	case "cmd-bad-name":
		runner = nil
		opts = append(opts, apps.WithCommand("-bad", "bad", func(context.Context) error { return nil }))
	case "cmd-nil-runner":
		runner = nil
		opts = append(opts, apps.WithCommand("a", "a", nil))

	// ----- 기본 환경변수 (custEnvs) -----
	case "conf-dump": // 공통 설정값을 출력한다
		runner = func(context.Context) error {
			c := apps.GetBaseAppConf()
			fmt.Printf("CONF console_log=%v log_prefix=%q log_base_path=%q stage=%q verbose=%v config_path=%q config_name=%q\n",
				c.ConsoleLog, c.LogPrefix, c.LogBasePath, c.Stage, c.Verbose, c.ConfigPath, c.ConfigName)
			fmt.Printf("CONFVAL from_file=%q\n", apps.GetConfStr("from_file", "none"))
			return nil
		}

	// ----- 로거 초기화 핸들러 (WithLoggerInitializer, InitLogger) -----
	case "loginit-order": // prepare 를 먼저 등록해도 로거 초기화가 항상 먼저 실행된다
		opts = append(opts,
			apps.WithPreparer(func(context.Context, *apps.BaseAppConf) error { logs.Info("early-prepare"); return nil }),
			apps.WithLoggerInitializer(func(c *apps.BaseAppConf) error { return apps.InitLogger(c) }),
		)
		runner = func(context.Context) error { logs.Info("runner-info"); return nil }
	case "loginit-conditional": // 환경변수가 있을 때만 켠다
		opts = append(opts, apps.WithLoggerInitializer(func(c *apps.BaseAppConf) error {
			if os.Getenv("LOGINIT_ON") != "1" {
				return nil
			}
			return apps.InitLogger(c, logs.WithConsoleFlag(false), logs.WithLevel(slog.LevelDebug))
		}))
		runner = func(context.Context) error {
			logs.Debug("runner-debug")
			fmt.Println("default-logger-nil", logs.Default() == nil)
			return nil
		}
	case "loginit-command": // 서브커맨드별로 다르게 초기화한다
		runner = nil
		opts = append(opts,
			apps.WithLoggerInitializer(func(c *apps.BaseAppConf) error {
				if apps.CommandName() != "a" {
					return nil
				}
				return apps.InitLogger(c)
			}),
			apps.WithCommand("a", "a", func(context.Context) error { logs.Info("cmd-a-log"); return nil }),
			apps.WithCommand("b", "b", func(context.Context) error { logs.Info("cmd-b-log"); return nil }),
		)
	case "loginit-error":
		opts = append(opts, apps.WithLoggerInitializer(func(*apps.BaseAppConf) error { return errors.New("init failed") }))
		runner = func(context.Context) error { fmt.Println("runner-ran"); return nil }
	case "loginit-twice": // 다시 호출하면 이전 파일은 닫고 새 파일을 쓴다
		opts = append(opts,
			apps.WithLoggerInitializer(func(c *apps.BaseAppConf) error {
				if err := apps.InitLogger(c); err != nil {
					return err
				}
				logs.Info("m1")
				c2 := *c
				c2.LogPrefix = "second"
				return apps.InitLogger(&c2)
			}),
			apps.WithFinalizer(func(context.Context) { logs.Info("finalizer-log") }),
		)
		runner = func(context.Context) error { logs.Info("m2"); return nil }

	// ----- 기본 로거 초기화 핸들러 (DefaultLoggerInitializer) -----
	case "loginit-default": // 콘솔 로그는 stdout 으로 (테스트에서 구분하기 위해 LOG: 접두어 없이 메시지로 확인)
		opts = append(opts,
			apps.WithLoggerInitializer(apps.DefaultLoggerInitializer()),
			apps.WithPreparer(func(context.Context, *apps.BaseAppConf) error { logs.Info("prepare-log"); return nil }),
			apps.WithFinalizer(func(context.Context) { logs.Info("finalizer-log") }),
		)
		runner = func(context.Context) error { logs.Info("runner-info"); logs.Debug("runner-debug"); return nil }
	case "loginit-sandbox": // 핸들러가 로그 경로를 앱 샌드박스 경로로 바꾼다 (iOS 처럼 cwd 에 쓸 수 없는 환경)
		opts = append(opts,
			apps.WithArgs(nil),
			apps.WithLoggerInitializer(func(c *apps.BaseAppConf) error {
				c.LogBasePath = os.Getenv("APPS_TEST_LOGDIR")
				return apps.InitLogger(c)
			}))
		runner = func(context.Context) error { logs.Info("runner-info"); return nil }
	case "loginit-none": // 로거를 만들지 않는다. 로그 호출은 아무것도 하지 않고, 로그 디렉터리도 만들지 않는다
		opts = append(opts, apps.WithArgs(nil), apps.WithLoggerInitializer(func(*apps.BaseAppConf) error { return nil }))
		runner = func(context.Context) error { logs.Info("runner-info"); return nil }
	case "loginit-default-stderr": // 콘솔 출력 대상을 stderr 로 바꾼다
		opts = append(opts, apps.WithLoggerInitializer(apps.DefaultLoggerInitializer(logs.WithConsoleWriter(os.Stderr))))
		runner = func(context.Context) error { logs.Info("runner-info"); return nil }
	case "loginit-default-prepare-fail": // prepare 실패여도 로그 파일이 닫히고 종료한다
		opts = append(opts, apps.WithLoggerInitializer(apps.DefaultLoggerInitializer()), apps.WithPreparer(func(context.Context, *apps.BaseAppConf) error {
			logs.Info("prepare-log")
			return errors.New("prepare failed")
		}))
	case "no-loginit": // WithLoggerInitializer 가 없으면 apps 는 logs 를 건드리지 않는다
		runner = func(context.Context) error {
			logs.Info("runner-info")
			fmt.Println("default-logger-nil", logs.Default() == nil)
			return nil
		}

	// ----- WithArgs : 프로세스 인자를 파싱하지 않는 앱 (iOS 등) -----
	case "args-none": // 인자를 파싱하지 않는다
		opts = append(opts, apps.WithArgs(nil))
		runner = func(context.Context) error {
			fmt.Printf("run:args verbose=%v positional=%v\n", apps.GetConfBool("verbose", false), pflagArgs())
			return nil
		}
	case "args-explicit": // 지정한 인자만 파싱한다
		opts = append(opts, apps.WithArgs([]string{"--verbose"}))
		runner = func(context.Context) error {
			fmt.Printf("run:args verbose=%v positional=%v\n", apps.GetConfBool("verbose", false), pflagArgs())
			return nil
		}
	case "args-command": // 서브커맨드도 지정한 인자로 선택한다
		opts = append(opts, apps.WithArgs([]string{"go", "--dry-run"}), apps.WithCommand("go", "go command",
			func(context.Context) error {
				fmt.Printf("run:go cmd=%s dry=%v\n", apps.CommandName(), apps.GetConfBool("dry_run", false))
				return nil
			},
			apps.WithCmdFlag(apps.FlagTypeBool, "dry-run", false, "preview only", "dry_run")))
		runner = nil

	default:
		o, r, ok := buildLifecycleScenario(name, opts, runner)
		if !ok {
			panic("unknown scenario: " + name)
		}
		opts, runner = o, r
	}

	return opts, runner
}

// ---------------------------------------------------------------------------
// 실행 도구
// ---------------------------------------------------------------------------

type result struct {
	stdout string
	stderr string
	exit   int
}

func (r result) lines() []string { return strings.Split(strings.TrimSpace(r.stdout), "\n") }

func (r result) count(line string) int {
	n := 0
	for _, l := range r.lines() {
		if strings.TrimSpace(l) == line {
			n++
		}
	}
	return n
}

// index : stdout 에서 prefix 로 시작하는 첫 줄의 위치 (없으면 -1)
func (r result) index(prefix string) int {
	for i, l := range r.lines() {
		if strings.HasPrefix(strings.TrimSpace(l), prefix) {
			return i
		}
	}
	return -1
}

type proc struct {
	t      *testing.T
	cmd    *exec.Cmd
	cancel context.CancelFunc

	mu     sync.Mutex
	stdout strings.Builder
	stderr strings.Builder

	readyCh chan struct{}
	doneIO  sync.WaitGroup
}

func startScenario(t *testing.T, scenario string, args ...string) *proc {
	t.Helper()
	return startScenarioEnv(t, scenario, nil, args...)
}

// startScenarioEnv : startScenario 에 환경변수(KEY=VALUE)를 추가로 전달한다.
func startScenarioEnv(t *testing.T, scenario string, env []string, args ...string) *proc {
	t.Helper()
	return startScenarioFull(t, t.TempDir(), scenario, env, args...)
}

// startScenarioIn : 지정한 디렉터리를 작업 디렉터리로 실행한다.
func startScenarioIn(t *testing.T, dir, scenario string, args ...string) *proc {
	t.Helper()
	return startScenarioFull(t, dir, scenario, nil, args...)
}

func startScenarioFull(t *testing.T, dir, scenario string, env []string, args ...string) *proc {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Dir = dir // 설정 파일·.env 없는 빈 디렉터리에서 실행
	cmd.Env = append(os.Environ(),
		envHelper+"=1",
		envScenario+"="+scenario,
		envArgs+"="+strings.Join(args, argSep),
	)
	cmd.Env = append(cmd.Env, env...)

	outPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	errPipe, err := cmd.StderrPipe()
	if err != nil {
		t.Fatalf("stderr pipe: %v", err)
	}

	p := &proc{t: t, cmd: cmd, cancel: cancel, readyCh: make(chan struct{})}

	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	var readyOnce sync.Once
	p.doneIO.Add(2)
	go func() {
		defer p.doneIO.Done()
		sc := bufio.NewScanner(outPipe)
		for sc.Scan() {
			line := sc.Text()
			p.mu.Lock()
			p.stdout.WriteString(line)
			p.stdout.WriteString("\n")
			p.mu.Unlock()
			if strings.TrimSpace(line) == markerReady {
				readyOnce.Do(func() { close(p.readyCh) })
			}
		}
		if err := sc.Err(); err != nil {
			t.Errorf("stdout scan: %v", err)
		}
	}()
	go func() {
		defer p.doneIO.Done()
		sc := bufio.NewScanner(errPipe)
		for sc.Scan() {
			p.mu.Lock()
			p.stderr.WriteString(sc.Text())
			p.stderr.WriteString("\n")
			p.mu.Unlock()
		}
		if err := sc.Err(); err != nil {
			t.Errorf("stderr scan: %v", err)
		}
	}()

	return p
}

// waitReady : 시나리오가 READY 를 출력할 때까지 대기
func (p *proc) waitReady() {
	p.t.Helper()
	select {
	case <-p.readyCh:
	case <-time.After(10 * time.Second):
		p.t.Fatalf("timeout waiting for READY\nstdout:\n%s\nstderr:\n%s", p.snapshot().stdout, p.snapshot().stderr)
	}
}

func (p *proc) signal(sig syscall.Signal) {
	p.t.Helper()
	if err := p.cmd.Process.Signal(sig); err != nil {
		p.t.Fatalf("signal %v: %v", sig, err)
	}
}

func (p *proc) snapshot() result {
	p.mu.Lock()
	defer p.mu.Unlock()
	return result{stdout: p.stdout.String(), stderr: p.stderr.String()}
}

// wait : 종료를 기다려 종료 코드와 출력을 반환 (제한 시간 안에 끝나지 않으면 테스트 실패)
func (p *proc) wait(timeout time.Duration) result {
	p.t.Helper()
	defer p.cancel()

	done := make(chan error, 1)
	go func() {
		p.doneIO.Wait() // 파이프를 모두 읽은 뒤에 Wait
		done <- p.cmd.Wait()
	}()

	select {
	case err := <-done:
		r := p.snapshot()
		if err == nil {
			r.exit = 0
		} else {
			var ee *exec.ExitError
			if !errors.As(err, &ee) {
				p.t.Fatalf("wait: %v", err)
			}
			r.exit = ee.ExitCode()
		}
		return r
	case <-time.After(timeout):
		_ = p.cmd.Process.Kill()
		r := p.snapshot()
		p.t.Fatalf("process did not exit within %v (hung)\nstdout:\n%s\nstderr:\n%s", timeout, r.stdout, r.stderr)
		return r
	}
}

func run(t *testing.T, scenario string, args ...string) result {
	t.Helper()
	return startScenario(t, scenario, args...).wait(20 * time.Second)
}

// runEnv : 환경변수(KEY=VALUE)를 지정하여 실행한다.
func runEnv(t *testing.T, scenario string, env []string, args ...string) result {
	t.Helper()
	return startScenarioEnv(t, scenario, env, args...).wait(20 * time.Second)
}

func requireExit(t *testing.T, r result, want int) {
	t.Helper()
	if r.exit != want {
		t.Fatalf("exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", r.exit, want, r.stdout, r.stderr)
	}
}

func requireContains(t *testing.T, s, sub, what string) {
	t.Helper()
	if !strings.Contains(s, sub) {
		t.Fatalf("%s does not contain %q\n%s", what, sub, s)
	}
}

// ---------------------------------------------------------------------------
// 종료 코드
// ---------------------------------------------------------------------------

func TestExitCodes(t *testing.T) {
	tests := []struct {
		name     string
		scenario string
		args     []string
		want     int
		contains string // stdout RESULT 줄에 포함되어야 할 문자열
	}{
		{"ok", "ok", nil, apps.ExitCodeOK, "code=0 err=<nil>"},
		{"version", "ok", []string{"--version"}, apps.ExitCodeOK, ""},
		{"runner code without error", "runner-3", nil, 3, "code=3 err=<nil>"},
		{"runner error without code", "runner-0-err", nil, apps.ExitCodeFail, "err=runner failed"},
		{"runner error keeps its code", "runner-4-err", nil, 4, "code=4 err=runner failed"},
		{"wrapped ExitError keeps its code", "runner-wrapped-6", nil, 6, "code=6 err=inner"},
		{"ExitError code 0 with error is corrected", "runner-exit0-err", nil, apps.ExitCodeFail, "err=runner failed"},
		{"prepare ExitError", "prepare-exit-5", nil, 5, "code=5 err=prepare failed"},
		{"prepare failure", "prepare-fail", nil, apps.ExitCodeFail, "err=prepare failed"},
		{"flag default type mismatch", "bad-flag-default", nil, apps.ExitCodeFail, "default must be bool"},
		{"required config missing", "config-required", nil, apps.ExitCodeFail, "fail to read config"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := run(t, tc.scenario, tc.args...)
			requireExit(t, r, tc.want)
			if tc.contains != "" {
				requireContains(t, r.stdout, tc.contains, "stdout")
			}
		})
	}
}

func TestExitError(t *testing.T) {
	inner := errors.New("inner")
	err := apps.NewExitError(3, inner)

	if !errors.Is(err, inner) {
		t.Errorf("errors.Is(NewExitError(3, inner), inner) = false, want true (Unwrap)")
	}
	var ee *apps.ExitError
	if !errors.As(fmt.Errorf("wrap: %w", err), &ee) || ee.Code != 3 {
		t.Errorf("errors.As through wrapping failed: ee=%v", ee)
	}
	if err.Error() != "inner" {
		t.Errorf("Error() = %q, want %q", err.Error(), "inner")
	}
	if got := apps.NewExitError(3, nil).Error(); got != "exit code 3" {
		t.Errorf("Error() with nil Err = %q, want %q", got, "exit code 3")
	}
}

func TestFinalizerRunsOnPrepareFailure(t *testing.T) {
	r := run(t, "prepare-fail")
	requireExit(t, r, apps.ExitCodeFail)
	if r.count("finalize") != 1 {
		t.Fatalf("finalize count = %d, want 1\n%s", r.count("finalize"), r.stdout)
	}
}

func TestExitCodeConstants(t *testing.T) {
	if apps.ExitCodeOK != 0 || apps.ExitCodeFail != 1 {
		t.Fatalf("OK=%d Fail=%d", apps.ExitCodeOK, apps.ExitCodeFail)
	}
	// pflag 은 잘못된 플래그에 os.Exit(2) 를 쓴다. 사용법 오류는 어디서 발생하든 같은 코드여야 한다.
	if apps.ExitCodeUsage != 2 {
		t.Fatalf("Usage=%d, want 2 (same as pflag's exit code for flag errors)", apps.ExitCodeUsage)
	}
	if apps.ExitCodeUsage == apps.ExitCodeFail {
		t.Fatalf("ExitCodeUsage must differ from ExitCodeFail")
	}
	if apps.ExitCodeSigInt != 130 || apps.ExitCodeSigTerm != 143 {
		t.Fatalf("SigInt=%d SigTerm=%d, want 130/143 (128 + signal number)", apps.ExitCodeSigInt, apps.ExitCodeSigTerm)
	}
	if apps.ExitCodeSigInt != 128+int(syscall.SIGINT) || apps.ExitCodeSigTerm != 128+int(syscall.SIGTERM) {
		t.Fatalf("signal exit codes must be 128 + signal number")
	}
}

// ---------------------------------------------------------------------------
// 서브커맨드
// ---------------------------------------------------------------------------

func TestCommandRunsWithOwnFlags(t *testing.T) {
	r := run(t, "commands", "apply", "--data", "x.csv", "--dry-run")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, `run:apply data="x.csv" dry=true verbose=false args=[] cmd=apply`, "stdout")

	// 실행 순서 : 공통 prepare → 서브커맨드 prepare → runner → finalizer
	order := []string{"prepare:common", "prepare:apply", "run:apply", "finalize"}
	last := -1
	for _, step := range order {
		i := r.index(step)
		if i < 0 || i <= last {
			t.Fatalf("step %q out of order (index=%d, previous=%d)\n%s", step, i, last, r.stdout)
		}
		last = i
	}
	if r.index("prepare:copy") >= 0 || r.index("run:copy") >= 0 {
		t.Fatalf("other command must not run\n%s", r.stdout)
	}
}

func TestCommandSameFlagNameInDifferentCommands(t *testing.T) {
	// --dry-run 은 apply, copy 에서 각각 정의되어 있다
	r := run(t, "commands", "copy", "--tag", "pick", "--dry-run")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, `run:copy tag="pick" dry=true`, "stdout")

	r = run(t, "commands", "copy", "--tag", "pick")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, `run:copy tag="pick" dry=false`, "stdout")
}

func TestCommandBoolFlagWithoutValue(t *testing.T) {
	r := run(t, "commands", "apply", "--dry-run")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, "dry=true", "stdout")
}

func TestCommandCommonFlagAfterCommand(t *testing.T) {
	r := run(t, "commands", "apply", "--verbose")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, "verbose=true", "stdout")
}

func TestCommandPositionalArgs(t *testing.T) {
	r := run(t, "commands", "apply", "extra1", "--data", "x.csv", "extra2")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, "args=[extra1 extra2]", "stdout")
}

func TestCommandRejectsFlagOfOtherCommand(t *testing.T) {
	// copy 에는 --data 가 없다 : pflag 가 unknown flag 로 종료 코드 2
	r := run(t, "commands", "copy", "--data", "x.csv")
	requireExit(t, r, apps.ExitCodeUsage) // pflag 의 os.Exit(2) 와 ExitCodeUsage 가 같은 값이어야 함
	requireContains(t, r.stderr, "unknown flag: --data", "stderr")
	requireContains(t, r.stderr, "Usage: apptest copy", "stderr")
	if r.index("run:copy") >= 0 {
		t.Fatalf("command must not run\n%s", r.stdout)
	}

	r = run(t, "commands", "apply", "--tag", "pick")
	requireExit(t, r, apps.ExitCodeUsage)
	requireContains(t, r.stderr, "unknown flag: --tag", "stderr")
}

func TestCommandUsageErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
		msg  string
	}{
		{"no command", nil, "command required"},
		{"only common flag", []string{"--verbose"}, "command required"},
		{"unknown command", []string{"bogus"}, `unknown command "bogus"`},
		{"common flag before command", []string{"--verbose", "apply"}, "command required"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := run(t, "commands", tc.args...)
			requireExit(t, r, apps.ExitCodeUsage)
			requireContains(t, r.stdout, "err="+tc.msg, "stdout")
			if r.index("run:") >= 0 {
				t.Fatalf("command must not run\n%s", r.stdout)
			}
		})
	}
}

func TestCommandRunnerResults(t *testing.T) {
	r := run(t, "commands", "apply", "--mode", "code3")
	requireExit(t, r, 3)
	requireContains(t, r.stdout, "code=3 err=<nil>", "stdout")

	r = run(t, "commands", "apply", "--mode", "err")
	requireExit(t, r, apps.ExitCodeFail)
	requireContains(t, r.stdout, "err=apply failed", "stdout")
	if r.count("finalize") != 1 {
		t.Fatalf("finalize count = %d, want 1", r.count("finalize"))
	}
}

func TestCommandPrepareFailure(t *testing.T) {
	r := run(t, "commands", "apply", "--mode", "prepare-fail")
	requireExit(t, r, apps.ExitCodeFail)
	requireContains(t, r.stdout, "err=apply prepare failed", "stdout")
	if r.index("run:apply") >= 0 {
		t.Fatalf("runner must not run after prepare failure\n%s", r.stdout)
	}
	if r.count("finalize") != 1 {
		t.Fatalf("finalize count = %d, want 1", r.count("finalize"))
	}
}

func TestCommandHelp(t *testing.T) {
	r := run(t, "commands", "--help")
	requireExit(t, r, 0)
	requireContains(t, r.stderr, "Commands:", "stderr")
	requireContains(t, r.stderr, "apply", "stderr")
	requireContains(t, r.stderr, "copy", "stderr")

	r = run(t, "commands", "apply", "--help")
	requireExit(t, r, 0)
	requireContains(t, r.stderr, "Usage: apptest apply", "stderr")
	requireContains(t, r.stderr, "--data", "stderr")
	requireContains(t, r.stderr, "--verbose", "stderr") // 공통 flag 도 함께 표시
	if strings.Contains(r.stderr, "--tag") {
		t.Fatalf("other command's flag must not be shown\n%s", r.stderr)
	}
}

func TestHiddenFlagsHelp(t *testing.T) {
	// 서브커맨드 도움말 : 숨김 flag 와 --version 은 보이지 않고, 나머지 공통 flag 와 서브커맨드 flag 는 보인다
	r := run(t, "hidden", "apply", "--help")
	requireExit(t, r, 0)
	for _, want := range []string{"--data", "--verbose", "--consoleLog", "--configPath"} {
		requireContains(t, r.stderr, want, "stderr")
	}
	for _, not := range []string{"--configName", "--stage", "--extra", "--secret", "--version"} {
		if strings.Contains(r.stderr, not) {
			t.Fatalf("%s must not be shown in command help\n%s", not, r.stderr)
		}
	}

	// 서브커맨드 없는 도움말 : --version 은 숨김으로 지정했으므로 보이지 않지만, 지정하지 않으면 보여야 한다 (아래 케이스)
	r = run(t, "hidden", "--help")
	requireExit(t, r, 0)
	requireContains(t, r.stderr, "Commands:", "stderr")
	for _, not := range []string{"--configName", "--stage", "--extra", "--version"} {
		if strings.Contains(r.stderr, not) {
			t.Fatalf("%s must not be shown\n%s", not, r.stderr)
		}
	}
}

func TestVersionFlagShownOnlyInTopLevelHelp(t *testing.T) {
	r := run(t, "commands", "--help")
	requireExit(t, r, 0)
	requireContains(t, r.stderr, "--version", "stderr")

	r = run(t, "commands", "apply", "--help")
	requireExit(t, r, 0)
	if strings.Contains(r.stderr, "--version") {
		t.Fatalf("--version must not be shown in command help\n%s", r.stderr)
	}
	// 도움말에서만 빠질 뿐 동작은 유지된다
	r = run(t, "commands", "apply", "--version")
	requireExit(t, r, 0)
	if r.count("prepare:apply") != 0 {
		t.Fatalf("--version must not run the command\n%s", r.stdout)
	}
}

func TestHiddenFlagsStillWork(t *testing.T) {
	r := run(t, "hidden", "apply", "--stage", "prod", "--extra", "x", "--secret", "s", "--data", "d.csv")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, `run:apply stage="prod" extra="x" secret="s" data="d.csv"`, "stdout")

	// 숨김 flag 의 기본값은 그대로
	r = run(t, "hidden", "apply")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, `stage="local"`, "stdout")
}

func TestHiddenFlagsRegistration(t *testing.T) {
	r := run(t, "hidden-unknown", "a")
	requireExit(t, r, apps.ExitCodeFail)
	requireContains(t, r.stdout, "unknown common flag --nope", "stdout")

	r = run(t, "hidden-order", "a", "--help")
	requireExit(t, r, 0)
	if strings.Contains(r.stderr, "--stage") {
		t.Fatalf("--stage must be hidden regardless of option order\n%s", r.stderr)
	}
}

func TestCommandRegistrationErrors(t *testing.T) {
	tests := []struct {
		scenario string
		msg      string
	}{
		{"cmd-dup", `duplicated command "a"`},
		{"cmd-flag-conflict", "conflicts with a common flag"},
		{"cmd-confkey-conflict", "conflicts with a common flag"},
		{"cmd-with-runner", "cannot be used together"},
		{"cmd-bad-name", "invalid command name"},
		{"cmd-nil-runner", "has no runner"},
	}

	for _, tc := range tests {
		t.Run(tc.scenario, func(t *testing.T) {
			r := run(t, tc.scenario, "a")
			requireExit(t, r, apps.ExitCodeFail)
			requireContains(t, r.stdout, tc.msg, "stdout")
		})
	}
}

// ---------------------------------------------------------------------------
// 시그널·서버 정지
// ---------------------------------------------------------------------------

func skipIfNoSignals(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("signal tests are not supported on windows")
	}
}

func TestSignalExitCode(t *testing.T) {
	skipIfNoSignals(t)

	// 비서버 : 실행 중 시그널
	// 서버 : 정지 대기 중 / prepare 실행 중 / runner 실행 중 시그널
	scenarios := []string{"sleep", "server-wait", "server-slow-prepare", "server-slow-runner"}
	signals := []struct {
		name string
		sig  syscall.Signal
		want int
	}{
		{"SIGINT", syscall.SIGINT, apps.ExitCodeSigInt},
		{"SIGTERM", syscall.SIGTERM, apps.ExitCodeSigTerm},
	}

	for _, sc := range scenarios {
		for _, s := range signals {
			t.Run(sc+"/"+s.name, func(t *testing.T) {
				p := startScenario(t, sc)
				p.waitReady()
				p.signal(s.sig)

				r := p.wait(10 * time.Second)
				requireExit(t, r, s.want)
				if r.count("finalize") != 1 {
					t.Fatalf("finalize count = %d, want 1 (must run exactly once)\n%s", r.count("finalize"), r.stdout)
				}
			})
		}
	}
}

func TestServerStop(t *testing.T) {
	tests := []struct {
		scenario string
		want     int
		contains string
	}{
		{"server-stop0", 0, "code=0"},
		{"server-stop7", 7, "code=7"}, // Stop(7) 후 Stop(9) : 먼저 도착한 코드
		{"server-early-stop", 5, "code=5"},
		{"server-double-early-stop", 5, "code=5"}, // 두 번째 Stop(6) 은 무시, 호출자가 막히지 않음
		{"server-runner-err", 2, "err=runner failed"},
	}

	for _, tc := range tests {
		t.Run(tc.scenario, func(t *testing.T) {
			r := run(t, tc.scenario)
			requireExit(t, r, tc.want)
			requireContains(t, r.stdout, tc.contains, "stdout")
			if r.count("finalize") != 1 {
				t.Fatalf("finalize count = %d, want 1\n%s", r.count("finalize"), r.stdout)
			}
		})
	}
}

func TestServerRunnerErrorDoesNotWait(t *testing.T) {
	// runner 가 error 를 반환하면 WaitAsServer 로 가지 않고 즉시 종료한다
	r := run(t, "server-runner-err")
	if r.index("Server is running") >= 0 {
		t.Fatalf("must not wait as server after runner error\n%s", r.stdout)
	}
}

// ---------------------------------------------------------------------------
// 기본 로거 초기화 핸들러 (DefaultLoggerInitializer)
// ---------------------------------------------------------------------------

func readLogFile(t *testing.T, dir, prefix string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, prefix+"-*.log"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("log files in %s = %v (err %v)", dir, matches, err)
	}
	b, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDefaultLoggerInitializerConsoleAndFile(t *testing.T) {
	dir := t.TempDir()
	r := run(t, "loginit-default", "--logBasePath="+dir, "--logPrefix=t")
	requireExit(t, r, apps.ExitCodeOK)

	// 기본 레벨은 Info : runner-debug 는 나오지 않는다
	for _, w := range []string{"prepare-log", "runner-info", "finalizer-log"} {
		requireContains(t, r.stdout, w, "console")
	}
	if strings.Contains(r.stdout, "runner-debug") {
		t.Fatalf("debug must be filtered without --verbose\n%s", r.stdout)
	}

	f := readLogFile(t, dir, "t")
	for _, w := range []string{"prepare-log", "runner-info", "finalizer-log"} {
		requireContains(t, f, w, "log file") // Finalizer 의 로그도 파일에 남는다 (파일은 마지막에 닫힘)
	}
}

func TestDefaultLoggerInitializerVerbose(t *testing.T) {
	dir := t.TempDir()
	r := run(t, "loginit-default", "--logBasePath="+dir, "--logPrefix=t", "--verbose")
	requireExit(t, r, apps.ExitCodeOK)
	requireContains(t, r.stdout, "runner-debug", "console")
	requireContains(t, readLogFile(t, dir, "t"), "runner-debug", "log file")
}

func TestDefaultLoggerInitializerConsoleOff(t *testing.T) {
	dir := t.TempDir()
	r := run(t, "loginit-default", "--logBasePath="+dir, "--logPrefix=t", "--consoleLog=false")
	requireExit(t, r, apps.ExitCodeOK)
	for _, w := range []string{"prepare-log", "runner-info", "finalizer-log"} {
		if strings.Contains(r.stdout, w) {
			t.Fatalf("console off but stdout has %q\n%s", w, r.stdout)
		}
	}
	requireContains(t, readLogFile(t, dir, "t"), "runner-info", "log file")
}

func TestDefaultLoggerInitializerDefaultPrefixIsAppName(t *testing.T) {
	dir := t.TempDir()
	r := run(t, "loginit-default", "--logBasePath="+dir, "--consoleLog=false")
	requireExit(t, r, apps.ExitCodeOK)
	requireContains(t, readLogFile(t, dir, "apptest"), "runner-info", "log file")
}

func TestDefaultLoggerInitializerNoFileWhenBasePathEmpty(t *testing.T) {
	// 자식 프로세스의 작업 디렉토리는 이 테스트와 같다 (패키지 디렉토리). ./logs 같은 기본 경로가 생기면 안 된다.
	before, _ := os.ReadDir(".")
	r := run(t, "loginit-default", "--logBasePath=", "--consoleLog=false")
	requireExit(t, r, apps.ExitCodeOK)
	after, _ := os.ReadDir(".")
	if len(after) != len(before) {
		t.Fatalf("files changed in cwd: before=%d after=%d", len(before), len(after))
	}
}

func TestDefaultLoggerInitializerConsoleWriterOption(t *testing.T) {
	dir := t.TempDir()
	r := run(t, "loginit-default-stderr", "--logBasePath="+dir, "--logPrefix=t")
	requireExit(t, r, apps.ExitCodeOK)
	requireContains(t, r.stderr, "runner-info", "stderr")
	if strings.Contains(r.stdout, "runner-info") {
		t.Fatalf("stdout must stay clean\n%s", r.stdout)
	}
}

func TestDefaultLoggerInitializerPrepareFailure(t *testing.T) {
	dir := t.TempDir()
	r := run(t, "loginit-default-prepare-fail", "--logBasePath="+dir, "--logPrefix=t", "--consoleLog=false")
	requireExit(t, r, apps.ExitCodeFail)
	requireContains(t, readLogFile(t, dir, "t"), "prepare-log", "log file")
}

func TestDefaultLoggerInitializerOpenFailure(t *testing.T) {
	file := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// 로그 디렉토리 자리에 일반 파일이 있으면 열 수 없다
	r := run(t, "loginit-default", "--logBasePath="+filepath.Join(file, "sub"))
	requireExit(t, r, apps.ExitCodeFail)
	requireContains(t, r.stdout, "open log file", "result")
}

func TestWithoutLoggerInitializerLeavesLogsUntouched(t *testing.T) {
	r := run(t, "no-loginit", "--logBasePath="+t.TempDir())
	requireExit(t, r, apps.ExitCodeOK)
	requireContains(t, r.stdout, "default-logger-nil true", "result")
	if strings.Contains(r.stdout, "runner-info") {
		t.Fatalf("logs must stay silent\n%s", r.stdout)
	}
}

// ---------------------------------------------------------------------------
// 기본 환경변수 (APP_*)
// ---------------------------------------------------------------------------

func confLine(t *testing.T, r result) string {
	t.Helper()
	for _, l := range r.lines() {
		if strings.HasPrefix(l, "CONF ") {
			return l
		}
	}
	t.Fatalf("no CONF line\nstdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
	return ""
}

func TestDefaultConfWithoutEnv(t *testing.T) {
	r := run(t, "conf-dump")
	requireExit(t, r, apps.ExitCodeOK)
	want := `CONF console_log=true log_prefix="" log_base_path="./logs" stage="local" verbose=false config_path="./config/" config_name="app"`
	if got := confLine(t, r); got != want {
		t.Fatalf("defaults\n got: %s\nwant: %s", got, want)
	}
}

func TestDefaultEnvVars(t *testing.T) {
	cases := []struct {
		env  string
		want string
	}{
		{"APP_CONSOLE_LOG=false", "console_log=false"},
		{"APP_LOG_PREFIX=pp", `log_prefix="pp"`},
		{"APP_LOG_BASE_PATH=/env/logs", `log_base_path="/env/logs"`},
		{"APP_STAGE=prod", `stage="prod"`},
		{"APP_VERBOSE=true", "verbose=true"},
		{"APP_CONFIG_PATH=/env/conf", `config_path="/env/conf"`},
		{"APP_CONFIG_NAME=envname", `config_name="envname"`},
	}
	for _, c := range cases {
		t.Run(c.env, func(t *testing.T) {
			r := runEnv(t, "conf-dump", []string{c.env})
			requireExit(t, r, apps.ExitCodeOK)
			requireContains(t, confLine(t, r), c.want, c.env)
		})
	}
}

func TestEnvOverridesFlag(t *testing.T) {
	r := runEnv(t, "conf-dump", []string{"APP_LOG_BASE_PATH=/env"}, "--logBasePath=/flag")
	requireExit(t, r, apps.ExitCodeOK)
	requireContains(t, confLine(t, r), `log_base_path="/env"`, "env must win over flag")
}

func TestEmptyEnvVarIsIgnored(t *testing.T) {
	r := runEnv(t, "conf-dump", []string{"APP_LOG_BASE_PATH=", "APP_STAGE="}, "--logBasePath=/flag")
	requireExit(t, r, apps.ExitCodeOK)
	line := confLine(t, r)
	requireContains(t, line, `log_base_path="/flag"`, "empty env keeps flag")
	requireContains(t, line, `stage="local"`, "empty env keeps default")
}

// APP_CONFIG_PATH / APP_CONFIG_NAME 으로 지정한 설정 파일이 실제로 읽히는지
func TestConfigPathAndNameEnvLoadFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "envname.yaml"), []byte("from_file: loaded\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := runEnv(t, "conf-dump", []string{"APP_CONFIG_PATH=" + dir, "APP_CONFIG_NAME=envname"})
	requireExit(t, r, apps.ExitCodeOK)
	requireContains(t, r.stdout, `from_file="loaded"`, "config file selected by env")
}

// 기본 로거 초기화 핸들러가 환경변수(APP_*)를 반영하는지
func TestDefaultLoggerInitializerHonorsEnv(t *testing.T) {
	dir := t.TempDir()
	r := runEnv(t, "loginit-default", []string{
		"APP_LOG_BASE_PATH=" + dir, "APP_LOG_PREFIX=envp", "APP_CONSOLE_LOG=false", "APP_VERBOSE=true",
	})
	requireExit(t, r, apps.ExitCodeOK)
	if strings.Contains(r.stdout, "runner-info") {
		t.Fatalf("APP_CONSOLE_LOG=false but console has log\n%s", r.stdout)
	}
	f := readLogFile(t, dir, "envp")
	requireContains(t, f, "runner-info", "log file")
	requireContains(t, f, "runner-debug", "APP_VERBOSE=true must enable debug")
}

// ---------------------------------------------------------------------------
// 로거 초기화 핸들러 (WithLoggerInitializer, InitLogger)
// ---------------------------------------------------------------------------

func TestLoggerInitializerRunsBeforeAllPreparers(t *testing.T) {
	dir := t.TempDir()
	r := run(t, "loginit-order", "--logBasePath="+dir, "--logPrefix=t")
	requireExit(t, r, apps.ExitCodeOK)
	requireContains(t, r.stdout, "early-prepare", "console") // 먼저 등록한 prepare 의 로그도 남는다
	requireContains(t, readLogFile(t, dir, "t"), "early-prepare", "log file")
}

func TestLoggerInitializerConditional(t *testing.T) {
	dir := t.TempDir()

	// 조건 불충족 : logs 는 아무것도 하지 않는다
	r := run(t, "loginit-conditional", "--logBasePath="+dir)
	requireExit(t, r, apps.ExitCodeOK)
	requireContains(t, r.stdout, "default-logger-nil true", "off")
	if m, _ := filepath.Glob(filepath.Join(dir, "*.log")); len(m) != 0 {
		t.Fatalf("no log file expected: %v", m)
	}

	// 조건 충족 : 설정 + 호출 측 옵션(콘솔 끔, Debug 레벨)
	r = runEnv(t, "loginit-conditional", []string{"LOGINIT_ON=1"}, "--logBasePath="+dir, "--logPrefix=t")
	requireExit(t, r, apps.ExitCodeOK)
	requireContains(t, r.stdout, "default-logger-nil false", "on")
	if strings.Contains(r.stdout, "runner-debug") {
		t.Fatalf("console must be off by option\n%s", r.stdout)
	}
	requireContains(t, readLogFile(t, dir, "t"), "runner-debug", "log file") // verbose 없이도 옵션으로 Debug
}

func TestLoggerInitializerPerCommand(t *testing.T) {
	dir := t.TempDir()
	r := run(t, "loginit-command", "a", "--logBasePath="+dir, "--logPrefix=t")
	requireExit(t, r, apps.ExitCodeOK)
	requireContains(t, r.stdout, "cmd-a-log", "command a")
	requireContains(t, readLogFile(t, dir, "t"), "cmd-a-log", "log file")

	dir2 := t.TempDir()
	r = run(t, "loginit-command", "b", "--logBasePath="+dir2, "--logPrefix=t")
	requireExit(t, r, apps.ExitCodeOK)
	if strings.Contains(r.stdout, "cmd-b-log") {
		t.Fatalf("command b must not init logger\n%s", r.stdout)
	}
	if m, _ := filepath.Glob(filepath.Join(dir2, "*.log")); len(m) != 0 {
		t.Fatalf("no log file expected for b: %v", m)
	}
}

func TestLoggerInitializerErrorStopsAndFinalizes(t *testing.T) {
	r := run(t, "loginit-error")
	requireExit(t, r, apps.ExitCodeFail)
	requireContains(t, r.stdout, "init failed", "result")
	if strings.Contains(r.stdout, "runner-ran") {
		t.Fatalf("runner must not run\n%s", r.stdout)
	}
	if r.count("finalize") != 1 {
		t.Fatalf("finalize count = %d\n%s", r.count("finalize"), r.stdout)
	}
}

func TestInitLoggerBadPath(t *testing.T) {
	file := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r := run(t, "loginit-order", "--logBasePath="+filepath.Join(file, "sub"))
	requireExit(t, r, apps.ExitCodeFail)
	requireContains(t, r.stdout, "open log file", "result")
}

func TestInitLoggerTwiceClosesPrevious(t *testing.T) {
	dir := t.TempDir()
	r := run(t, "loginit-twice", "--logBasePath="+dir, "--logPrefix=first", "--consoleLog=false")
	requireExit(t, r, apps.ExitCodeOK)

	first := readLogFile(t, dir, "first")
	second := readLogFile(t, dir, "second")
	if !strings.Contains(first, "m1") || strings.Contains(first, "m2") {
		t.Fatalf("first file:\n%s", first)
	}
	if !strings.Contains(second, "m2") || !strings.Contains(second, "finalizer-log") {
		t.Fatalf("second file:\n%s", second)
	}
}

// ---------------------------------------------------------------------------
// WithArgs : 호출자가 프로세스 인자를 통제하지 못하는 환경 (iOS 앱 등)
// ---------------------------------------------------------------------------

func pflagArgs() []string { return pflag.Args() }

// 기본 동작은 알 수 없는 flag 에서 pflag 가 프로세스를 종료 코드 2 로 끝낸다. (WithArgs 가 필요한 이유)
func TestUnknownProcessArgExitsByDefault(t *testing.T) {
	r := run(t, "ok", "-NSDocumentRevisionsDebugMode", "YES")
	requireExit(t, r, apps.ExitCodeUsage)
	requireContains(t, r.stderr, "unknown shorthand flag", "stderr")
}

func TestWithArgsIgnoresProcessArgs(t *testing.T) {
	// Xcode, simctl, devicectl 이 붙이는 시스템 인자와 알 수 없는 flag 가 있어도 시작한다.
	tests := [][]string{
		{"-NSDocumentRevisionsDebugMode", "YES"},
		{"-NSShowNonLocalizedStrings", "YES"}, // 'h' 를 포함한 단축 flag 묶음이라 인자를 무시하는 방식으로는 도움말 종료가 된다
		{"-AppleLanguages", "(en)", "-foo", "bar", "--unknown"},
		{"--help"},
		{"--version"},
	}
	for _, args := range tests {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			r := run(t, "args-none", args...)
			requireExit(t, r, 0)
			requireContains(t, r.stdout, "run:args verbose=false positional=[]", "stdout")
		})
	}
}

func TestWithArgsParsesGivenArgsOnly(t *testing.T) {
	r := run(t, "args-explicit", "-foo", "bar", "--version")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, "run:args verbose=true positional=[]", "stdout")
}

func TestWithArgsSelectsCommand(t *testing.T) {
	r := run(t, "args-command", "-NSDocumentRevisionsDebugMode", "YES")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, "run:go cmd=go dry=true", "stdout")
}

// 서브커맨드가 없는 앱에 위치 인자가 남아도 오류 없이 시작한다.
func TestPositionalArgsWithoutCommand(t *testing.T) {
	r := run(t, "ok", "extra1", "extra2")
	requireExit(t, r, 0)
	requireContains(t, r.stdout, "code=0 err=<nil>", "stdout")
}

// 로그 경로는 핸들러 안에서 BaseAppConf.LogBasePath 로 바꿀 수 있다. (기본값 ./logs 는 cwd 상대 경로이다)
func TestLoggerBasePathOverriddenByInitializer(t *testing.T) {
	sandbox := filepath.Join(t.TempDir(), "sandbox", "logs")
	r := runEnv(t, "loginit-sandbox", []string{"APPS_TEST_LOGDIR=" + sandbox, "APP_CONSOLE_LOG=false"}, "-NSDocumentRevisionsDebugMode", "YES")
	requireExit(t, r, apps.ExitCodeOK)
	requireContains(t, readLogFile(t, sandbox, "apptest"), "runner-info", "log file")
}

// 로거를 만들지 않으면 logs 호출은 무해하고 cwd 에 로그 디렉터리를 만들지 않는다.
func TestNoLoggerCreatesNoLogDir(t *testing.T) {
	dir := t.TempDir()
	p := startScenarioIn(t, dir, "loginit-none")
	r := p.wait(20 * time.Second)
	requireExit(t, r, apps.ExitCodeOK)
	if _, err := os.Stat(filepath.Join(dir, "logs")); !os.IsNotExist(err) {
		t.Fatalf("logs dir must not be created (stat err = %v)", err)
	}
}

// 같은 프로세스에서 CreateAndRun 을 여러 번 불러도 flag 중복 등록으로 패닉이 나지 않고,
// 매번 그 호출의 인자와 flag 로 설정이 새로 정해진다.
func TestCreateAndRunTwiceInOneProcess(t *testing.T) {
	t.Setenv("APP_LOG_BASE_PATH", t.TempDir())

	run := func(stage string) string {
		t.Helper()
		var got string
		opts := []apps.AppOption{
			apps.WithConfigRequired(false),
			apps.WithArgs([]string{"--stage", stage}),
		}
		code, err := apps.CreateAndRun("apptest", func(context.Context) error {
			got = apps.GetConfStr("stage", "")
			return nil
		}, opts...)
		if code != 0 || err != nil {
			t.Fatalf("CreateAndRun(%s) = %d, %v", stage, code, err)
		}
		return got
	}

	if got := run("first"); got != "first" {
		t.Fatalf("첫 실행 stage = %q, want first", got)
	}
	if got := run("second"); got != "second" {
		t.Fatalf("둘째 실행 stage = %q, want second", got)
	}
}

// ---------------------------------------------------------------------------
// 파일 로그 분할과 보관 (log_rotate, log_max_files, log_max_size)
// ---------------------------------------------------------------------------

func logFileNames(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

func TestLogRotateFileNames(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		pattern string
	}{
		{nil, "t-????????.log"},                          // 기본 : 지금과 같은 이름
		{[]string{"--logRotate=none"}, "t-????????.log"}, // 분할 안 함
		{[]string{"--logRotate=daily"}, "t-????????.log"},
		{[]string{"--logRotate=hourly"}, "t-????????-??.log"},
	} {
		dir := t.TempDir()
		args := append([]string{"--logBasePath=" + dir, "--logPrefix=t", "--consoleLog=false"}, tc.args...)
		requireExit(t, run(t, "loginit-default", args...), apps.ExitCodeOK)
		files := logFileNames(t, dir)
		if len(files) != 1 {
			t.Fatalf("%v: files = %v", tc.args, files)
		}
		if ok, _ := filepath.Match(tc.pattern, files[0]); !ok {
			t.Fatalf("%v: file %q does not match %q", tc.args, files[0], tc.pattern)
		}
	}
}

// 보관 개수를 넘으면 같은 prefix 의 오래된 파일만 지운다. 설정하지 않으면 아무것도 지우지 않는다.
func TestLogMaxFilesRemovesOldFilesOfSamePrefixOnly(t *testing.T) {
	setup := func() string {
		dir := t.TempDir()
		for _, n := range []string{"t-20200101.log", "t-20200102.log", "t-20200103.log", "t-api-20200101.log", "other-20200101.log", "t-20200101.log.gz"} {
			if err := os.WriteFile(filepath.Join(dir, n), []byte("old\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}

	dir := setup()
	requireExit(t, run(t, "loginit-default", "--logBasePath="+dir, "--logPrefix=t", "--consoleLog=false"), apps.ExitCodeOK)
	if got := logFileNames(t, dir); len(got) != 7 {
		t.Fatalf("nothing may be deleted by default: %v", got)
	}

	dir = setup()
	requireExit(t, run(t, "loginit-default", "--logBasePath="+dir, "--logPrefix=t", "--consoleLog=false", "--logMaxFiles=2"), apps.ExitCodeOK)
	got := logFileNames(t, dir)
	for _, gone := range []string{"t-20200101.log", "t-20200102.log"} {
		if slices.Contains(got, gone) {
			t.Fatalf("%s must be deleted: %v", gone, got)
		}
	}
	for _, kept := range []string{"t-20200103.log", "t-api-20200101.log", "other-20200101.log", "t-20200101.log.gz"} {
		if !slices.Contains(got, kept) {
			t.Fatalf("%s must be kept: %v", kept, got)
		}
	}
	if len(got) != 5 { // 위 네 개 + 오늘 파일
		t.Fatalf("files = %v", got)
	}
}

func TestLogFileSettingsInvalidValuesFailStart(t *testing.T) {
	for _, arg := range []string{"--logRotate=weekly", "--logMaxFiles=-1", "--logMaxFiles=x", "--logMaxSize=abc", "--logMaxSize=-1"} {
		dir := t.TempDir()
		r := run(t, "loginit-default", "--logBasePath="+dir, "--consoleLog=false", arg)
		requireExit(t, r, apps.ExitCodeFail)
		if got := logFileNames(t, dir); len(got) != 0 {
			t.Fatalf("%s: no file may be created: %v", arg, got)
		}
	}
}
