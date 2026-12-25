# rcnd-go

여러 Go 기반의 프로젝트가 참조하는 라이브러리이다. 앱의 라이프사이클, RequestID 기반의 컨텍스트 관리, 공통 로깅, 간편한 DB 사용, 공통 데이터 구조와 유틸리티를 하나의 모듈로 제공하여, 개발 편의 및 구조의 공통화를 목적으로 한다.

- **앱 개념**: 여러가지 유형의 어플리케이션을 모두 앱 이라는 개념으로 지칭한다.
- **컨텍스트**: 앱은 루트 컨텍스트를 제공하고, 앱의 라이프사이클이 이 컨텍스트를 따른다. (핸들러, 모듈, 로그, DB 쿼리까지 전달되어 취소·마감·요청 ID가 일관되게 사용됨)
- **외부 의존성이 작다**: 표준 라이브러리와 `viper`, `pflag`, `godotenv`만 쓴다. DB 드라이버를 common 이 특정하지 않으므로, 표준 드라이버 형태라면 사용하는 쪽에서 선택할 수 있다.
- **작은 API**: 기능마다 함수 하나, 표준과 겹치는 일은 표준에 위임한다.
- **wails 지원**: wails 3 를 기반으로 하는 GUI APP 이나 iOS APP 개발을 지원한다. (wails 에서 iOS 지원은 베타 상태임을 참고) 자세한 내용은 [docs/wails.md](docs/wails.md)를 본다.
- **설정**: 환경변수 > 지정한 flag > 설정 파일 > 기본값 순으로 합치고, 실행 중에 설정 파일을 다시 읽을 수 있다(`apps.ReloadConf`). 자세한 내용은 [docs/conf.md](docs/conf.md)를 본다.

요구 사항: Go 1.27 이상

## 패키지

| 패키지 | 설명 |
|---|---|
| `apps` | 앱 라이프사이클(생성, 설정 로딩, 준비, 실행, 종료)과 flag·환경변수·설정 파일을 통합한 앱 설정. 시그널과 Wails 종료 처리 |
| `ctxs` | 앱 정보, 요청 ID, 컨텍스트 속성, 마감을 분리한 하위 컨텍스트 |
| `logs` | `slog` 기반 콘솔·파일 로거. 컨텍스트의 요청 ID와 속성을 로그에 자동으로 붙이고 민감한 값을 마스킹. 테스트 도우미 `logs/logtest` |
| `dbs` | `database/sql` 위의 `:name` 파라미터 바인딩, 구조체 매핑, SQL 빌더, 컨텍스트 트랜잭션, 쿼리 로그 |
| `dss` | 데이터 구조: `LRUCacheStore`(항목 수 상한), `CacheStore`(바이트 상한 + TTL), `MapStore`(느슨한 형 변환) |
| `utils` | 문자열·날짜·형변환 유틸리티 |
| `clocks` | 주입 가능한 시계. 실제 시계(`SystemClock`)와 테스트에서 시각을 직접 움직이는 `FakeClock` |

의존 방향은 `ctxs`, `utils`, `clocks`가 가장 아래이고 `dss` → `utils`, `logs` → `ctxs`·`utils`, `dbs` → `ctxs`·`logs`·`dss`, `apps` → `ctxs`·`logs`·`utils`이다(`internal/depcheck`가 테스트로 검사한다).

## 설치

모듈 경로는 `github.com/rcnd-labs/rcnd-go`이다.

```bash
go get github.com/rcnd-labs/rcnd-go@v0.12.2
```

현재 `v0.12`대이다. 1.0 이전에는 API가 바뀔 수 있으므로 `@latest` 대신 버전을 고정해서 쓰고, 올릴 때는 변경 내용을 확인한다.

서비스 코드에서는 패키지 단위로 import한다.

```go
import (
	"github.com/rcnd-labs/rcnd-go/apps"
	"github.com/rcnd-labs/rcnd-go/ctxs"
	"github.com/rcnd-labs/rcnd-go/logs"
)
```

## 빠른 시작

가장 작은 예제는 [`examples/hello`](examples/hello/main.go)이다.

```bash
go run ./examples/hello --name kim
```

```
[INFO] app started app_id=hello instance_id=... stage=local ...
[INFO] prepare stage=local
[INFO] [01a20671-...] hello name=kim
[INFO] [01a20671-...] done name=kim
[INFO] finalize
[INFO] finalizers done count=1 ...
```

