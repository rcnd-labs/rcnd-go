package logs

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/rcnd-labs/rcnd-go/utils"
)

type ConsoleLogHandler struct {
	mu              *sync.Mutex
	writer          io.Writer
	opts            slog.HandlerOptions
	attrs           []slog.Attr
	group           string
	timestampFlag   bool
	levelPrefixFlag bool
	maskCols        []string
	jsonFlag        bool                                         // true 이면 텍스트 대신 JSON 한 줄로 출력 (WithConsoleJSON)
	replaceAttr     func(groups []string, a slog.Attr) slog.Attr // JSON 출력의 필드 변환 (WithReplaceAttr)
	next            slog.Handler                                 // JSON 출력 핸들러. initJSON 이 만든다
}

func NewConsoleLogHandler(out io.Writer, opts *slog.HandlerOptions) *ConsoleLogHandler {
	if opts == nil {
		opts = &slog.HandlerOptions{}
	}

	return &ConsoleLogHandler{
		mu:              &sync.Mutex{},
		writer:          out,
		opts:            *opts,
		timestampFlag:   defaultConsoleTimestampFlag,
		levelPrefixFlag: defaultLevelPrefixFlag,
	}
}

func (h *ConsoleLogHandler) Enabled(_ context.Context, level slog.Level) bool {
	minLevel := slog.LevelInfo
	if h.opts.Level != nil {
		minLevel = h.opts.Level.Level()
	}
	return level >= minLevel
}

// initJSON 은 JSON 출력 모드일 때 출력 핸들러를 만든다. 출력 대상, 타임스탬프 표시, 필드 변환 옵션이
// 모두 정해진 뒤(NewLogger 의 옵션 적용 후)에 한 번 호출한다.
func (h *ConsoleLogHandler) initJSON() {
	if !h.jsonFlag {
		h.next = nil
		return
	}
	o := h.opts
	timestamp, user := h.timestampFlag, h.replaceAttr
	o.ReplaceAttr = func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 && a.Key == slog.TimeKey && !timestamp {
			return slog.Attr{}
		}
		if user != nil {
			return user(groups, a)
		}
		return a
	}
	h.next = slog.NewJSONHandler(h.writer, &o)
}

// handleJSON 은 레코드를 JSON 한 줄로 출력한다. 요청 ID, 컨텍스트 속성, 마스킹은 텍스트 출력과 같은 규칙이다.
func (h *ConsoleLogHandler) handleJSON(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	requestID, ctxAttrList := ctxAttrs(ctx)
	if requestID != "" {
		out.AddAttrs(slog.String("request_id", requestID))
	}
	for _, a := range ctxAttrList {
		out.AddAttrs(h.maskCol(a))
	}
	r.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(h.maskCol(a))
		return true
	})
	return h.next.Handle(ctx, out)
}

// maskCol 은 마스킹 대상(maskCols) 키의 값을 ***로 바꾼다.
func (h *ConsoleLogHandler) maskCol(a slog.Attr) slog.Attr {
	if len(h.maskCols) > 0 && utils.String.ContainInSlice(h.maskCols, maskKeyName(a.Key)) {
		return slog.String(a.Key, "***")
	}
	return a
}

func (h *ConsoleLogHandler) Handle(ctx context.Context, r slog.Record) error {
	if h.next != nil {
		return h.handleJSON(ctx, r)
	}
	// 컨텍스트의 request_id 와 속성 (컨텍스트 없는 호출은 비어 있어 이전과 같은 출력)
	requestID, ctxAttrList := ctxAttrs(ctx)

	h.mu.Lock()
	defer h.mu.Unlock()

	// 시간 및 레벨 포맷
	timeStr := r.Time.Format(time.DateTime)
	levelStr := r.Level.String()
	if r.Level == LevelAPI {
		levelStr = "API " // [API ] 로 고정
	}

	// 기본 텍스트 포맷 구성 [2026-09-07 15:04:06] [INFO] 메시지
	var sb strings.Builder
	if h.timestampFlag {
		fmt.Fprintf(&sb, "[%s] ", timeStr)
	}
	if h.levelPrefixFlag {
		fmt.Fprintf(&sb, "[%s] ", levelStr)
	}
	if requestID != "" {
		fmt.Fprintf(&sb, "[%s] ", requestID) // [ts] [LEVEL] [request_id] 메시지
	}
	fmt.Fprintf(&sb, "%s", r.Message)

	// 컨텍스트 속성을 먼저, 호출 시 넘긴 속성을 그 뒤에 출력한다. (파일 로그와 같은 순서)
	for _, a := range ctxAttrList {
		h.writeAttr(&sb, a)
	}
	// 기존 저장된 속성(Attrs) 및 Record 속성 순회 출력
	r.Attrs(func(a slog.Attr) bool {
		h.writeAttr(&sb, a)
		return true
	})

	for _, attr := range h.attrs {
		fmt.Fprintf(&sb, " %s=%v", attr.Key, attr.Value.Any())
	}

	_, err := fmt.Fprintln(h.writer, sb.String())
	return err
}

// writeAttr 는 속성 하나를 " key=value" 로 쓴다. 마스킹 대상 키는 값을 ***로 바꾼다. (호출 속성과 컨텍스트 속성에 같은 규칙)
func (h *ConsoleLogHandler) writeAttr(sb *strings.Builder, a slog.Attr) {
	if len(h.maskCols) > 0 && utils.String.ContainInSlice(h.maskCols, maskKeyName(a.Key)) {
		fmt.Fprintf(sb, " %s=%v", a.Key, "***")
		return
	}
	fmt.Fprintf(sb, " %s=%v", a.Key, a.Value.Any())
}

func (h *ConsoleLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	h2 := *h
	if h.next != nil {
		h2.next = h.next.WithAttrs(attrs)
		return &h2
	}
	h2.attrs = append(append([]slog.Attr(nil), h.attrs...), attrs...)
	return &h2
}

func (h *ConsoleLogHandler) WithGroup(name string) slog.Handler {
	h2 := *h
	if h.next != nil {
		h2.next = h.next.WithGroup(name)
		return &h2
	}
	h2.group = name
	return &h2
}
