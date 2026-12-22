package logs

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/rcnd-labs/rcnd-go/ctxs"
)

// newTestLogger 는 콘솔(타임스탬프 없음)과 파일(JSON) 출력을 버퍼로 받는 로거를 만든다.
func newTestLogger(t *testing.T, opts ...LoggerOption) (l *Logger, con, file *bytes.Buffer) {
	t.Helper()
	con, file = &bytes.Buffer{}, &bytes.Buffer{}
	all := append([]LoggerOption{WithConsoleWriter(con), WithConsoleTimestampFlag(false)}, opts...)
	return NewLogger(file, all...), con, file
}

func testReqCtx() context.Context {
	ctx := ctxs.WithRequestID(context.Background(), "req-1")
	ctx = ctxs.WithAttr(ctx, "module", "sync")
	return ctxs.WithAttr(ctx, "user", "kim")
}

// testJSONLine 은 파일 로그의 마지막 줄을 맵으로 해석한다.
func testJSONLine(t *testing.T, file *bytes.Buffer) map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(file.String()), "\n")
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &m); err != nil {
		t.Fatalf("invalid json %q: %v", file.String(), err)
	}
	return m
}

func TestContextLogAddsRequestIDAndAttrs(t *testing.T) {
	l, con, file := newTestLogger(t)
	l.InfoContext(testReqCtx(), "photo applied", "count", 3)

	// 콘솔 : [LEVEL] [request_id] 메시지, 컨텍스트 속성 다음 호출 속성
	if got, want := strings.TrimSpace(con.String()), "[INFO] [req-1] photo applied module=sync user=kim count=3"; got != want {
		t.Fatalf("console = %q, want %q", got, want)
	}

	// 파일 : request_id 가 첫 속성, 그다음 컨텍스트 속성, 호출 속성 순서
	raw := file.String()
	order := []string{`"msg":"photo applied"`, `"request_id":"req-1"`, `"module":"sync"`, `"user":"kim"`, `"count":3`}
	prev := -1
	for _, key := range order {
		i := strings.Index(raw, key)
		if i < 0 || i < prev {
			t.Fatalf("file log order wrong at %s: %s", key, raw)
		}
		prev = i
	}
	m := testJSONLine(t, file)
	if m["request_id"] != "req-1" || m["module"] != "sync" || m["level"] != "INFO" {
		t.Fatalf("file log = %v", m)
	}
}

func TestContextLogAllLevels(t *testing.T) {
	l, con, file := newTestLogger(t)
	ctx := ctxs.WithRequestID(context.Background(), "r")
	l.DebugContext(ctx, "d")
	l.InfoContext(ctx, "i")
	l.WarnContext(ctx, "w")
	l.ErrorContext(ctx, "e")

	for _, want := range []string{"[DEBUG] [r] d", "[INFO] [r] i", "[WARN] [r] w", "[ERROR] [r] e"} {
		if !strings.Contains(con.String(), want) {
			t.Errorf("console missing %q:\n%s", want, con.String())
		}
	}
	if n := strings.Count(file.String(), `"request_id":"r"`); n != 4 {
		t.Errorf("file request_id count = %d, want 4:\n%s", n, file.String())
	}
}

func TestLogWithoutContextHasNoContextAttrs(t *testing.T) {
	l, con, file := newTestLogger(t)

	// 컨텍스트를 받지 않는 함수는 이전과 같은 출력
	l.Info("plain", "k", "v")
	if got, want := strings.TrimSpace(con.String()), "[INFO] plain k=v"; got != want {
		t.Fatalf("console = %q, want %q", got, want)
	}
	m := testJSONLine(t, file)
	if _, ok := m["request_id"]; ok {
		t.Fatalf("request_id must not appear: %v", m)
	}

	// 값이 없는 컨텍스트와 nil 컨텍스트도 같은 출력
	con.Reset()
	file.Reset()
	l.InfoContext(context.Background(), "plain", "k", "v")
	var nilCtx context.Context               // 리터럴 nil 은 린터가 막으므로 nil 값 변수로 넘긴다
	l.InfoContext(nilCtx, "plain", "k", "v") // nil 컨텍스트도 방어한다
	if got := strings.Count(con.String(), "[INFO] plain k=v\n"); got != 2 {
		t.Fatalf("console = %q", con.String())
	}
	if strings.Contains(file.String(), "request_id") {
		t.Fatalf("file = %q", file.String())
	}
}

func TestWarnLevel(t *testing.T) {
	l, con, file := newTestLogger(t, WithLevel(slog.LevelWarn))
	l.Info("hidden")
	l.Warn("shown")
	if strings.Contains(con.String(), "hidden") || !strings.Contains(con.String(), "[WARN] shown") {
		t.Fatalf("console = %q", con.String())
	}
	if m := testJSONLine(t, file); m["level"] != "WARN" || m["msg"] != "shown" {
		t.Fatalf("file = %v", m)
	}

	// 최소 레벨이 Error 이면 Warn 은 출력되지 않는다
	con.Reset()
	file.Reset()
	l.SetLevel(slog.LevelError)
	l.Warn("hidden")
	l.WarnContext(testReqCtx(), "hidden")
	if con.Len() != 0 || file.Len() != 0 {
		t.Fatalf("warn must be filtered: console=%q file=%q", con.String(), file.String())
	}
}

