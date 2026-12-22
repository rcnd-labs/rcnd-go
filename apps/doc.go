// Package apps 는 앱의 라이프사이클(생성, 설정 로딩, 준비, 실행, 종료)을 관리한다.
//
// 앱이 만든 루트 컨텍스트는 핸들러 인자로 전달되어 모듈, 로그, DB 쿼리까지 이어진다.
// apps 는 ctxs, logs, utils 에 의존하며 dbs 와 Wails 에는 의존하지 않는다.
//
// # Wails 앱과 iOS, iPadOS 앱
//
// Wails 를 쓰는 앱은 Wails 의 종료 훅을 CanClose(종료해도 되는가)와 Shutdown(종료 확정, Finalizer 실행)에 연결한다.
// iOS 에서는 프로세스 인자를 통제하지 못하므로 WithArgs(nil) 로 인자를 파싱하지 않게 하고,
// 로그 경로(LogBasePath)를 앱 샌드박스 경로로 바꾸며, OnShutdown 이 호출되지 않으므로 ApplicationWillTerminate 에도 Shutdown 을 연결한다.
// 연결 방법과 예제는 https://github.com/rcnd-labs/rcnd-go/blob/main/docs/wails.md 를 본다.
package apps
