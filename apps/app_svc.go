package apps

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/spf13/pflag"

	"github.com/rcnd-labs/rcnd-go/ctxs"
	"github.com/rcnd-labs/rcnd-go/logs"
	"github.com/rcnd-labs/rcnd-go/utils"
)

// PrepareHandler : 설정 로딩 뒤 실행하는 초기화 핸들러. ctx 는 루트 컨텍스트이다.
type PrepareHandler func(ctx context.Context, baseAppConf *BaseAppConf) error

// LoggerInitHandler : 로거 초기화 핸들러. 모든 prepare 보다 먼저 호출된다. (WithLoggerInitializer)
type LoggerInitHandler func(baseAppConf *BaseAppConf) error

// FinalizeHandler : 종료 핸들러. ctx 는 루트 컨텍스트의 값을 유지하되 취소되지 않았고,
// 모든 Finalizer 가 공유하는 마감(shutdown_timeout)이 있다. (루트 컨텍스트는 이미 취소된 뒤이므로 그대로 넘기지 않는다)
type FinalizeHandler func(ctx context.Context)

// RunHandler : 앱의 핵심 로직. ctx 는 루트 컨텍스트이며, 종료 요청(시그널, Stop)을 받으면 취소된다.
type RunHandler func(ctx context.Context) error
type UsageHandler func()

// CommandRunHandler : 서브커맨드 실행 handler. ctx 는 루트 컨텍스트이다.
// 종료 코드를 지정하려면 NewExitError 로 만든 error 를 반환한다.
type CommandRunHandler func(ctx context.Context) error

type FlagType string

const (
	FlagTypeString FlagType = "string"
	FlagTypeBool   FlagType = "bool"
)

type RunType string
type StageType string

const (
	RunAsServer RunType = "SERVER"
	RunAsNormal RunType = "NORMAL"
)

const (
	StageTypeLocal StageType = "local"
	StageTypeDev   StageType = "dev"
	StageTypeStg   StageType = "stg"
	StageTypeProd  StageType = "prod"
)

// cmdSvc : 서브커맨드 정의. flag 와 prepare 는 해당 서브커맨드가 선택되었을 때만 적용된다.
type cmdSvc struct {
	name      string
	desc      string
	runner    CommandRunHandler
	prepares  []PrepareHandler
	custFlags []*custFlag
}

type appSvc struct {
	appName      string
	appVersion   string
	buildVersion string
	stage        string
	instanceID   string
	startDt      time.Time
	runAs        RunType
	stopCh       chan int  // 서버 모드 정지 요청 (값은 종료 코드). 버퍼 1: 먼저 도착한 요청만 유효
	destroyOnce  sync.Once // 종료 처리는 한 번만 실행 (시그널 핸들러와 CreateAndRun 의 defer 가 모두 runShutdown 을 호출)

	mu                sync.Mutex         // state, ctx, shutdownTimeout 보호 (시그널 고루틴과 메인 흐름이 함께 접근)
	state             AppState           // 상태 (app_lifecycle.go)
	ctx               context.Context    // 루트 컨텍스트. 3단계에서 AppInfo 를 담은 것으로 교체된다
	cancel            context.CancelFunc // 루트 컨텍스트 취소 함수
	shutdownTimeout   time.Duration      // Finalizer 전체가 공유하는 마감 (shutdown_timeout)
	sigCode           atomic.Int32       // 시그널로 종료를 요청받았을 때의 종료 코드 (0 이면 시그널 없음)
	mainDone          chan struct{}      // 메인 흐름이 Runner 를 마치면 닫힌다 (일반 모드 시그널 처리가 기다림)
	mainDoneOnce      sync.Once
	prepares          []PrepareHandler
	finalizers        []FinalizeHandler
	closeGuard        CloseGuard // 종료 허용 판단 (WithCloseGuard, app_wails.go)
	cliBanner         string
	runner            RunHandler
	usage             UsageHandler
	custFlags         []*custFlag
	custEnvs          []*custEnv
	configRequired    bool
	args              []string // WithArgs 로 지정한 인자. argsSet 이 false 이면 os.Args[1:] 를 쓴다
	argsSet           bool
	hiddenFlags       []string          // WithHiddenFlags 로 지정한 공통 flag 이름 (옵션 적용이 끝난 뒤 반영)
	commands          []*cmdSvc         // 등록된 서브커맨드
	activeCmd         *cmdSvc           // 커맨드라인에서 선택된 서브커맨드 (없으면 nil)
	loggerInitializer LoggerInitHandler // 로거 초기화 핸들러 (WithLoggerInitializer). 모든 prepare 보다 먼저 실행
	ownedLogger       *logs.Logger      // InitLogger 가 만든 로거. Destroy 에서 파일을 닫는다
}