func TestContextAttrsAreMasked(t *testing.T) {
	// 파일 : 이메일·토큰·비밀번호 규칙 / 콘솔 : WithMaskCols
	ctx := ctxs.WithAttr(context.Background(), "email", "kim@example.com")
	ctx = ctxs.WithAttr(ctx, "password", "p@ss")
	ctx = ctxs.WithAttr(ctx, "phone_num", "010-1234-5678")
	ctx = ctxs.WithAttr(ctx, "module", "sync")

	l, con, file := newTestLogger(t, WithMaskCols([]string{"phone_num", "password"}))
	l.InfoContext(ctx, "masked")

	m := testJSONLine(t, file)
	if m["email"] != "k***@example.com" || m["password"] != "***" || m["module"] != "sync" {
		t.Fatalf("file masking = %v", m)
	}
	out := con.String()
	for _, secret := range []string{"p@ss", "010-1234-5678"} {
		if strings.Contains(out, secret) {
			t.Fatalf("console leaked %q: %s", secret, out)
		}
	}
	if !strings.Contains(out, "password=***") || !strings.Contains(out, "phone_num=***") || !strings.Contains(out, "module=sync") {
		t.Fatalf("console masking = %q", out)
	}
}

func TestSameKeyInCallAndContextBothPrinted(t *testing.T) {
	l, con, _ := newTestLogger(t)
	ctx := ctxs.WithAttr(context.Background(), "k", "ctx")
	l.InfoContext(ctx, "m", "k", "call")
	if got, want := strings.TrimSpace(con.String()), "[INFO] m k=ctx k=call"; got != want {
		t.Fatalf("console = %q, want %q", got, want)
	}
}

func TestContextLogKeepsAttrsAfterWithGroup(t *testing.T) {
	l, con, file := newTestLogger(t)
	g := l.WithGroup("g")
	g.InfoContext(testReqCtx(), "grouped")
	if !strings.Contains(con.String(), "[INFO] [req-1] grouped module=sync") {
		t.Fatalf("console = %q", con.String())
	}
	if !strings.Contains(file.String(), `"request_id":"req-1"`) {
		t.Fatalf("file = %q", file.String())
	}
}

func TestContextLogDoesNotModifyContextAttrs(t *testing.T) {
	l, _, _ := newTestLogger(t)
	ctx := testReqCtx()
	before := len(ctxs.Attrs(ctx))
	for range 3 {
		l.InfoContext(ctx, "m", "extra", 1)
	}
	if got := len(ctxs.Attrs(ctx)); got != before {
		t.Fatalf("context attrs changed: %d -> %d", before, got)
	}
}

func TestPackageContextFunctions(t *testing.T) {
	SetDefault(nil)
	// 기본 로거가 없으면 아무것도 하지 않는다
	DebugContext(testReqCtx(), "x")
	InfoContext(testReqCtx(), "x")
	WarnContext(testReqCtx(), "x")
	ErrorContext(testReqCtx(), "x")
	Warn("x")

	l, con, file := newTestLogger(t)
	SetDefault(l)
	t.Cleanup(func() { SetDefault(nil) })

	InfoContext(testReqCtx(), "via package", "k", 1)
	WarnContext(testReqCtx(), "warned")
	Warn("plain warn")
	if !strings.Contains(con.String(), "[INFO] [req-1] via package module=sync user=kim k=1") ||
		!strings.Contains(con.String(), "[WARN] [req-1] warned") ||
		!strings.Contains(con.String(), "[WARN] plain warn") {
		t.Fatalf("console = %q", con.String())
	}
	if strings.Count(file.String(), `"request_id":"req-1"`) != 2 {
		t.Fatalf("file = %q", file.String())
	}
}

func TestCtxAttrs(t *testing.T) {
	var nilCtx context.Context
	if id, attrs := ctxAttrs(nilCtx); id != "" || attrs != nil {
		t.Fatalf("nil ctx = %q, %v", id, attrs)
	}
	if id, attrs := ctxAttrs(context.Background()); id != "" || attrs != nil {
		t.Fatalf("empty ctx = %q, %v", id, attrs)
	}
	id, attrs := ctxAttrs(testReqCtx())
	if id != "req-1" || len(attrs) != 2 || attrs[0].Key != "module" || attrs[1].Key != "user" {
		t.Fatalf("ctx = %q, %v", id, attrs)
	}
}

func TestMaskUsesLastNameOfDottedKey(t *testing.T) {
	l, con, file := newTestLogger(t, WithMaskCols([]string{"phone_num", "password"}))
	l.Info("dotted", "param.password", "p@ss", "param.phone_num", "010-1234-5678", "param.name", "kim")

	m := testJSONLine(t, file)
	if m["param.password"] != "***" || m["param.name"] != "kim" {
		t.Fatalf("file = %v", m)
	}
	out := con.String()
	if strings.Contains(out, "p@ss") || strings.Contains(out, "010-1234-5678") || !strings.Contains(out, "param.name=kim") {
		t.Fatalf("console = %q", out)
	}
}

func TestEnabled(t *testing.T) {
	l, _, _ := newTestLogger(t, WithLevel(slog.LevelWarn))
	if l.Enabled(slog.LevelInfo) || !l.Enabled(slog.LevelWarn) || !l.Enabled(slog.LevelError) {
		t.Fatal("level filter")
	}
	l.SetLevel(slog.LevelDebug)
	if !l.Enabled(slog.LevelDebug) {
		t.Fatal("after SetLevel")
	}

	// 콘솔도 파일도 없으면 어느 레벨도 기록되지 않는다
	quiet := NewLogger(nil, WithConsoleFlag(false))
	if quiet.Enabled(slog.LevelError) {
		t.Fatal("no output")
	}

	SetDefault(nil)
	if Enabled(slog.LevelError) {
		t.Fatal("no default logger")
	}
	SetDefault(l)
	t.Cleanup(func() { SetDefault(nil) })
	if !Enabled(slog.LevelDebug) {
		t.Fatal("default logger")
	}
}
