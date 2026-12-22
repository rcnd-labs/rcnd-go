# 기여 안내

`rcnd-go`에 코드를 올리거나 고치는 사람을 위한 안내이다. 라이브러리를 가져다 쓰는 방법은 [README](README.md)를 본다.

## 코드를 올릴 때의 기준

새 코드를 common에 올릴지는 아래 기준으로 판단한다.

| 기준 | 내용 |
|---|---|
| 재사용 | 두 개 이상의 프로젝트가 같은 코드를 이미 갖고 있거나 갖게 될 것으로 예상한다. 아직 쓰이지 않아도 이후 프로젝트가 쓰도록 둘 수 있으며, 사용처가 없다는 이유만으로 제거하지 않는다 |
| 스타일 통일 | 프로젝트마다 다르게 쓰던 표현(값 선택, 기본값 처리 등)을 공통 함수로 두어 코딩 스타일을 일관되게 한다 |
| 도메인 무관 | 특정 서비스의 업무 지식이 없다 |
| 안정성 | API가 작고 쉽게 바뀌지 않는다. 한 번 공개하면 바꾸기 어렵다 |
| 표준 위임 | 표준 라이브러리와 같은 일을 하는 함수는 직접 구현하지 않고 표준 함수에 위임한다. 문자열 처리를 `utils.String` 하나로 쓸 수 있도록 표준과 겹치는 함수도 제공한다 |
| 영역 | 라이프사이클, 컨텍스트, 로깅, DB 접근, 공통 데이터 구조, 변환·문자열·날짜 유틸 중 하나에 속한다 |

## 패키지 의존 규칙

표의 각 패키지는 오른쪽 열의 common 패키지만 import할 수 있다. 새 코드는 맞는 패키지에 두거나 새 패키지로 만든다.

| 패키지 | import할 수 있는 common 패키지 |
|---|---|
| `ctxs` | 없음 |
| `utils` | 없음 |
| `clocks` | 없음 |
| `dss` | `utils` |
| `logs` | `ctxs`, `utils` |
| `dbs` | `ctxs`, `logs`, `dss` |
| `apps` | `ctxs`, `logs`, `utils` |

이 규칙은 `internal/depcheck`의 테스트가 검사한다. `dbs`는 DB 드라이버를 import하지 않으며 드라이버는 사용처가 고른다.

## 개발

```bash
GOWORK=off go vet ./...
GOWORK=off go test -race ./...
CGO_ENABLED=0 GOWORK=off go build ./...   # cgo 없이 빌드된다
GOWORK=off go fix -diff ./...             # 현대화 제안 확인
```

- `go.work`가 있는 상위 디렉터리에서 작업한다면 `GOWORK=off`를 붙인다.
- `dbs`의 테스트는 `modernc.org/sqlite`(순수 Go, 테스트 전용)를 쓴다. PostgreSQL 서버를 대상으로 한 통합 테스트는 없으며 `$1` 변환과 DSN 조립만 단위 테스트로 검증한다.
- 벤치마크: `go test -bench . ./ctxs ./logs ./dbs`.

## 서비스와 함께 개발할 때 (Go workspace)

이 라이브러리를 고치면서 서비스에 바로 반영해 보려면 저장소를 clone한 뒤 서비스와 함께 Go workspace로 묶는다. 같은 모듈 경로를 로컬 디렉터리로 해석하므로 서비스는 수정한 로컬 소스를 그대로 쓴다.

```bash
mkdir workspace && cd workspace
git clone https://github.com/rcnd-labs/rcnd-go.git
git clone https://github.com/rcnd-labs/<your-service>.git
go work init ./rcnd-go ./<your-service>
```

- `go.work`는 개인 개발 환경 설정이므로 서비스 저장소에 커밋하지 않는다.
- workspace를 쓰지 않으려면 서비스 `go.mod`에 `replace github.com/rcnd-labs/rcnd-go => ../rcnd-go`을 둘 수도 있다. 이 줄은 커밋하지 않거나 배포 전에 지운다.
- workspace 밖(CI 등)에서는 `go.mod`의 `require`에 적은 공개 버전으로 빌드된다.

## 참고

- [Tutorial: Getting started with multi-module workspaces](https://go.dev/doc/tutorial/workspaces)
- [Go Modules Reference: Workspaces](https://go.dev/ref/mod#workspaces)