var app *appSvc

type AppOption func(*appSvc)

// CommandOption : WithCommand 에 넘기는 서브커맨드 전용 옵션
type CommandOption func(*cmdSvc)

// WithRunAs set run_as : SERVER or NORMAL
func WithRunAs(runAs RunType) AppOption {
	return func(a *appSvc) {
		a.runAs = runAs
	}
}

// WithPreparer add prepare handler : after loading the configuration, app_svc calls theses prepare handlers.
func WithPreparer(h PrepareHandler) AppOption {
	return func(a *appSvc) {
		a.prepares = append(a.prepares, h)
	}
}

// WithFinalizer add finalize handler : finalize handler is invoked by app_svc before the application terminates.
func WithFinalizer(h FinalizeHandler) AppOption {
	return func(a *appSvc) {
		a.finalizers = append(a.finalizers, h)
	}
}

// WithLoggerInitializer : 로거 초기화 핸들러를 등록한다. 설정 로딩 후, 모든 prepare(공통·서브커맨드) 실행 전에 한 번 호출된다.
// 등록 순서와 관계없이 항상 가장 먼저 실행되므로, 이후 prepare 와 runner 에서 로그를 남길 수 있다.
// 핸들러가 error 를 반환하면 prepare 실패와 같이 처리된다. (Finalizer 는 실행된다)
// 핸들러 안에서 InitLogger 를 호출하여 설정으로 초기화하며, 조건부로 켜거나(환경변수 등) 서브커맨드별로 다르게 할 수 있다.
// 여러 번 지정하면 마지막 것만 쓴다.
//
//	apps.WithLoggerInitializer(func(c *apps.BaseAppConf) error {
//		if os.Getenv("MYAPP_DEBUG") != "1" {
//			return nil // 로깅을 켜지 않으면 logs 는 아무것도 하지 않는다
//		}
//		return apps.InitLogger(c, logs.WithConsoleFlag(false))
//	})
func WithLoggerInitializer(h LoggerInitHandler) AppOption {
	return func(a *appSvc) {
		a.loggerInitializer = h
	}
}

// DefaultLoggerInitializer : 설정 그대로 InitLogger 를 호출하는 기본 로거 초기화 핸들러를 만든다.
// WithLoggerInitializer 에 넘겨 별다른 코드 없이 로거를 초기화할 때 쓴다. opts 는 InitLogger 의 opts 와 같다.
//
//	apps.WithLoggerInitializer(apps.DefaultLoggerInitializer())
//	apps.WithLoggerInitializer(apps.DefaultLoggerInitializer(logs.WithConsoleFlag(false), logs.WithLevel(slog.LevelDebug)))
//
// WithLoggerInitializer 를 지정하지 않으면 apps 는 logs 를 건드리지 않는다.
func DefaultLoggerInitializer(opts ...logs.LoggerOption) LoggerInitHandler {
	return func(conf *BaseAppConf) error {
		return InitLogger(conf, opts...)
	}
}

// WithRunner set run handler : run handler contains the applications's core business logic.
func WithRunner(h RunHandler) AppOption {
	return func(a *appSvc) {
		a.runner = h
	}
}

// WithCliBanner set custom cli_banner
func WithCliBanner(b string) AppOption {
	return func(a *appSvc) {
		a.cliBanner = b
	}
}

// WithUsage set custom usage handler
func WithUsage(h UsageHandler) AppOption {
	return func(a *appSvc) {
		a.usage = h
	}
}

func WithVersion(appVersion, buildVersion string) AppOption {
	return func(a *appSvc) {
		if len(appVersion) > 0 {
			a.appVersion = appVersion
		}
		if len(buildVersion) > 0 {
			a.buildVersion = buildVersion
		}
	}
}

