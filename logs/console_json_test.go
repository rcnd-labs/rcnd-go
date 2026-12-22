package logs_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/rcnd-labs/rcnd-go/ctxs"
	"github.com/rcnd-labs/rcnd-go/logs"
)

// testConsoleLine 은 콘솔 출력 한 줄을 JSON 으로 읽는다.
func testConsoleLine(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	line := strings.TrimSpace(buf.String())
	if strings.Contains(line, "\n") {
		t.Fatalf("want one line, got %q", line)
	}
	m := map[string]any{}
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatalf("not JSON: %q: %v", line, err)
	}
	return m
}

// 옵션이 없으면 텍스트 출력이 그대로여야 한다.
func TestConsoleJSON_DefaultIsText(t *testing.T) {
	var buf bytes.Buffer
	l := logs.NewLogger(nil, logs.WithConsoleWriter(&buf), logs.WithConsoleTimestampFlag(false))
	l.Info("hello", "k", "v")
	if got, want := buf.String(), "[INFO] hello k=v\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestConsoleJSON_Basic(t *testing.T) {
	var buf bytes.Buffer
	l := logs.NewLogger(nil, logs.WithConsoleJSON(), logs.WithConsoleWriter(&buf))
	l.Info("hello", "k", "v")
	m := testConsoleLine(t, &buf)
	if m["level"] != "INFO" || m["msg"] != "hello" || m["k"] != "v" || m["time"] == nil {
		t.Fatalf("got %v", m)
	}
}

// 옵션 순서와 관계없이 출력 대상이 적용된다.
func TestConsoleJSON_OptionOrder(t *testing.T) {
	var buf bytes.Buffer
	l := logs.NewLogger(nil, logs.WithConsoleWriter(&buf), logs.WithConsoleJSON())
	l.Info("x")
	testConsoleLine(t, &buf)
}

func TestConsoleJSON_ContextAndMask(t *testing.T) {
	var buf bytes.Buffer
	l := logs.NewLogger(nil, logs.WithConsoleJSON(), logs.WithConsoleWriter(&buf),
		logs.WithMaskCols([]string{"phone_num"}))
	ctx := ctxs.WithAttr(ctxs.WithRequestID(context.Background(), "req-1"), "phone_num", "010-1234")
	l.InfoContext(ctx, "m", "phone_num", "010-9999", "k", 1)
	m := testConsoleLine(t, &buf)
	if m["request_id"] != "req-1" || m["phone_num"] != "***" || m["k"] != float64(1) {
		t.Fatalf("got %v", m)
	}
	if strings.Contains(buf.String(), "010-") {
		t.Fatalf("masked value leaked: %s", buf.String())
	}
}

func TestConsoleJSON_LevelAndTimestamp(t *testing.T) {
	var buf bytes.Buffer
	l := logs.NewLogger(nil, logs.WithConsoleJSON(), logs.WithConsoleWriter(&buf),
		logs.WithLevel(slog.LevelWarn), logs.WithConsoleTimestampFlag(false))
	l.Info("dropped")
	if buf.Len() != 0 {
		t.Fatalf("info must be filtered: %q", buf.String())
	}
	l.Warn("kept")
	m := testConsoleLine(t, &buf)
	if _, ok := m["time"]; ok {
		t.Fatalf("time must be omitted: %v", m)
	}
}

func TestConsoleJSON_Group(t *testing.T) {
	var buf bytes.Buffer
	l := logs.NewLogger(nil, logs.WithConsoleJSON(), logs.WithConsoleWriter(&buf)).WithGroup("g")
	l.Info("m", "k", "v")
	m := testConsoleLine(t, &buf)
	g, _ := m["g"].(map[string]any)
	if g["k"] != "v" {
		t.Fatalf("got %v", m)
	}
}

