# 로거 초기화와 설정

`logs`와 `apps`의 로거를 초기화하고 설정하는 방법이다. 컨텍스트 로그의 기본 사용법은 [README](../README.md)의 "logs: 컨텍스트 로그"를 먼저 본다.

기본 로거는 직접 초기화하거나 `apps`가 설정으로 초기화한다. 초기화하지 않으면 `logs` 호출은 아무것도 하지 않는다.

## 직접 초기화

```go
f, _ := logs.OpenFile("/tmp/myapp-logs", "myapp")  // <dir>/myapp-YYYYMMDD.log
// 분할과 보관 : logs.OpenFile(dir, "myapp", logs.WithRotation(logs.RotateDaily), logs.WithMaxSize(100<<20), logs.WithMaxFiles(14))
logs.Init(f, logs.WithConsoleFlag(false), logs.WithLevel(slog.LevelDebug)) // 콘솔 끄기, 레벨 지정, 파일 로그
defer logs.Close()                                 // OpenFile 로 연 파일을 닫는다

logs.Init(nil, logs.WithConsoleWriter(os.Stderr))  // 파일 없이 콘솔 로그만, stderr 로
```

## `apps`가 초기화 (옵트인)

```go
// 항상 설정대로 초기화
apps.CreateAndRun("myapp", nil, apps.WithLoggerInitializer(apps.DefaultLoggerInitializer()))

// 조건부로 초기화
apps.CreateAndRun("myapp", nil, apps.WithLoggerInitializer(func(c *apps.BaseAppConf) error {
	if os.Getenv("MYAPP_DEBUG") != "1" {
		return nil // 켜지 않으면 logs 는 아무것도 하지 않는다
	}
	return apps.InitLogger(c, logs.WithConsoleFlag(false), logs.WithLevel(slog.LevelDebug))
}))
```

| 함수 | 역할 |
|---|---|
| `apps.WithLoggerInitializer(h)` | 로거 초기화 핸들러를 등록한다. 설정을 읽은 뒤 **모든 Prepare보다 먼저** 한 번 실행되므로 이후 단계에서 로그를 남길 수 있다. 오류를 반환하면 Prepare 실패와 같이 처리된다 |
| `apps.InitLogger(conf, opts...)` | 설정대로 기본 로거를 초기화한다. `opts`로 일부를 덮어쓸 수 있다. 핸들러 안에서 부른다 |
| `apps.DefaultLoggerInitializer(opts...)` | 설정대로 `InitLogger`를 부르는 기본 핸들러를 만든다. 코드를 따로 쓰지 않고 `WithLoggerInitializer`에 넘긴다 |

- 핸들러 안에서 환경변수나 서브커맨드(`apps.CommandName()`)에 따라 조건부로 켤 수 있다.
- `WithLoggerInitializer`를 지정하지 않으면 `apps`는 `logs`를 건드리지 않는다.
- 로그 파일은 모든 Finalizer가 끝난 뒤 `apps`가 닫는다.

## 로그 설정 키

| 설정 키            | flag            | 환경변수                | 설명                                                             |
| --------------- | --------------- | ------------------- | -------------------------------------------------------------- |
| `console_log`   | `--consoleLog`  | `APP_CONSOLE_LOG`   | 콘솔에 출력할지 여부                                                    |
| `log_base_path` | `--logBasePath` | `APP_LOG_BASE_PATH` | 로그 파일 디렉터리. 기본값 `./logs`(실행 위치 기준). 비우면 파일 로그를 쓰지 않는다          |
| `log_prefix`    | `--logPrefix`   | `APP_LOG_PREFIX`    | 파일 이름 접두어. 기본값은 앱 이름. 파일은 `<log_base_path>/<접두어>-YYYYMMDD.log` |
| `verbose`       | `--verbose`     | `APP_VERBOSE`       | `true`이면 Debug, 아니면 Info 레벨                                    |
| `log_rotate`    | `--logRotate`   | `APP_LOG_ROTATE`    | 파일을 나누는 주기. `none`(기본, 나누지 않음), `daily`, `hourly`                |
| `log_max_files` | `--logMaxFiles` | `APP_LOG_MAX_FILES` | 보관할 파일 개수 상한(현재 파일 포함). 넘으면 오래된 파일부터 지운다. 기본 `0`은 제한 없음 |
| `log_max_size`  | `--logMaxSize`  | `APP_LOG_MAX_SIZE`  | 파일 하나의 최대 크기. `100MB`, `512KB`, `1GB`나 바이트 수. 넘으면 다음 파일로 넘어간다. 기본 `0`은 제한 없음 |

우선순위는 환경변수 > 지정한 flag > 설정 파일 > 기본값이다. 자세한 내용은 [conf.md](conf.md)를 본다.

## 파일 로그 분할과 보관

세 키를 지정하지 않으면 지금처럼 파일을 연 날짜의 파일 하나에 계속 이어 쓰고 아무것도 지우지 않는다. 요청마다 로그를 남기는 서버처럼 로그가 빨리 쌓이는 앱은 세 키를 함께 쓴다.

```yaml
# 설정 파일 예
log_rotate: daily      # 날짜별
log_max_size: 100MB    # 파일 하나가 100MB 를 넘기 전에 다음 파일로
log_max_files: 14      # 최대 14개만 보관, 넘으면 오래된 파일부터 삭제
```