// FlagOption : WithCustFlag, WithCmdFlag 에 넘기는 flag 속성 옵션
type FlagOption func(*custFlag)

// Hidden : 도움말(usage)에 표시하지 않는 flag. flag 는 그대로 등록되어 값을 받는다.
func Hidden() FlagOption {
	return func(f *custFlag) { f.hidden = true }
}

// WithHiddenFlags : 이미 등록된 공통 flag(내장 flag 포함)를 도움말에서 감춘다. flag 의 기본값과 동작은 바꾸지 않는다.
// 앱 옵션이 모두 적용된 뒤에 반영되므로 다른 옵션과의 순서와 무관하다. 등록되지 않은 이름은 CreateAndRun 이 error 로 알린다.
// 서브커맨드 flag 는 WithCmdFlag 에 Hidden() 을 넘겨 지정한다.
func WithHiddenFlags(flagNames ...string) AppOption {
	return func(a *appSvc) {
		a.hiddenFlags = append(a.hiddenFlags, flagNames...)
	}
}

func WithCustFlag(flagType FlagType, flagName string, flagDefault any, flagDesc, confKey string, flagOpts ...FlagOption) AppOption {
	return func(a *appSvc) {
		confKey = utils.String.Default(confKey, flagName)

		if a.custFlags == nil {
			a.custFlags = []*custFlag{}
		}

		var founded *custFlag
		for _, item := range a.custFlags {
			if item.flagName == flagName {
				founded = item
			}
		}

		if founded == nil {
			founded = &custFlag{}
			a.custFlags = append(a.custFlags, founded)
		}
		*founded = custFlag{flagType: flagType, flagName: flagName, flagDefault: flagDefault, flagDesc: flagDesc, confKey: confKey}
		for _, opt := range flagOpts {
			opt(founded)
		}
	}
}

func WithCustEnv(confKey, envKey, envDesc string) AppOption {
	return func(a *appSvc) {
		if a.custEnvs == nil {
			a.custEnvs = []*custEnv{}
		}

		var founded *custEnv
		for _, item := range a.custEnvs {
			if item.confKey == confKey {
				founded = item
			}
		}

		if founded != nil {
			founded.envKey = envKey
		} else {
			a.custEnvs = append(a.custEnvs, &custEnv{
				confKey,
				envKey,
				envDesc,
			})
		}
	}
}

func WithConfigRequired(f bool) AppOption {
	return func(a *appSvc) {
		a.configRequired = f
	}
}

// WithArgs : 서브커맨드 선택과 flag 파싱에 os.Args[1:] 대신 args 를 사용한다.
//
// 기본 동작(옵션 없음)은 프로세스 인자 os.Args[1:] 를 파싱한다. 알 수 없는 flag 가 있으면 pflag 가 os.Exit(2) 로 프로세스를 끝낸다.
// 호출자가 프로세스 인자를 통제하지 못하는 환경에서 쓴다. 예를 들어 iOS 앱은 Xcode, 시뮬레이터, devicectl 이
// -NSDocumentRevisionsDebugMode YES 같은 시스템 인자를 os.Args 에 붙일 수 있고, 앱의 main 이 인자를 만들지도 않는다.
// 이때 nil 이나 빈 슬라이스를 넘기면 프로세스 인자를 파싱하지 않고 flag 는 기본값, 설정 파일, 환경변수로 정해진다.
//
//	apps.CreateAndRun("myapp", runner, apps.WithArgs(nil))
//
// 알 수 없는 flag 를 무시하는 방식은 제공하지 않는다. pflag 는 -NSShowNonLocalizedStrings 처럼 대시 하나에 여러 글자인 인자를
// 단축 flag 묶음으로 해석해서 글자 하나마다 뒤의 값을 건너뛰고, 묶음에 h 가 있으면 도움말로 종료하기 때문이다.
func WithArgs(args []string) AppOption {
	return func(a *appSvc) {
		a.args = append([]string(nil), args...)
		a.argsSet = true
	}
}