`Ctrl+C`로 종료하면 컨텍스트가 취소되어 실행 중인 작업이 중단되고 Finalizer가 실행된다.

## apps: 앱 라이프사이클

```go
func main() {
	exitCode, err := apps.CreateAndRun("myapp", run,
		apps.WithVersion("1.0", "build"),
		apps.WithPreparer(prepare),   // func(ctx, conf *apps.BaseAppConf) error
		apps.WithFinalizer(finalize), // func(ctx)
	)
	if err != nil {
		logs.StdErr("실행 실패: %v", err)
	}
	os.Exit(exitCode)
}

func run(ctx context.Context) error { /* ctx 는 종료 시그널로 취소된다 */ return nil }
```

### 상태

앱은 아래 순서로 한 방향으로만 전이하며(되돌아가지 않는다) `apps.State()`로 현재 상태를 조회한다. 상태를 나누는 이유는 "지금 무엇을 해도 되는가"를 분명히 하기 위해서이다. 예를 들어 종료가 시작된 뒤에는 새 작업을 받지 않아야 하고, 준비가 끝나기 전에는 요청을 받으면 안 된다.

`CREATED → PREPARING → RUNNING → STOPPING → FINALIZING → DESTROYED`

| 상태 | 이 상태에서 일어나는 일 | 개발자가 하는 일 |
|---|---|---|
| `CREATED` | 앱 객체와 instance ID를 만들고 시그널 핸들러를 등록한다. `.env`를 읽고 flag·설정 파일·환경변수로 설정을 확정한다(`--version` 처리 포함). 아직 로거도 루트 컨텍스트도 없다 | 실행 코드를 넣는 자리는 아니다. `apps.WithCustFlag`, `apps.WithCustEnv` 같은 옵션으로 앱이 받을 설정만 선언한다. 이 단계의 오류는 Finalizer 없이 바로 끝난다(정리할 자원이 아직 없기 때문) |
| `PREPARING` | 설정에서 `app_id`, `stage`를 읽어 루트 컨텍스트를 만들고, 로거를 초기화하고, 기동 로그를 남긴 뒤 Prepare 핸들러를 실행한다(공통 → 서브커맨드 순) | `WithPreparer`로 **일하기 전에 필요한 것**을 준비한다. DB 연결, 필수 설정 검증, 캐시 로딩 등. 핸들러는 루트 컨텍스트를 받는다. 실패하면 오류를 반환한다. 앱은 `RUNNING`을 거치지 않고 바로 `FINALIZING`으로 가서 이미 만든 자원을 정리한다 |
| `RUNNING` | Runner를 실행한다. 일반 앱은 Runner가 반환하면 끝나고, 서버 앱(`RunAsServer`)은 Runner가 반환한 뒤에도 종료 요청이 올 때까지 대기한다 | 실제 업무를 한다. 받은 `ctx`가 취소되면 하던 일을 멈추고 반환하도록 `ctx.Done()`을 확인하고 DB·HTTP 호출에도 `ctx`를 넘긴다. 서버라면 종료 요청이 오면 새 요청 접수를 멈춘다 |
| `STOPPING` | 종료 요청(시그널, `apps.Stop`, `apps.Shutdown`)을 받았거나 일반 앱의 Runner가 반환했다. 루트 컨텍스트가 취소된다 | 진행 중인 작업이 취소를 보고 스스로 마무리하게 한다. 이 상태에서 직접 할 일은 적다. 취소된 `ctx`로 새 작업을 시작하지 않는 것이 핵심이다 |
| `FINALIZING` | 등록한 Finalizer를 **등록한 순서대로** 실행한다. 컨텍스트는 취소되지 않은 것을 쓰므로 정리 작업(마지막 로그, 커밋, 연결 닫기)을 할 수 있다. `shutdown_timeout`(기본 30초)을 넘으면 경고만 남기고 강제로 끊지 않는다 | `WithFinalizer`로 **열어 둔 자원을 닫는다**. DB 연결, 파일, 큐 연결, 남은 버퍼 비우기 등. 패닉이 나도 다른 Finalizer는 계속 실행되며 시그널이 여러 번 와도 한 번만 실행된다. 로그 파일은 모든 Finalizer가 끝난 뒤에 닫히므로 Finalizer 안에서도 로그를 남길 수 있다 |
| `DESTROYED` | Finalizer와 로그 닫기가 끝났다. `CreateAndRun`이 종료 코드를 반환한다 | `os.Exit(exitCode)`로 프로세스를 끝낸다. 이 상태에서는 앱이 하는 일이 없다 |