// Cloud Logging 이름으로 바꾸는 예: level→severity, msg→message, WARN→WARNING, LevelAPI→NOTICE.
func TestConsoleJSON_ReplaceAttrCloudLogging(t *testing.T) {
	replace := func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) != 0 {
			return a
		}
		switch a.Key {
		case slog.LevelKey:
			lv, _ := a.Value.Any().(slog.Level)
			s := lv.String()
			switch lv {
			case logs.LevelAPI:
				s = "NOTICE"
			case slog.LevelWarn:
				s = "WARNING"
			}
			return slog.String("severity", s)
		case slog.MessageKey:
			return slog.String("message", a.Value.String())
		}
		return a
	}
	tests := []struct {
		name     string
		log      func(l *logs.Logger)
		severity string
	}{
		{"info", func(l *logs.Logger) { l.Info("m") }, "INFO"},
		{"warn", func(l *logs.Logger) { l.Warn("m") }, "WARNING"},
		{"error", func(l *logs.Logger) { l.Error("m") }, "ERROR"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			l := logs.NewLogger(nil, logs.WithConsoleJSON(), logs.WithConsoleWriter(&buf), logs.WithReplaceAttr(replace))
			tt.log(l)
			m := testConsoleLine(t, &buf)
			if m["severity"] != tt.severity || m["message"] != "m" {
				t.Fatalf("got %v", m)
			}
			if _, ok := m["level"]; ok {
				t.Fatalf("level must be renamed: %v", m)
			}
			if _, ok := m["msg"]; ok {
				t.Fatalf("msg must be renamed: %v", m)
			}
		})
	}
}

// 사용자 정의 레벨(LevelAPI)은 기본 출력에서 "INFO+1" 이고, WithReplaceAttr 로 바꿀 수 있다.
func TestConsoleJSON_LevelAPI(t *testing.T) {
	for _, tt := range []struct {
		name    string
		opts    []logs.LoggerOption
		wantKey string
		want    string
	}{
		{"default", nil, "level", "INFO+1"},
		{"replaced", []logs.LoggerOption{logs.WithReplaceAttr(func(g []string, a slog.Attr) slog.Attr {
			if len(g) == 0 && a.Key == slog.LevelKey {
				if lv, _ := a.Value.Any().(slog.Level); lv == logs.LevelAPI {
					return slog.String("severity", "NOTICE")
				}
			}
			return a
		})}, "severity", "NOTICE"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			opts := append([]logs.LoggerOption{logs.WithConsoleFlag(true), logs.WithConsoleJSON(), logs.WithConsoleWriter(&buf)}, tt.opts...)
			l := logs.NewAPILogger(nil, opts...)
			l.Log("api-call", "path", "/x")
			m := testConsoleLine(t, &buf)
			if m[tt.wantKey] != tt.want || m["msg"] != "api-call" {
				t.Fatalf("got %v", m)
			}
		})
	}
}

// 텍스트 콘솔 출력에서는 WithReplaceAttr 가 영향이 없다.
func TestConsoleJSON_ReplaceAttrIgnoredInText(t *testing.T) {
	var buf bytes.Buffer
	l := logs.NewLogger(nil, logs.WithConsoleWriter(&buf), logs.WithConsoleTimestampFlag(false),
		logs.WithReplaceAttr(func(_ []string, a slog.Attr) slog.Attr { return slog.Attr{} }))
	l.Info("hello")
	if got := buf.String(); got != "[INFO] hello\n" {
		t.Fatalf("got %q", got)
	}
}

// WithReplaceAttr 는 파일 로그(JSON)에도 적용된다. 콘솔 JSON 을 켜지 않아도 된다.
func TestReplaceAttr_File(t *testing.T) {
	var file bytes.Buffer
	l := logs.NewLogger(&file, logs.WithConsoleFlag(false), logs.WithReplaceAttr(func(g []string, a slog.Attr) slog.Attr {
		if len(g) == 0 && a.Key == slog.MessageKey {
			return slog.String("message", a.Value.String())
		}
		return a
	}))
	l.Info("hello", "k", "v")
	m := testConsoleLine(t, &file)
	if m["message"] != "hello" || m["k"] != "v" {
		t.Fatalf("got %v", m)
	}
	if _, ok := m["msg"]; ok {
		t.Fatalf("msg must be renamed: %v", m)
	}
}

// 파일 로그의 LevelAPI 는 level 을 기록하지 않는 기존 동작이 유지된다.
func TestReplaceAttr_FileLevelAPIStaysOmitted(t *testing.T) {
	var file bytes.Buffer
	a := logs.NewAPILogger(&file, logs.WithReplaceAttr(func(_ []string, a slog.Attr) slog.Attr { return a }))
	a.Log("api-call")
	m := testConsoleLine(t, &file)
	if _, ok := m["level"]; ok {
		t.Fatalf("level must be omitted: %v", m)
	}
}
