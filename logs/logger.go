package logs

import (
	"context"
	"io"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/rcnd-labs/rcnd-go/utils"
)

type Logger struct {
	// base_logger
	consoleLogger     *slog.Logger
	fileLogger        *slog.Logger
	consoleLogHandler *ConsoleLogHandler
	fileLogHandler    *FileLogHandler
	fileOut           io.Writer      // Close 시 FileWriter 를 닫기 위해 보관
	level             *slog.LevelVar // 콘솔·파일 핸들러가 공유하는 최소 레벨
	// context
	// options
	// - level
	// - console
	levelPrefixFlag bool
	consoleFlag     bool
}

type LoggerOption func(*Logger)

const (
	defaultConsoleFlag          = true
	defaultConsoleTimestampFlag = true
	defaultTimestampFlag        = true
	defaultLevelPrefixFlag      = true
)

func WithConsoleFlag(f bool) LoggerOption {
	return func(l *Logger) {
		l.consoleFlag = f
	}
}

func WithConsoleTimestampFlag(f bool) LoggerOption {
	return func(l *Logger) {
		if l.consoleLogger != nil {
			l.consoleLogHandler.timestampFlag = f
		}
	}
}

func WithTimestampFlag(f bool) LoggerOption {
	return func(l *Logger) {
		if l.fileLogHandler != nil {
			l.fileLogHandler.timestampFlag = f
		}
	}
}

// WithLevelPrefixFlag 는 콘솔 로그 줄에 `[INFO]` 같은 레벨 표시를 붙일지 정한다. (기본 true)
// 파일(JSON) 로그는 level 필드가 항상 있으므로 영향이 없다.
func WithLevelPrefixFlag(f bool) LoggerOption {
	return func(l *Logger) {
		l.levelPrefixFlag = f
		if l.consoleLogHandler != nil {
			l.consoleLogHandler.levelPrefixFlag = f
		}
	}
}

// WithConsoleWriter 는 콘솔 로그의 출력 대상을 바꾼다. (기본 os.Stdout)
// CLI 처럼 stdout 이 결과 출력 전용인 앱은 os.Stderr 나 io.Discard 를 지정한다. nil 이면 무시한다.
func WithConsoleWriter(w io.Writer) LoggerOption {
	return func(l *Logger) {
		if w != nil && l.consoleLogHandler != nil {
			l.consoleLogHandler.writer = w
		}
	}
}

// WithLevel 은 콘솔·파일 로그의 최소 레벨을 지정한다. (기본 slog.LevelDebug)
func WithLevel(level slog.Level) LoggerOption {
	return func(l *Logger) {
		l.level.Set(level)
	}
}

// WithConsoleJSON 은 콘솔 로그를 텍스트 대신 JSON 한 줄로 출력한다. (기본 꺼짐)
// Cloud Logging 처럼 표준 출력의 JSON 을 읽는 환경에서 쓴다. 요청 ID(request_id), 컨텍스트 속성,
// WithMaskCols, WithConsoleWriter, WithLevel, WithConsoleTimestampFlag 가 그대로 적용된다.
// 텍스트 전용인 WithLevelPrefixFlag 는 영향이 없다. 필드 이름은 slog 기본(time, level, msg)이며
// WithReplaceAttr 로 바꾼다. LevelAPI 는 level 값이 "INFO+1" 로 나온다.
func WithConsoleJSON() LoggerOption {
	return func(l *Logger) {
		if l.consoleLogHandler != nil {
			l.consoleLogHandler.jsonFlag = true
		}
	}
}

// WithReplaceAttr 는 JSON 출력(파일 로그, 그리고 WithConsoleJSON 을 켠 콘솔 로그)의 필드 이름과 값을 바꾼다.
// slog.HandlerOptions.ReplaceAttr 와 같은 형태이며, time, level, msg 는 groups 가 비어 있을 때 전달된다.
// level 의 값은 slog.Level 이다. 텍스트 콘솔 출력에는 영향이 없다.
// 파일 로그에서 LevelAPI 의 level 은 기존처럼 기록하지 않으며 fn 에도 전달되지 않는다.
//
//	logs.WithReplaceAttr(func(g []string, a slog.Attr) slog.Attr {
//		if len(g) == 0 && a.Key == slog.LevelKey { return slog.String("severity", "...") }
//		return a
//	})
func WithReplaceAttr(fn func(groups []string, a slog.Attr) slog.Attr) LoggerOption {
	return func(l *Logger) {
		if l.consoleLogHandler != nil {
			l.consoleLogHandler.replaceAttr = fn
		}
		if l.fileLogHandler != nil {
			l.fileLogHandler.replaceAttr = fn
		}
	}
}