- 종료 요청이 `PREPARING` 중에 오면 상태는 `PREPARING`으로 두고 루트 컨텍스트만 취소한다. Prepare가 취소로 반환하면 위의 `PREPARING → FINALIZING` 경로를 따른다.
- 종료 처리는 한 곳으로 모여 시그널, `Stop`, `Shutdown`, 정상 종료가 겹쳐도 Finalizer는 한 번만 실행된다. Finalizer는 취소되지 않은 컨텍스트로 `shutdown_timeout`(기본 30초) 안에 끝나야 하며, 넘으면 경고만 남기고 강제 중단하지 않는다.
- 서브커맨드는 `apps.WithCommand`로 등록한다.

앱의 종류에 따라 종료 요청이 들어오는 경로가 다르다.

### 종료 시그널 처리: Wails를 쓰지 않는 앱 (CLI, 서버)

종료 요청은 프로세스 시그널(`Ctrl+C`, `SIGTERM`)이나 코드에서 부르는 `apps.Stop`으로 온다. 개발자는 `CreateAndRun`과 `WithPreparer`, `WithRunner`(또는 `CreateAndRun`의 Runner 인자), `WithFinalizer`만 쓰면 되고 종료 연결은 `apps`가 한다.

| 실행 모드 | 상태 흐름 | 종료는 이렇게 시작된다 |
|---|---|---|
| 일반(`apps.RunAsNormal`, 기본) | Runner가 반환하면 `STOPPING → FINALIZING → DESTROYED` | Runner가 끝나면 정상 종료한다. 시그널이 오면 루트 컨텍스트를 취소하고 Runner가 `shutdown_timeout` 안에 반환하기를 기다린다. 그 안에 끝나면 시그널 종료 코드를 반환하고, 넘기면 종료 처리를 직접 실행한 뒤 프로세스를 끝낸다(최후 수단) |
| 서버(`apps.RunAsServer`) | Runner가 반환해도 종료 요청이 올 때까지 `RUNNING`을 유지 | 시그널이나 `apps.Stop(exitCode)`가 오면 루트 컨텍스트를 취소한다. `exitCode`는 `CreateAndRun`이 반환하는 종료 코드가 된다 |

- 서버 앱의 Runner는 모듈(HTTP 서버, 작업 루프 등)을 시작하고 반환해도 된다. 실제 일은 고루틴이 하고, 이 모듈들이 루트 컨텍스트 취소를 보고 멈춘다.
- 종료 코드는 `CreateAndRun`이 돌려주므로 `os.Exit`는 호출하는 쪽(`main`)에서 한다.

### 종료 시그널 처리: Wails 앱 (GUI, iOS)

GUI 앱(Wails)과 iOS(iPadOS) 앱은 사용자가 창을 닫아 종료를 시작하므로 시그널이 아니라 Wails의 종료 훅을 `apps`에 연결해야 한다. 연결 방법, 샘플 코드, 동작 규칙, iOS 주의 사항은 [docs/wails.md](docs/wails.md)를 본다.

## ctxs: 요청 컨텍스트

```go
ctx = ctxs.WithRequestID(ctx, r.Header.Get("X-Request-ID")) // 비어 있으면 uuid v7 자동 생성
ctx = ctxs.WithAttr(ctx, "user_id", 7)                      // 이후 로그에 자동으로 붙는다

sub, cancel := ctxs.NewChild(ctx, ctxs.ChildTimeout(5*time.Second)) // 마감을 분리, 값과 속성은 유지
defer cancel()
```

## logs: 컨텍스트 로그

```go
logs.InfoContext(ctx, "order created", "order_id", id)
// [INFO] [<request_id>] order created user_id=7 order_id=...
```

`...Context` 함수는 컨텍스트의 요청 ID와 속성을 붙이고, 컨텍스트 없는 기존 함수(`logs.Info` 등)는 그대로 동작한다. 파일 로그는 JSON이며 `email`, `token`, `password`, `secret`, `note` 값은 항상 마스킹한다.

