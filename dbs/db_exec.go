package dbs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Row : 컬럼 이름을 키로 하는 결과 행. Select[dbs.Row], SelectOne[dbs.Row] 로 받는다.
type Row = map[string]any

// ExecResult : Exec 의 결과
type ExecResult struct {
	RowsAffected int64
	LastInsertID int64 // 드라이버가 지원하지 않으면 0
}

// executor : *sql.DB 와 *sql.Tx 가 모두 만족하는 실행 대상
type executor interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// executorFor : 실행 대상과 트랜잭션 여부. 컨텍스트에 이 DB 의 진행 중인 트랜잭션이 있으면 그것을 쓴다.
// 준비한 쿼리 캐시를 켰고 op 가 한 문장 작업이면 캐시를 거치는 실행 대상을 돌려준다.
func (d *DB) executorFor(ctx context.Context, op string) (executor, bool) {
	st := d.activeTx(ctx)

	var base executor = d.sql
	var tx *sql.Tx
	if st != nil {
		base, tx = st.tx, st.tx
	}

	if d.stmts != nil && stmtOps[op] {
		return &stmtExecutor{base: base, db: d.sql, tx: tx, cache: d.stmts}, st != nil
	}
	return base, st != nil
}

// run : 모든 쿼리 실행 함수가 거치는 단일 경로. 바인딩, 실행 대상 선택, 시간 측정, 로깅을 한 번만 하고
// 함수별 차이는 handle(결과 처리)뿐이다. handle 은 조회 건수 또는 영향받은 행 수를 반환한다.
func run(ctx context.Context, d *DB, op, sqlText string, params any,
	handle func(ctx context.Context, ex executor, query string, args []any) (int64, error)) error {

	if ctx == nil {
		ctx = context.Background()
	}
	ex, inTx := d.executorFor(ctx, op)

	start := time.Now()
	var rows int64
	query, args, err := d.bindQuery(sqlText, params)
	if err == nil {
		rows, err = handle(ctx, ex, query, args)
	}

	// 결과 없음은 쿼리 실패가 아니므로 오류 로그로 남기지 않는다.
	logErr := err
	if errors.Is(err, ErrNotFound) {
		logErr = nil
	}
	d.logQuery(ctx, queryInfo{op: op, sql: sqlText, params: params, elapsed: time.Since(start), rows: rows, inTx: inTx, err: logErr})
	return err
}

// queryFail : 드라이버 오류를 함께 감싸 errors.Is(ErrQueryFail), errors.As(드라이버 오류) 가 모두 가능하게 한다.
func queryFail(err error) error {
	return fmt.Errorf("%w: %w", ErrQueryFail, err)
}

// Select : 여러 건을 조회한다. 0건이면 빈 슬라이스(nil 이 아님)를 반환한다.
// T 는 struct(db 태그 또는 소문자 필드 이름으로 매핑), dbs.Row, 또는 단일 컬럼 결과의 값 타입이다.
func Select[T any](ctx context.Context, db *DB, sql string, params any) ([]T, error) {
	out := []T{}
	err := run(ctx, db, "select", sql, params, func(ctx context.Context, ex executor, q string, args []any) (int64, error) {
		rows, err := ex.QueryContext(ctx, q, args...)
		if err != nil {
			return 0, queryFail(err)
		}
		defer rows.Close()

		sc, err := newRowScanner[T](rows, db.ignoreUnmapped)
		if err != nil {
			return 0, wrapScanErr(err)
		}
		for rows.Next() {
			v, err := sc.scan()
			if err != nil {
				return int64(len(out)), queryFail(err)
			}
			out = append(out, v)
		}
		if err := rows.Err(); err != nil {
			return int64(len(out)), queryFail(err)
		}
		return int64(len(out)), nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SelectOne : 정확히 한 건을 조회한다. 0건이면 ErrNotFound, 2건 이상이면 ErrTooManyRows 를 반환한다.
// (조건 누락으로 엉뚱한 행을 조용히 쓰는 것을 막기 위함. 첫 행만 필요하면 SQL 에 LIMIT 1 을 쓴다)
func SelectOne[T any](ctx context.Context, db *DB, sql string, params any) (T, error) {
	var out T
	err := run(ctx, db, "select_one", sql, params, func(ctx context.Context, ex executor, q string, args []any) (int64, error) {
		rows, err := ex.QueryContext(ctx, q, args...)
		if err != nil {
			return 0, queryFail(err)
		}
		defer rows.Close()

		sc, err := newRowScanner[T](rows, db.ignoreUnmapped)
		if err != nil {
			return 0, wrapScanErr(err)
		}
		if !rows.Next() {
			if err := rows.Err(); err != nil {
				return 0, queryFail(err)
			}
			return 0, ErrNotFound
		}
		v, err := sc.scan()
		if err != nil {
			return 0, queryFail(err)
		}
		if rows.Next() {
			return 2, ErrTooManyRows
		}
		if err := rows.Err(); err != nil {
			return 1, queryFail(err)
		}
		out = v
		return 1, nil
	})
	if err != nil {
		var zero T
		return zero, err
	}
	return out, nil
}

// wrapScanErr : 매핑 설정 오류(ErrUnmappedColumn 등)는 그대로, 그 밖은 ErrQueryFail 로 감싼다.
func wrapScanErr(err error) error {
	if errors.Is(err, ErrUnmappedColumn) {
		return err
	}
	return queryFail(err)
}

// Exec : 문장을 실행하고 영향받은 행 수와 생성된 키를 반환한다. DDL 등 결과를 모두 필요로 할 때 쓴다.
func Exec(ctx context.Context, db *DB, sql string, params any) (ExecResult, error) {
	return exec(ctx, db, "exec", sql, params)
}

// Insert : 삽입하고 생성된 키(LastInsertId)를 반환한다. 드라이버가 지원하지 않으면 0 이며 오류가 아니다.
// (PostgreSQL 은 RETURNING 을 SelectOne 으로 조회한다)
func Insert(ctx context.Context, db *DB, sql string, params any) (lastInsertID int64, err error) {
	r, err := exec(ctx, db, "insert", sql, params)
	return r.LastInsertID, err
}

// Update : 갱신하고 영향받은 행 수를 반환한다.
func Update(ctx context.Context, db *DB, sql string, params any) (affected int64, err error) {
	r, err := exec(ctx, db, "update", sql, params)
	return r.RowsAffected, err
}

// Delete : 삭제하고 영향받은 행 수를 반환한다.
func Delete(ctx context.Context, db *DB, sql string, params any) (affected int64, err error) {
	r, err := exec(ctx, db, "delete", sql, params)
	return r.RowsAffected, err
}

func exec(ctx context.Context, db *DB, op, sqlText string, params any) (ExecResult, error) {
	var out ExecResult
	err := run(ctx, db, op, sqlText, params, func(ctx context.Context, ex executor, q string, args []any) (int64, error) {
		res, err := ex.ExecContext(ctx, q, args...)
		if err != nil {
			return 0, queryFail(err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return 0, queryFail(err)
		}
		out.RowsAffected = affected
		if id, err := res.LastInsertId(); err == nil { // 지원하지 않는 드라이버는 0
			out.LastInsertID = id
		}
		return affected, nil
	})
	return out, err
}