// cmdArgs : 파싱할 인자 (프로그램 이름 제외)
func (v *appSvc) cmdArgs() []string {
	if v.argsSet {
		return v.args
	}
	if len(os.Args) == 0 {
		return nil
	}
	return os.Args[1:]
}

// WithCommand : 서브커맨드 등록. 커맨드라인의 첫 인자가 name 과 같으면 해당 서브커맨드가 실행된다.
//
//   - 서브커맨드를 하나라도 등록하면 CreateAndRun 의 runner 인자는 nil 이어야 한다. (WithRunner 도 함께 쓸 수 없음)
//   - 서브커맨드는 첫 인자여야 한다. (예 : app apply --data x.csv). 공통 flag(--version, --verbose 등)는 서브커맨드 뒤에 둔다.
//   - 서브커맨드 전용 flag 는 WithCmdFlag 로 등록한다. 선택된 서브커맨드의 flag 만 등록되므로
//     서브커맨드마다 같은 이름의 flag 를 따로 정의할 수 있다. 단, 공통 flag 와 이름·설정 키가 겹칠 수 없다.
//   - 실행 순서 : 공통 prepare → 서브커맨드 prepare → 서브커맨드 runner → finalizer
func WithCommand(name, desc string, runner CommandRunHandler, opts ...CommandOption) AppOption {
	return func(a *appSvc) {
		c := &cmdSvc{
			name:      name,
			desc:      desc,
			runner:    runner,
			prepares:  []PrepareHandler{},
			custFlags: []*custFlag{},
		}
		for _, opt := range opts {
			opt(c)
		}
		a.commands = append(a.commands, c)
	}
}

// WithCmdFlag : 서브커맨드 전용 flag 등록 (WithCustFlag 와 같은 규칙, confKey 가 비면 flagName 사용)
func WithCmdFlag(flagType FlagType, flagName string, flagDefault any, flagDesc, confKey string, flagOpts ...FlagOption) CommandOption {
	return func(c *cmdSvc) {
		confKey = utils.String.Default(confKey, flagName)

		var founded *custFlag
		for _, item := range c.custFlags {
			if item.flagName == flagName {
				founded = item
			}
		}

		if founded == nil {
			founded = &custFlag{}
			c.custFlags = append(c.custFlags, founded)
		}
		*founded = custFlag{flagType: flagType, flagName: flagName, flagDefault: flagDefault, flagDesc: flagDesc, confKey: confKey}
		for _, opt := range flagOpts {
			opt(founded)
		}
	}
}

// WithCmdPreparer : 서브커맨드 전용 prepare handler. 공통 prepare 가 모두 끝난 뒤 실행된다.
func WithCmdPreparer(h PrepareHandler) CommandOption {
	return func(c *cmdSvc) {
		c.prepares = append(c.prepares, h)
	}
}