func WithMaskCols(maskCols []string) LoggerOption {
	return func(l *Logger) {
		if l.fileLogHandler != nil {
			l.fileLogHandler.maskCols = slices.Clone(maskCols)
		}
		if l.consoleLogHandler != nil {
			l.consoleLogHandler.maskCols = slices.Clone(maskCols)
		}
	}
}

func NewLogger(fileOut io.Writer, opts ...LoggerOption) *Logger {
	var consoleLogger, fileLogger *slog.Logger

	level := &slog.LevelVar{}
	level.Set(slog.LevelDebug)

	// Console 로깅을 위한 handler, logger
	consoleLogHandler := NewConsoleLogHandler(os.Stdout, &slog.HandlerOptions{
		AddSource: false,
		Level:     level,
	})
	consoleLogger = slog.New(consoleLogHandler)

	// File 출력용 Writer 가 있다면 파일 출력을 위한 handler, logger 생성
	var fileLogHandler *FileLogHandler
	if fileOut != nil {
		fileLogHandler = NewFileLogHandler(fileOut, &slog.HandlerOptions{
			AddSource: false,
			Level:     level,
		})

		fileLogger = slog.New(fileLogHandler)
	}

	l := &Logger{
		consoleLogger:     consoleLogger,
		consoleLogHandler: consoleLogHandler,
		fileLogger:        fileLogger,
		fileLogHandler:    fileLogHandler,
		fileOut:           fileOut,
		level:             level,
		levelPrefixFlag:   defaultLevelPrefixFlag,
		consoleFlag:       defaultConsoleFlag,
	}
	for _, opt := range opts {
		opt(l)
	}
	// 옵션이 모두 적용된 뒤에 JSON 핸들러를 만든다
	consoleLogHandler.initJSON()
	if fileLogHandler != nil {
		fileLogHandler.initNext()
	}
	return l
}

// SetLevel 은 실행 중에 최소 레벨을 바꾼다. WithGroup 으로 만든 로거에도 적용된다.
func (v *Logger) SetLevel(level slog.Level) {
	v.level.Set(level)
}

// Enabled 는 level 의 로그가 어딘가에 기록되는지 알려 준다. 값이 비싼 속성을 만들기 전에 확인하는 용도이다.
// (최소 레벨 이상이고, 콘솔 또는 파일 출력이 켜져 있을 때 true)
func (v *Logger) Enabled(level slog.Level) bool {
	if level < v.level.Level() {
		return false
	}
	return (v.consoleFlag && v.consoleLogger != nil) || v.fileLogger != nil
}

// Close 는 로거가 쓰던 파일 출력(OpenFile 이 돌려준 *FileWriter)을 닫는다.
// 호출자가 직접 넘긴 다른 io.Writer 는 닫지 않는다. (os.Stdout 등을 실수로 닫지 않기 위함)
func (v *Logger) Close() error {
	if w, ok := v.fileOut.(*FileWriter); ok {
		return w.Close()
	}
	return nil
}

func (v *Logger) WithGroup(name string) *Logger {
	var consoleLogger, fileLogger *slog.Logger
	var consoleLogHandler *ConsoleLogHandler
	var fileLogHandler *FileLogHandler

	consoleLogger = v.consoleLogger.WithGroup(name)
	consoleLogHandler = (consoleLogger.Handler()).(*ConsoleLogHandler)

	if v.fileLogger != nil {
		fileLogger = v.fileLogger.WithGroup(name)
		fileLogHandler = (fileLogger.Handler()).(*FileLogHandler)
	}

	l := &Logger{
		consoleLogger:     consoleLogger,
		consoleLogHandler: consoleLogHandler,
		fileLogger:        fileLogger,
		fileLogHandler:    fileLogHandler,
		fileOut:           v.fileOut,
		level:             v.level,
		levelPrefixFlag:   v.levelPrefixFlag,
		consoleFlag:       v.consoleFlag,
	}

	return l
}