로거는 직접 초기화하거나 `apps`가 설정으로 초기화한다. 초기화하지 않으면 `logs` 호출은 아무것도 하지 않는다. 초기화 방법, 설정 키와 환경변수, API 로그, 테스트 코드에서의 사용은 [docs/logs.md](docs/logs.md)를 본다.

## dbs: DB 접근

```go
db := dbs.New(sqlDB) // 또는 dbs.Open(cfg) — 드라이버는 사용처가 import 한다

users, err := dbs.Select[User](ctx, db,
	"SELECT id, name FROM users WHERE status = :status AND id IN (:ids)",
	dbs.P{"status": "active", "ids": []int64{1, 2, 3}})

err = dbs.RunTx(ctx, db, func(ctx context.Context) error {
	_, err := dbs.Insert(ctx, db, "INSERT INTO users (name) VALUES (:name)", u)
	return err // nil 이면 커밋, 오류·panic 이면 롤백. 같은 ctx 의 쿼리는 자동으로 참여한다
})

b := dbs.NewSQLBuilder("SELECT id, name FROM users").
	WhereIf(name != "", "name LIKE :name", dbs.P{"name": "%" + name + "%"}).
	OrderBy("id").Limit(20)
q, params, err := b.Build()
```

- `:name` 바인딩은 구조체, 맵, `dbs.P`를 받고 슬라이스는 `IN` 목록으로 펼쳐진다. 값은 SQL에 합쳐지지 않는다.
- 결과는 `db` 태그(없으면 필드 이름 소문자)로 구조체에 매핑한다. `SelectOne`은 정확히 한 건을 요구하며 없으면 `dbs.ErrNotFound`이다.
- 쿼리 로그에 요청 ID, 소요 시간, 행 수, 트랜잭션 여부가 남고 기본 100ms 이상이면 `slow query suspected` 경고를 남긴다. 파라미터는 `log_params`로 켠 때만 기록하며 민감한 키는 마스킹한다.
- `SQLBuilder`의 SQL 조각은 상수 문자열이어야 한다(사용자 입력을 넣지 않는다).
- 실행 가능한 전체 예는 [`dbs/example_test.go`](dbs/example_test.go)이다.

## dss, utils: 데이터 구조와 유틸리티

```go
c := dss.NewLRUCacheStore[string](100)           // 항목 수 상한 LRU
cs, _ := dss.NewCacheStore(dss.CacheStoreConfig[[]byte]{ // 바이트 상한 + TTL
	MaxBytes: 64 << 20, SizeOf: func(b []byte) int64 { return int64(len(b)) }, DefaultTTL: time.Minute,
})
m := dss.NewMapStore(map[string]any{"port": " 8080 "})
port, ok := m.GetInt("port", 80)                 // 8080, true

utils.String.Default(val, "fallback")            // 빈 문자열이면 기본값
n, ok := utils.ToInt64("12")                     // 정수·실수·문자열·json.Number
utils.IfThenElse(n > 0, "positive", "other")     // 삼항 선택(두 값이 모두 먼저 계산된다)
```

## clocks: 주입 가능한 시계

시간에 의존하는 코드는 `clocks.Clock`(`Now`, `After`, `AfterFunc`)을 받는다. 운영에서는 `clocks.SystemClock()`, 테스트에서는 `Set`·`Advance`로만 시각이 움직이는 `clocks.NewFakeClock(t)`를 넘긴다.

```go
f := clocks.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
ch := f.After(time.Minute)
f.Advance(time.Minute) // ch 에 시각이 도착한다

timer := f.AfterFunc(time.Second, save) // timer.Stop() 으로 취소
f.Advance(time.Second)                  // save 가 이 고루틴에서 실행된 뒤 돌아온다
```

다른 고루틴이 `After`를 호출할 때까지 기다려야 하면 `f.Waiters()`로 확인한 뒤 `Advance`한다.

## 기여

이 저장소에 코드를 올리거나 고치려면 [CONTRIBUTING.md](CONTRIBUTING.md)를 본다. 코드를 올리는 기준, 패키지 의존 규칙, 테스트 방법, 서비스와 함께 개발하는 방법이 있다.

## 라이선스

[MIT](LICENSE)