// CreateAndRun : create and run application
// 반환하는 종료 코드는 호출자가 os.Exit 에 그대로 쓸 수 있다.
// 종료 코드는 handler 가 반환한 error 에서 정해진다. (resolveExit)
//   - NewExitError(code, err) : code 를 종료 코드로, err 를 반환한다. err 가 nil 이면 (code, nil)
//   - 그 밖의 error : ExitCodeFail
//   - 서브커맨드 누락·알 수 없는 서브커맨드 : ExitCodeUsage
func CreateAndRun(appName string, runner RunHandler, opts ...AppOption) (exitCode int, err error) {
	// 반환 직전에 error 에서 종료 코드를 정한다. (Destroy defer 보다 나중에 실행됨)
	defer func() {
		exitCode, err = resolveRunExit(app, err, exitCode)
	}()

	// CREATE
	if app, err = createApp(appName, runner, opts...); err != nil {
		return exitCode, err
	}
	// 어떤 경로로 반환하든 메인 흐름이 끝났음을 알린다. (일반 모드의 시그널 처리가 기다림)
	defer app.finishMain()

	// CONFiG
	// init flags
	// 서브커맨드가 등록된 경우 선택된 서브커맨드의 flag 만 함께 등록한다.
	// 알 수 없는 서브커맨드, flag 정의 오류는 error 로 반환된다. (flag 값 파싱 오류는 pflag 이 처리)
	if err = app.initFlags(); err != nil {
		return exitCode, err
	}

	// check version flag
	versionFlag := pflag.CommandLine.Lookup("version").Value.String() == "true"
	if versionFlag {
		fmt.Println(CliBanner())
		return exitCode, err
	}

	// 서브커맨드가 등록되어 있는데 선택되지 않은 경우 (인자 없음, 공통 flag 만 지정)
	if len(app.commands) > 0 && app.activeCmd == nil {
		return exitCode, NewExitError(ExitCodeUsage, errors.New("command required"))
	}

	// init viper
	if err = app.initViper(); err != nil {
		return exitCode, err
	}

	// PREPARING
	app.advance(AppPreparing)
	app.stage = GetConfStr("stage", "local")

	baseAppConf := GetBaseAppConf()

	// shutdown_timeout 은 duration 이어야 한다. (해석할 수 없으면 설정 오류로 시작을 중단)
	var shutdownTimeout time.Duration
	if shutdownTimeout, err = parseShutdownTimeout(GetConfStr("shutdown_timeout", "")); err != nil {
		return exitCode, err
	}
	baseAppConf.ShutdownTimeout = shutdownTimeout

	// 파일 로그 분할과 보관 설정은 해석할 수 없으면 설정 오류로 시작을 중단한다.
	if _, _, _, err = parseLogFileConf(); err != nil {
		return exitCode, err
	}

	// 루트 컨텍스트 : 설정이 확정된 뒤 AppInfo 를 담는다. (취소 함수는 생성 단계에서 만든 것을 그대로 사용)
	appID := baseAppConf.AppID
	if appID == "" {
		appID = app.appName
	}
	app.setRoot(ctxs.WithAppInfo(app.rootCtx(), ctxs.AppInfo{
		AppID:      appID,
		InstanceID: app.instanceID,
		Stage:      app.stage,
	}), shutdownTimeout)
	ctx := app.rootCtx()

	// prepares 처리중 실패 경우를 대비하여 Destroy defer 를 먼저 적용
	// destroy 내부에서, 특정 자원을 해제할 떄에는 초기화 된 상태인지 각각 체크해야 함
	defer Destroy()
	// Runner 를 마치면(Destroy 보다 먼저) 시그널 처리에 알린다. 마감은 Runner 반환까지만 기다리고 Finalizer 시간은 포함하지 않는다.
	defer app.finishMain()

	// 로거 초기화 : 모든 prepare 보다 먼저 실행하여 이후 단계에서 로그를 남길 수 있게 한다.
	if app.loggerInitializer != nil {
		if err = app.loggerInitializer(baseAppConf); err != nil {
			return exitCode, err
		}
	}

	// 기동 로그 : 로거를 초기화한 앱만 남긴다. (logs 는 기본 로거가 없으면 아무것도 하지 않는다)
	logs.InfoContext(ctx, "app started", "app_id", appID, "instance_id", app.instanceID, "stage", app.stage,
		"app_name", app.appName, "app_version", app.appVersion, "build_version", app.buildVersion, "run_as", string(app.runAs))

	// 생성자 실행 : 중간에 err 반환시 INIT 중단
	for _, h := range app.prepares {
		if err = h(ctx, baseAppConf); err != nil {
			return exitCode, err
		}
	}

	// 서브커맨드 생성자 실행 : 공통 생성자 이후
	if app.activeCmd != nil {
		for _, h := range app.activeCmd.prepares {
			if err = h(ctx, baseAppConf); err != nil {
				return exitCode, err
			}
		}
	}

	// RUN
	// 서브커맨드가 선택된 경우 서브커맨드 runner 를 실행한다.
	run := app.runner
	if app.activeCmd != nil {
		run = RunHandler(app.activeCmd.runner)
	}
	// 이미 종료가 요청되었으면(시그널 등) STOPPING 이상이므로 RUNNING 으로 되돌리지 않는다.
	app.advance(AppRunning)
	if run != nil {
		if app.runAs == RunAsServer {
			if err = run(ctx); err != nil {
				return exitCode, err
			}
			exitCode = WaitAsServer()
		} else {
			err = run(ctx)
		}
	}

	return exitCode, err
}