| 설정 | 파일 이름 |
|---|---|
| 기본, `daily` | `<접두어>-YYYYMMDD.log` |
| `hourly` | `<접두어>-YYYYMMDD-HH.log` |
| 크기로 나뉜 뒤 이어지는 파일 | 같은 기간 이름에 번호를 붙인다. `<접두어>-YYYYMMDD.1.log`, `.2.log`, ... (첫 파일은 번호 없음) |

- **크기**: 쓰려는 줄이 파일을 상한 너머로 키우게 되면 그 줄부터 다음 파일에 쓴다. 한 줄을 둘로 나누지 않으므로 한 줄이 상한보다 크면 그 줄만 담은 파일은 상한을 넘는다.
- **보관**: 파일을 열 때와 새 파일로 넘어갈 때 정리한다. 이름의 날짜, 시, 번호가 오래된 순으로 지우고, 지금 쓰는 파일은 지우지 않는다. 디스크 사용량은 대략 `log_max_files` x `log_max_size`를 넘지 않는다.
- **삭제 범위**: 같은 접두어가 만든 `<접두어>-YYYYMMDD[-HH][.N].log` 파일만 지운다. 다른 접두어(`svc-api-...` 등)의 파일, `.gz` 같은 다른 확장자, 디렉터리는 건드리지 않는다. 같은 디렉터리를 쓰는 로그는 접두어를 다르게 둔다.
- **재시작**: 같은 기간의 마지막 파일에 이어 쓰고, 그 파일이 이미 상한에 닿았으면 다음 번호로 시작한다.
- **실패**: 새 파일을 열지 못하면(디스크 가득 참 등) 쓰던 파일에 계속 쓰고 다음 쓰기에서 다시 시도한다.
- **잘못된 값**: `log_rotate`가 `none`, `daily`, `hourly`가 아니거나 개수와 크기가 음수이거나 해석할 수 없으면 앱이 시작 단계에서 오류로 끝난다.
- 압축은 하지 않는다. `OpenFile`을 직접 쓰는 앱은 `logs.WithRotation`, `logs.WithMaxFiles`, `logs.WithMaxSize` 옵션을 쓴다.

## 콘솔 JSON 출력 (Cloud Run 등)

표준 출력의 JSON 을 읽는 환경(Cloud Logging)에서는 콘솔 로그를 JSON 한 줄로 낸다. 옵션을 주지 않으면 지금의 텍스트 출력 그대로이다.

| 옵션 | 설명 |
|---|---|
| `logs.WithConsoleJSON()` | 콘솔 로그를 텍스트 대신 JSON 한 줄로 출력 |
| `logs.WithReplaceAttr(fn)` | JSON 의 필드 이름과 값을 바꾼다. `slog.HandlerOptions.ReplaceAttr` 와 같은 형태. 파일 로그와 콘솔 JSON 에 적용되고 텍스트 콘솔에는 영향이 없다 |

요청 ID(`request_id`), ctx 속성, `WithMaskCols`, `WithConsoleWriter`, `WithLevel`, `WithConsoleTimestampFlag` 는 JSON 에서도 같게 적용된다. 필드 이름은 slog 기본(`time`, `level`, `msg`)이며 Cloud Logging 이름(`severity`, `message`)은 앱이 바꾼다. `LevelAPI` 는 기본 출력에서 `"level":"INFO+1"` 이다.

```go
func cloudLogging(groups []string, a slog.Attr) slog.Attr {
	if len(groups) != 0 {
		return a
	}
	switch a.Key {
	case slog.LevelKey:
		s := a.Value.String()
		switch lv, _ := a.Value.Any().(slog.Level); lv {
		case slog.LevelWarn:
			s = "WARNING"
		case logs.LevelAPI:
			s = "NOTICE"
		}
		return slog.String("severity", s)
	case slog.MessageKey:
		return slog.String("message", a.Value.String())
	}
	return a
}

// apps 를 쓰는 앱: 옵션은 DefaultLoggerInitializer / InitLogger 에 그대로 넘긴다.
apps.WithLoggerInitializer(apps.DefaultLoggerInitializer(
	logs.WithConsoleJSON(), logs.WithReplaceAttr(cloudLogging)))
```

## API 로그 (서버 인터페이스 로그)

- `logs.NewAPILogger(fileOut, opts...)`로 전용 로거(`Log`, `Close`)를 만든다. 여러 개 만들어 쓸 수 있다.
- 레벨은 `logs.LevelAPI`(INFO 바로 위)로 고정이며 `WithLevel`의 영향을 받지 않는다.
- 파일(JSON)에는 `level` 필드가 없다. 콘솔은 기본으로 끄며, 켜면 `[API ]`로 표시한다.
- 패키지 함수 `logs.API(...)`는 `logs.InitAPI(fileOut, opts...)`(또는 `SetDefaultAPI`)로 지정한 기본 API 로거로 기록하고, 지정하지 않았으면 기본 로거로 기록한다.
- `logs.Close()`는 기본 로거와 기본 API 로거의 파일을 모두 닫는다.

## 테스트 코드

- `logtest.Init(t, opts...)`(`logs/logtest`)로 기본 로거를 초기화한다. 로그는 해당 테스트의 `t.Log`로 출력되고(`-v` 또는 실패 시 표시), 테스트가 끝나면 자동으로 해제된다.
- `logtest.Init(t, logtest.Silent())`는 아무것도 출력하지 않는다. `logs.WithLevel(slog.LevelInfo)` 같은 `logs` 옵션도 넘길 수 있다.
- 기본 로거는 전역이므로 `t.Parallel()` 테스트에서는 `logs.NewLogger(...)`로 만든 로거를 주입한다.