// log 는 콘솔·파일 로거에 지정한 레벨로 기록한다. ctx 의 request_id 와 속성은 핸들러가 붙인다.
func (v *Logger) log(ctx context.Context, level slog.Level, fm string, a ...any) {
	if v.consoleFlag && v.consoleLogger != nil {
		v.consoleLogger.Log(ctx, level, fm, a...)
	}
	if v.fileLogger != nil {
		v.fileLogger.Log(ctx, level, fm, a...)
	}
}

// Debug, Info, Warn, Error 는 컨텍스트 없이 기록한다. 컨텍스트의 request_id 와 속성은 붙지 않는다.
// a 는 slog 와 같이 키-값 쌍(또는 slog.Attr)이다.
func (v *Logger) Debug(fm string, a ...any) { v.log(context.Background(), slog.LevelDebug, fm, a...) }
func (v *Logger) Info(fm string, a ...any)  { v.log(context.Background(), slog.LevelInfo, fm, a...) }
func (v *Logger) Warn(fm string, a ...any)  { v.log(context.Background(), slog.LevelWarn, fm, a...) }
func (v *Logger) Error(fm string, a ...any) { v.log(context.Background(), slog.LevelError, fm, a...) }

// DebugContext, InfoContext, WarnContext, ErrorContext 는 ctx 의 request_id 와 속성(ctxs.WithRequestID, ctxs.WithAttr)을
// 로그에 붙여 기록한다. 콘솔과 파일 로그에 같은 규칙이 적용된다.
func (v *Logger) DebugContext(ctx context.Context, fm string, a ...any) {
	v.log(ctx, slog.LevelDebug, fm, a...)
}
func (v *Logger) InfoContext(ctx context.Context, fm string, a ...any) {
	v.log(ctx, slog.LevelInfo, fm, a...)
}
func (v *Logger) WarnContext(ctx context.Context, fm string, a ...any) {
	v.log(ctx, slog.LevelWarn, fm, a...)
}
func (v *Logger) ErrorContext(ctx context.Context, fm string, a ...any) {
	v.log(ctx, slog.LevelError, fm, a...)
}

// LevelAPI 는 API 로그 전용 레벨이다. (INFO 바로 위)
// 콘솔에는 `[API ]` 로 표시되고, 파일(JSON)에는 level 필드가 기록되지 않는다.
const LevelAPI = slog.LevelInfo + 1

// api 는 LevelAPI 로 기록한다. 레벨은 고정이며 WithLevel/SetLevel 의 영향을 받지 않는다.
// (최소 레벨이 Error 여도 항상 기록된다. 콘솔 출력 여부는 WithConsoleFlag 를 따른다)
// 공개 진입점은 APILogger.Log 와 패키지 함수 API 이다.
func (v *Logger) api(fm string, a ...any) {
	if v.consoleFlag && v.consoleLogger != nil {
		emit(v.consoleLogger, LevelAPI, fm, a...)
	}
	if v.fileLogger != nil {
		emit(v.fileLogger, LevelAPI, fm, a...)
	}
}

// emit 은 핸들러의 최소 레벨 검사(Enabled)를 거치지 않고 지정한 레벨로 바로 기록한다.
func emit(l *slog.Logger, level slog.Level, msg string, args ...any) {
	r := slog.NewRecord(time.Now(), level, msg, 0)
	r.Add(args...)
	_ = l.Handler().Handle(context.Background(), r)
}

func Any(key string, val any) slog.Attr {
	return slog.Any(key, val)
}

func JSON(key string, val any) slog.Attr {
	return slog.Any(key, utils.String.JSON(val))
}

func JSONPretty(key string, val any) slog.Attr {
	return slog.Any(key, utils.String.JSONPretty(val))
}