// validateCommands : 서브커맨드 등록 검증 (이름 중복·형식, runner, 공통 flag 와의 충돌)
func (v *appSvc) validateCommands() error {
	if len(v.commands) == 0 {
		return nil
	}

	if v.runner != nil {
		return errors.New("apps: runner and commands cannot be used together")
	}

	names := map[string]bool{}
	for _, c := range v.commands {
		if c.name == "" || strings.HasPrefix(c.name, "-") || strings.ContainsAny(c.name, " \t") {
			return fmt.Errorf("apps: invalid command name %q", c.name)
		}
		if names[c.name] {
			return fmt.Errorf("apps: duplicated command %q", c.name)
		}
		names[c.name] = true

		if c.runner == nil {
			return fmt.Errorf("apps: command %q has no runner", c.name)
		}

		for _, f := range c.custFlags {
			for _, g := range v.custFlags {
				if f.flagName == g.flagName {
					return fmt.Errorf("apps: command %q flag --%s conflicts with a common flag", c.name, f.flagName)
				}
				if f.confKey == g.confKey {
					return fmt.Errorf("apps: command %q flag --%s: config key %q conflicts with a common flag", c.name, f.flagName, f.confKey)
				}
			}
		}
	}

	return nil
}

// applyHiddenFlags : WithHiddenFlags 로 지정한 이름의 공통 flag 에 hidden 을 지정한다. 없는 이름은 error.
func (v *appSvc) applyHiddenFlags() error {
	for _, name := range v.hiddenFlags {
		found := false
		for _, f := range v.custFlags {
			if f.flagName == name {
				f.hidden = true
				found = true
			}
		}
		if !found {
			return fmt.Errorf("apps: WithHiddenFlags: unknown common flag --%s", name)
		}
	}
	return nil
}

// InitLogger : 설정(BaseAppConf)으로 logs 기본 로거를 초기화한다. WithLoggerInitializer 핸들러 안에서 쓴다.
//
//   - 콘솔 로그 : console_log (--consoleLog, APP_CONSOLE_LOG). false 이면 콘솔에 출력하지 않는다.
//   - 파일 로그 : <log_base_path>/<log_prefix>-YYYYMMDD.log. log_base_path 의 기본값은 logs.DefaultBasePath(./logs)이고
//     (--logBasePath, APP_LOG_BASE_PATH), 비워서 지정하면 파일은 쓰지 않는다. log_prefix(--logPrefix, APP_LOG_PREFIX)가 비면 앱 이름을 쓴다.
//   - 분할과 보관 : log_rotate(none, daily, hourly), log_max_files(보관 개수 상한), log_max_size(파일 하나의 최대 크기, 예 100MB)
//     (--logRotate, --logMaxFiles, --logMaxSize / APP_LOG_ROTATE, APP_LOG_MAX_FILES, APP_LOG_MAX_SIZE). 기본값이면 지금까지처럼 하나에 이어 쓰고 지우지 않는다.
//     분할하면 파일 이름은 <log_prefix>-YYYYMMDD[-HH][.N].log 이고, 지우는 대상은 같은 log_prefix 의 파일뿐이다. (logs.OpenFile 참조)
//   - 레벨 : verbose(--verbose, APP_VERBOSE) 이면 Debug, 아니면 Info.
//   - opts : 위 설정 뒤에 적용되므로 덮어쓸 수 있다. (예 : logs.WithConsoleFlag(false), logs.WithLevel(slog.LevelDebug), logs.WithMaskCols)
//   - 로그 파일은 모든 Finalizer 가 끝난 뒤 apps 가 닫는다. (Finalizer 안에서도 로그를 남길 수 있다. 직접 logs.Close 할 필요 없음)
//   - 다시 호출하면 이전에 InitLogger 가 연 로그 파일은 닫고 새로 만든다.
func InitLogger(conf *BaseAppConf, opts ...logs.LoggerOption) error {
	if conf == nil {
		return errors.New("apps: InitLogger: conf is nil")
	}

	var fileOut *logs.FileWriter
	if conf.LogBasePath != "" {
		prefix := conf.LogPrefix
		if prefix == "" && app != nil {
			prefix = app.appName
		}
		w, err := logs.OpenFile(conf.LogBasePath, prefix,
			logs.WithRotation(conf.LogRotate), logs.WithMaxFiles(conf.LogMaxFiles), logs.WithMaxSize(conf.LogMaxSize))
		if err != nil {
			return fmt.Errorf("apps: open log file: %w", err)
		}
		fileOut = w
	}

	level := slog.LevelInfo
	if conf.Verbose {
		level = slog.LevelDebug
	}
	all := []logs.LoggerOption{logs.WithConsoleFlag(conf.ConsoleLog), logs.WithLevel(level)}
	all = append(all, opts...)

	var l *logs.Logger
	if fileOut != nil {
		l = logs.NewLogger(fileOut, all...)
	} else {
		l = logs.NewLogger(nil, all...)
	}
	logs.SetDefault(l)

	if app != nil {
		if app.ownedLogger != nil {
			app.ownedLogger.Close() // 이전에 InitLogger 가 연 파일
		}
		app.ownedLogger = l
	}
	return nil
}

