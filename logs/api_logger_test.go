package logs_test

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/rcnd-labs/rcnd-go/logs"
)

func resetDefaults(t *testing.T) {
	t.Helper()
	t.Cleanup(func() { logs.SetDefault(nil); logs.SetDefaultAPI(nil) })
}

func TestNewAPILoggerDefaults(t *testing.T) {
	var file bytes.Buffer
	a := logs.NewAPILogger(&file)
	a.Log("api-1", "path", "/v1/x", "status", 200)

	s := file.String()
	if !strings.Contains(s, `"msg":"api-1"`) || !strings.Contains(s, `"path":"/v1/x"`) || !strings.Contains(s, `"status":200`) {
		t.Fatalf("file = %q", s)
	}
	if strings.Contains(s, `"level"`) {
		t.Fatalf("API file log must not have level: %q", s)
	}
}

func TestNewAPILoggerConsoleOffByDefaultAndOptIn(t *testing.T) {
	var con bytes.Buffer
	logs.NewAPILogger(nil, logs.WithConsoleWriter(&con)).Log("quiet")
	if con.Len() != 0 {
		t.Fatalf("console must be off by default: %q", con.String())
	}

	logs.NewAPILogger(nil, logs.WithConsoleWriter(&con), logs.WithConsoleFlag(true)).Log("loud")
	if !strings.Contains(con.String(), "[API ] loud") {
		t.Fatalf("console on: %q", con.String())
	}
}

func TestAPILoggerIgnoresLevelOption(t *testing.T) {
	var file bytes.Buffer
	logs.NewAPILogger(&file, logs.WithLevel(slog.LevelError)).Log("still-logged")
	if !strings.Contains(file.String(), "still-logged") {
		t.Fatalf("API must ignore WithLevel: %q", file.String())
	}
}

func TestAPILoggersAreIndependent(t *testing.T) {
	var f1, f2 bytes.Buffer
	a1, a2 := logs.NewAPILogger(&f1), logs.NewAPILogger(&f2)
	a1.Log("only-1")
	a2.Log("only-2")
	if strings.Contains(f1.String(), "only-2") || strings.Contains(f2.String(), "only-1") ||
		!strings.Contains(f1.String(), "only-1") || !strings.Contains(f2.String(), "only-2") {
		t.Fatalf("loggers must not share output\nf1=%q\nf2=%q", f1.String(), f2.String())
	}
}

func TestAPILoggerCloseAndNil(t *testing.T) {
	w, err := logs.OpenFile(t.TempDir(), "api")
	if err != nil {
		t.Fatal(err)
	}
	a := logs.NewAPILogger(w)
	a.Log("x")
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("x")); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("file writer must be closed: %v", err)
	}
	a.Log("after close") // 무시, 패닉 없음

	var nilLogger *logs.APILogger
	nilLogger.Log("x")
	if err := nilLogger.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPackageAPIUsesDefaultAPILogger(t *testing.T) {
	resetDefaults(t)
	var mainFile, apiFile, con bytes.Buffer
	logs.Init(&mainFile, logs.WithConsoleWriter(&con), logs.WithConsoleFlag(false))
	logs.InitAPI(&apiFile)

	logs.API("to-api", "k", "v")
	logs.Info("to-main")

	if !strings.Contains(apiFile.String(), "to-api") || strings.Contains(apiFile.String(), "to-main") {
		t.Fatalf("api file = %q", apiFile.String())
	}
	if strings.Contains(mainFile.String(), "to-api") || !strings.Contains(mainFile.String(), "to-main") {
		t.Fatalf("main file = %q", mainFile.String())
	}
	if logs.DefaultAPI() == nil {
		t.Fatal("DefaultAPI() is nil after InitAPI")
	}
}

func TestPackageAPIFallsBackToDefaultLogger(t *testing.T) {
	resetDefaults(t)
	var mainFile, con bytes.Buffer
	logs.Init(&mainFile, logs.WithConsoleWriter(&con))

	logs.API("fallback-msg")
	if !strings.Contains(mainFile.String(), "fallback-msg") || strings.Contains(mainFile.String(), `"level"`) {
		t.Fatalf("fallback file = %q", mainFile.String())
	}
	if !strings.Contains(con.String(), "[API ] fallback-msg") {
		t.Fatalf("fallback console = %q", con.String())
	}

	// 기본 API 로거를 해제하면 다시 기본 로거로 되돌아간다
	var apiFile bytes.Buffer
	logs.InitAPI(&apiFile)
	logs.SetDefaultAPI(nil)
	mainFile.Reset()
	logs.API("again")
	if apiFile.Len() != 0 || !strings.Contains(mainFile.String(), "again") {
		t.Fatalf("after SetDefaultAPI(nil): api=%q main=%q", apiFile.String(), mainFile.String())
	}
}

func TestPackageAPISilentWithoutAnyLogger(t *testing.T) {
	resetDefaults(t)
	logs.API("nothing") // 패닉 없음
}

func TestCloseClosesBothDefaults(t *testing.T) {
	resetDefaults(t)
	mw, err := logs.OpenFile(t.TempDir(), "main")
	if err != nil {
		t.Fatal(err)
	}
	aw, err := logs.OpenFile(t.TempDir(), "api")
	if err != nil {
		t.Fatal(err)
	}
	logs.Init(mw, logs.WithConsoleFlag(false))
	logs.InitAPI(aw)

	if err := logs.Close(); err != nil {
		t.Fatal(err)
	}
	for name, w := range map[string]*logs.FileWriter{"main": mw, "api": aw} {
		if _, err := w.Write([]byte("x")); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("%s file must be closed: %v", name, err)
		}
	}
	if logs.Default() != nil || logs.DefaultAPI() != nil {
		t.Fatal("Close must clear both defaults")
	}
	if err := logs.Close(); err != nil { // 중복 호출 안전
		t.Fatal(err)
	}
}

func TestDefaultAPIConcurrent(t *testing.T) {
	resetDefaults(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 200 {
				logs.InitAPI(&bytes.Buffer{})
				_ = logs.Close()
			}
		}()
		go func() {
			defer wg.Done()
			for range 200 {
				logs.API("x")
			}
		}()
	}
	wg.Wait()
}
