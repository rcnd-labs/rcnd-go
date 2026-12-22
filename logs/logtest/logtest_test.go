package logtest_test

import (
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/rcnd-labs/rcnd-go/logs"
	"github.com/rcnd-labs/rcnd-go/logs/logtest"
)

// fakeTB 는 t.Log 출력과 Cleanup 을 기록하는 testing.TB 이다. (사용하지 않는 메서드는 호출되지 않는다)
type fakeTB struct {
	testing.TB
	mu       sync.Mutex
	lines    []string
	cleanups []func()
}

func (f *fakeTB) Helper() {}
func (f *fakeTB) Log(args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var sb strings.Builder
	for _, a := range args {
		sb.WriteString(a.(string))
	}
	f.lines = append(f.lines, sb.String())
}
func (f *fakeTB) Cleanup(fn func()) { f.cleanups = append(f.cleanups, fn) }
func (f *fakeTB) finish() {
	for _, v := range slices.Backward(f.cleanups) {
		v()
	}
}
func (f *fakeTB) joined() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.lines, "\n")
}

func TestInitDebugToTestLog(t *testing.T) {
	ft := &fakeTB{}
	logtest.Init(ft)
	t.Cleanup(ft.finish)

	logs.Debug("dbg", "k", "v")
	logs.Info("inf")
	logs.API("api-1")

	got := ft.joined()
	for _, want := range []string{"[DEBUG] dbg k=v", "[INFO] inf", "[API ] api-1"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	if strings.HasPrefix(ft.lines[0], "[20") { // 타임스탬프 없음
		t.Fatalf("timestamp must be off: %q", ft.lines[0])
	}
}

func TestInitWithOptions(t *testing.T) {
	ft := &fakeTB{}
	logtest.Init(ft, logs.WithLevel(slog.LevelInfo))
	t.Cleanup(ft.finish)

	logs.Debug("dbg-hidden")
	logs.Info("inf-shown")
	got := ft.joined()
	if strings.Contains(got, "dbg-hidden") || !strings.Contains(got, "inf-shown") {
		t.Fatalf("WithLevel(Info) not applied:\n%s", got)
	}
}

func TestInitSilent(t *testing.T) {
	ft := &fakeTB{}
	logtest.Init(ft, logtest.Silent())
	t.Cleanup(ft.finish)

	logs.Debug("x")
	logs.Info("x")
	logs.Error("x")
	logs.API("x")
	if len(ft.lines) != 0 {
		t.Fatalf("silent must print nothing:\n%s", ft.joined())
	}
	if logs.Default() == nil {
		t.Fatal("Silent still initializes the default logger")
	}
}

func TestInitReplacesPreviousDefaults(t *testing.T) {
	var apiOnly strings.Builder
	logs.InitAPI(&apiOnly) // 이전 테스트가 남긴 기본 API 로거
	t.Cleanup(func() { logs.SetDefault(nil); logs.SetDefaultAPI(nil) })

	ft := &fakeTB{}
	logtest.Init(ft)
	t.Cleanup(ft.finish)

	logs.API("routed")
	if apiOnly.Len() != 0 || !strings.Contains(ft.joined(), "[API ] routed") {
		t.Fatalf("previous API logger must be replaced\napi=%q\nlog=%s", apiOnly.String(), ft.joined())
	}
}

func TestCleanupResetsAndLateWritesAreDropped(t *testing.T) {
	ft := &fakeTB{}
	logtest.Init(ft)
	late := logs.Default() // 끝난 뒤에도 참조를 쥔 goroutine 을 흉내
	logs.Info("during")

	ft.finish()

	if logs.Default() != nil || logs.DefaultAPI() != nil {
		t.Fatal("cleanup must reset defaults")
	}
	n := len(ft.lines)
	late.Info("after-test") // t.Log 호출 없이 버려져야 한다
	if len(ft.lines) != n {
		t.Fatalf("late write must be dropped: %v", ft.lines)
	}
}

func TestWithRealT(t *testing.T) {
	logtest.Init(t)
	logs.Debug("visible with go test -v")
}