// createApp create a new App object
func createApp(appName string, runner RunHandler, opts ...AppOption) (*appSvc, error) {
	var err error

	if opts == nil {
		opts = []AppOption{}
	}

	id := utils.NewUUID()
	// 루트 컨텍스트 : 시그널이 설정 로딩 중에 도착해도 취소할 수 있도록 취소 함수는 지금 만들고, AppInfo 는 설정 확정 후 담는다.
	ctx, cancel := context.WithCancel(context.Background())

	app = &appSvc{
		appName:         appName,
		stage:           "local",
		instanceID:      id,
		startDt:         time.Now(),
		ctx:             ctx,
		cancel:          cancel,
		shutdownTimeout: DefaultShutdownTimeout,
		mainDone:        make(chan struct{}),
		state:           AppCreated,
		runAs:           RunAsNormal,
		runner:          runner,
		stopCh:          make(chan int, 1),
		prepares:        []PrepareHandler{},
		finalizers:      []FinalizeHandler{},
		cliBanner:       "",
		custFlags: []*custFlag{
			{flagType: FlagTypeBool, flagName: "version", flagDefault: false, flagDesc: "version", confKey: "version"},
			{flagType: FlagTypeBool, flagName: "consoleLog", flagDefault: true, flagDesc: "use console log", confKey: "console_log"},
			{flagType: FlagTypeString, flagName: "configName", flagDefault: "app", flagDesc: "config file name", confKey: "config_name"},
			{flagType: FlagTypeString, flagName: "configPath", flagDefault: "./config/", flagDesc: "config file path", confKey: "config_path"},
			{flagType: FlagTypeString, flagName: "logPrefix", flagDefault: "", flagDesc: "log prefix", confKey: "log_prefix"},
			{flagType: FlagTypeString, flagName: "logBasePath", flagDefault: logs.DefaultBasePath, flagDesc: "log base path", confKey: "log_base_path"},
			{flagType: FlagTypeString, flagName: "logRotate", flagDefault: "none", flagDesc: "log file rotation: none, daily, hourly", confKey: "log_rotate"},
			{flagType: FlagTypeString, flagName: "logMaxFiles", flagDefault: "0", flagDesc: "max log files to keep (0 = unlimited)", confKey: "log_max_files"},
			{flagType: FlagTypeString, flagName: "logMaxSize", flagDefault: "0", flagDesc: "max size of a log file, e.g. 100MB (0 = unlimited)", confKey: "log_max_size"},
			{flagType: FlagTypeString, flagName: "stage", flagDefault: "local", flagDesc: "runtime stage", confKey: "stage"},
			{flagType: FlagTypeBool, flagName: "verbose", flagDefault: false, flagDesc: "verbose mode flag", confKey: "verbose"},
			{flagType: FlagTypeString, flagName: "shutdownTimeout", flagDefault: DefaultShutdownTimeout.String(), flagDesc: "finalizers shutdown timeout (duration)", confKey: "shutdown_timeout"},
		},
		custEnvs: []*custEnv{
			{"console_log", "APP_CONSOLE_LOG", "use console log"},
			{"log_prefix", "APP_LOG_PREFIX", "log prefix"},
			{"log_base_path", "APP_LOG_BASE_PATH", "log base path"},
			{"log_rotate", "APP_LOG_ROTATE", "log file rotation: none, daily, hourly"},
			{"log_max_files", "APP_LOG_MAX_FILES", "max log files to keep (0 = unlimited)"},
			{"log_max_size", "APP_LOG_MAX_SIZE", "max size of a log file, e.g. 100MB (0 = unlimited)"},
			{"stage", "APP_STAGE", "runtime stage"},
			{"verbose", "APP_VERBOSE", "verbose mode flag"},
			{"shutdown_timeout", "APP_SHUTDOWN_TIMEOUT", "finalizers shutdown timeout (duration)"},
			{"config_path", "APP_CONFIG_PATH", "config file path"},
			{"config_name", "APP_CONFIG_NAME", "config file name"},
		},
		configRequired: true,
	}
	for _, opt := range opts {
		opt(app)
	}

	// WithHiddenFlags 반영 (공통 flag 의 최종 목록 기준)
	if err = app.applyHiddenFlags(); err != nil {
		return app, err
	}

	// 서브커맨드 등록 검증 (공통 flag 는 옵션 적용이 끝난 뒤의 최종 목록과 비교)
	if err = app.validateCommands(); err != nil {
		return app, err
	}

	// 시그널 : 취소를 먼저 전파하고 메인 흐름이 정리할 시간을 준다. (app_lifecycle.go 의 onSignal)
	a := app
	notifySignal(a.onSignal)

	// .env 파일 이 있다면 로딩하여 env 에 적재 (godotenv package)
	if err = app.initEnv(); err != nil {
		fmt.Fprintf(os.Stderr, "fail to init env\n")
	}

	// env 로 등록된 값 중에 config_path, config_name 은 flag 보다 우선 적용
	// 설정된 값이 있다면 flag 의 default 로 강제 지정 (설정된 값이 없다면 기본 값)
	var replaceFlagDefaultFunc = func(confKey, flagDefault string) {
		for _, flagItem := range app.custFlags {
			if flagItem.confKey == confKey {
				flagItem.flagDefault = flagDefault
			}
		}
	}

	for _, item := range app.custEnvs {
		if item.confKey == "config_path" || item.confKey == "config_name" {
			if envVal := os.Getenv(item.envKey); len(envVal) > 0 {
				replaceFlagDefaultFunc(item.confKey, envVal)
			}
		}
	}

	return app, err
}

