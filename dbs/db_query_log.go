package dbs

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/rcnd-labs/rcnd-go/logs"
)

// 로거 선택 : WithLogger 로 지정한 로거가 있으면 그 로거, 없으면 logs.Default() (없으면 아무것도 하지 않는다)
func (d *DB) debug(ctx context.Context, msg string, a ...any) {
	if d.logger != nil {
		d.logger.DebugContext(ctx, msg, a...)
		return
	}
	logs.DebugContext(ctx, msg, a...)
}

func (d *DB) warn(ctx context.Context, msg string, a ...any) {
	if d.logger != nil {
		d.logger.WarnContext(ctx, msg, a...)
		return
	}
	logs.WarnContext(ctx, msg, a...)
}

func (d *DB) errorLog(ctx context.Context, msg string, a ...any) {
	if d.logger != nil {
		d.logger.ErrorContext(ctx, msg, a...)
		return
	}
	logs.ErrorContext(ctx, msg, a...)
}

// queryInfo : 쿼리 로그 한 줄에 필요한 정보
type queryInfo struct {
	op      string
	sql     string
	params  any
	elapsed time.Duration
	rows    int64
	inTx    bool
	err     error
}

// enabled : 지정한 레벨이 기록되는지. (속성을 만들기 전에 확인하여 꺼진 레벨의 비용을 없앤다)
func (d *DB) enabled(level slog.Level) bool {
	if d.logger != nil {
		return d.logger.Enabled(level)
	}
	return logs.Enabled(level)
}

// logQuery : 쿼리당 한 줄을 기록한다. 오류는 Error, 기준 시간 초과는 Warn(점검 대상), 나머지는 Debug 이다.
func (d *DB) logQuery(ctx context.Context, q queryInfo) {
	level, msg := slog.LevelDebug, "db query"
	switch {
	case q.err != nil:
		level, msg = slog.LevelError, "db query failed"
	case d.slow > 0 && q.elapsed >= d.slow:
		level, msg = slog.LevelWarn, "slow query suspected"
	}
	if level == slog.LevelDebug && d.quietOK {
		return
	}
	if !d.enabled(level) {
		return
	}

	attrs := make([]any, 0, 8)
	attrs = append(attrs, slog.String("op", q.op))
	if name := queryName(q.sql); name != "" {
		attrs = append(attrs, slog.String("query", name))
	}
	attrs = append(attrs,
		slog.String("sql", collapseSpaces(q.sql)),
		slog.Int64("elapsed_ms", q.elapsed.Milliseconds()),
		slog.Int64("rows", q.rows),
		slog.Bool("in_tx", q.inTx),
	)
	if d.logParams {
		attrs = append(attrs, paramAttrs(q.params)...)
	}

	switch level {
	case slog.LevelError:
		d.errorLog(ctx, msg, append(attrs, slog.String("err", q.err.Error()))...)
	case slog.LevelWarn:
		d.warn(ctx, msg, attrs...)
	default:
		d.debug(ctx, msg, attrs...)
	}
}

// paramAttrs : 파라미터를 param.<name> 속성으로 만든다. (키 이름 기준의 마스킹은 logs 가 적용한다)
func paramAttrs(params any) []any {
	src, err := newParamSource(params)
	if err != nil {
		return nil
	}
	var out []any
	switch {
	case src.m != nil:
		keys := make([]string, 0, len(src.m))
		for k := range src.m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			out = append(out, slog.Any("param."+k, src.m[k]))
		}
	case src.pl != nil:
		names := make([]string, 0, len(src.pl.byName))
		for k := range src.pl.byName {
			names = append(names, k)
		}
		slices.Sort(names)
		for _, k := range names {
			fv, err := src.sv.FieldByIndexErr(src.pl.byName[k].index)
			if err != nil {
				continue
			}
			out = append(out, slog.Any("param."+k, fv.Interface()))
		}
	}
	return out
}

// queryName : SQL 안에서 처음 나오는 /* ... */ 블록 주석의 내용(앞뒤 공백 제거). 없으면 빈 문자열
func queryName(sqlText string) string {
	_, rest, ok := strings.Cut(sqlText, "/*")
	if !ok {
		return ""
	}
	name, _, ok := strings.Cut(rest, "*/")
	if !ok {
		return ""
	}
	return strings.TrimSpace(name)
}

// collapseSpaces : 연속 공백을 하나로 줄인다. (로그 한 줄에 맞추기 위함)
func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
