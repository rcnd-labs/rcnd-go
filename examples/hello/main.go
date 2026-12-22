// Command hello 는 rcnd-go 의 apps, ctxs, logs 를 함께 쓰는 가장 작은 예제이다.
//
// 실행:
//
//	go run ./examples/hello --name kim
//
// 앱이 만든 루트 컨텍스트가 핸들러 인자로 전달되고, 요청 ID와 속성이 로그에 자동으로 붙는다.
// Ctrl+C 로 종료하면 컨텍스트가 취소되어 실행 중인 작업이 중단되고 Finalizer 가 실행된다.
package main

import (
	"context"
	"os"
	"time"

	"github.com/rcnd-labs/rcnd-go/apps"
	"github.com/rcnd-labs/rcnd-go/ctxs"
	"github.com/rcnd-labs/rcnd-go/logs"
)

func main() {
	opts := []apps.AppOption{
		apps.WithConfigRequired(false), // 설정 파일 없이 flag 와 환경 변수만 쓴다
		apps.WithVersion("1.0", "example"),
		apps.WithLoggerInitializer(initLogger),
		apps.WithCustFlag(apps.FlagTypeString, "name", "world", "인사할 이름", "name"),
		apps.WithPreparer(prepare),
		apps.WithFinalizer(finalize),
	}

	exitCode, err := apps.CreateAndRun("hello", run, opts...)
	if err != nil {
		logs.StdErr("hello 실행 실패: %v", err)
	}
	os.Exit(exitCode)
}

// initLogger 는 로그를 설정(--consoleLog, --verbose)대로 초기화한다. 예제는 파일 없이 콘솔로만 남긴다.
func initLogger(conf *apps.BaseAppConf) error {
	c := *conf
	c.LogBasePath = "" // 비우면 로그 파일을 쓰지 않는다
	return apps.InitLogger(&c)
}

// prepare 는 실행 전에 설정을 확인한다. 오류를 반환하면 run 은 실행되지 않는다.
func prepare(ctx context.Context, conf *apps.BaseAppConf) error {
	logs.InfoContext(ctx, "prepare", "stage", conf.Stage)
	return nil
}

// run 은 앱의 본 작업이다. 받은 ctx 는 종료 시그널로 취소된다.
func run(ctx context.Context) error {
	// 요청이 시작되는 지점에서 요청 ID 를 부여한다. 이후 모든 ...Context 로그에 request_id 가 붙는다.
	ctx = ctxs.WithRequestID(ctx, "")
	ctx = ctxs.WithAttr(ctx, "name", apps.GetConfStr("name", "world"))

	// 하위 작업은 마감을 분리한 하위 컨텍스트로 실행한다. 값과 속성은 그대로 이어진다.
	child, cancel := ctxs.NewChild(ctx, ctxs.ChildTimeout(5*time.Second))
	defer cancel()

	logs.InfoContext(child, "hello") // name 속성은 ctx 에서 자동으로 붙는다

	select {
	case <-time.After(2 * time.Second): // 작업을 흉내 낸다
		logs.InfoContext(child, "done")
		return nil
	case <-child.Done():
		return child.Err() // 시그널로 취소되면 context.Canceled 를 반환한다
	}
}

// finalize 는 종료할 때 한 번 실행된다. 정상 종료, 시그널, 준비 실패 모두에서 호출된다.
func finalize(ctx context.Context) {
	logs.InfoContext(ctx, "finalize")
}