// AppName returns a name of application
func AppName() string {
	if app != nil {
		return app.appName
	}
	return ""
}

// CommandName returns the name of the selected command ("" if no command is registered or selected)
func CommandName() string {
	if app != nil && app.activeCmd != nil {
		return app.activeCmd.name
	}
	return ""
}

// CommandArgs returns the positional arguments after the command name
func CommandArgs() []string {
	if app == nil || app.activeCmd == nil {
		return []string{}
	}
	args := pflag.Args()
	if len(args) > 0 && args[0] == app.activeCmd.name {
		args = args[1:]
	}
	return append([]string{}, args...)
}

// InstanceID returns the instance id of application
func InstanceID() string {
	if app != nil {
		return app.instanceID
	}
	return ""
}

// Stage returns the stage type of application
func Stage() string {
	if app != nil {
		return app.stage
	}
	return ""
}

// StartDt returns the timestamp of application startup
func StartDt() string {
	if app != nil {
		return utils.Date.FormatTimestamp(app.startDt)
	}
	return ""
}

func RunAs() RunType {
	if app != nil {
		return app.runAs
	}
	return ""
}

// State returns the current state of application
func State() AppState {
	if app != nil {
		return app.getState()
	}
	return AppDestroyed
}

// AliveMs returns the alive duration in milliseconds
func AliveMs() int64 {
	if app != nil {
		curDt := time.Now()
		diff := curDt.Sub(app.startDt)

		return diff.Milliseconds()
	}
	return 0
}

// CliBanner return the cli_banner string
func CliBanner() string {
	if app != nil {
		if len(app.cliBanner) == 0 {
			return fmt.Sprintf("%s (v.%s, %s, %s)", app.appName, app.appVersion, app.buildVersion, app.stage)
		}
		return app.cliBanner
	}
	return ""
}
