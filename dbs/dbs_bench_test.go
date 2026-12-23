package dbs_test

import (
	"io"
	"log/slog"

	"context"
	"database/sql"
	"github.com/rcnd-labs/rcnd-go/logs"
	"testing"

	"github.com/rcnd-labs/rcnd-go/dbs"
)

// database/sql 직접 사용 대비 쿼리 처리 시간. 같은 쿼리를 sqlite 메모리 DB 에서 실행하므로
// 차이(ns/op)가 dbs 의 바인딩·매핑·로깅 비용이다. 로거는 지정하지 않는다. (기본 로거 없음)

type benchUser struct {
	ID    int64
	Name  string
	Email *string
	Age   int
	Score float64
}

func benchDB(b *testing.B, rows int) (*dbs.DB, *sql.DB) {
	b.Helper()
	raw := openTestDB(b)
	ctx := context.Background()
	if _, err := raw.ExecContext(ctx, "CREATE TABLE bu (id INTEGER PRIMARY KEY, name TEXT, email TEXT, age INTEGER, score REAL)"); err != nil {
		b.Fatal(err)
	}
	for range rows {
		if _, err := raw.ExecContext(ctx, "INSERT INTO bu (name, email, age, score) VALUES ('name', 'a@b.c', 30, 1.5)"); err != nil {
			b.Fatal(err)
		}
	}
	return dbs.New(raw), raw
}

func BenchmarkSelectOneRow_StdSQL(b *testing.B) {
	_, raw := benchDB(b, 1)
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		var u benchUser
		rows, err := raw.QueryContext(ctx, "SELECT id, name, email, age, score FROM bu WHERE id = ?", 1)
		if err != nil {
			b.Fatal(err)
		}
		for rows.Next() {
			if err := rows.Scan(&u.ID, &u.Name, &u.Email, &u.Age, &u.Score); err != nil {
				b.Fatal(err)
			}
		}
		if err := rows.Err(); err != nil {
			b.Fatal(err)
		}
		rows.Close()
	}
}

func BenchmarkSelectOneRow_Dbs(b *testing.B) {
	db, _ := benchDB(b, 1)
	ctx := context.Background()
	p := map[string]any{"id": 1}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := dbs.SelectOne[benchUser](ctx, db, "SELECT id, name, email, age, score FROM bu WHERE id = :id", p); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSelect100Rows_StdSQL(b *testing.B) {
	_, raw := benchDB(b, 100)
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		out := []benchUser{}
		rows, err := raw.QueryContext(ctx, "SELECT id, name, email, age, score FROM bu WHERE age > ?", 0)
		if err != nil {
			b.Fatal(err)
		}
		for rows.Next() {
			var u benchUser
			if err := rows.Scan(&u.ID, &u.Name, &u.Email, &u.Age, &u.Score); err != nil {
				b.Fatal(err)
			}
			out = append(out, u)
		}
		if err := rows.Err(); err != nil {
			b.Fatal(err)
		}
		rows.Close()
	}
}

func BenchmarkSelect100Rows_Dbs(b *testing.B) {
	db, _ := benchDB(b, 100)
	ctx := context.Background()
	p := map[string]any{"age": 0}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := dbs.Select[benchUser](ctx, db, "SELECT id, name, email, age, score FROM bu WHERE age > :age", p); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkUpdate_StdSQL(b *testing.B) {
	_, raw := benchDB(b, 1)
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := raw.ExecContext(ctx, "UPDATE bu SET age = ? WHERE id = ?", 31, 1); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkUpdate_Dbs(b *testing.B) {
	db, _ := benchDB(b, 1)
	ctx := context.Background()
	p := map[string]any{"age": 31, "id": 1}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := dbs.Update(ctx, db, "UPDATE bu SET age = :age WHERE id = :id", p); err != nil {
			b.Fatal(err)
		}
	}
}

// 운영과 같이 로거가 있고 Debug 가 꺼진 경우(쿼리 로그는 기록되지 않음)의 비용
func benchLoggedDB(b *testing.B) *dbs.DB {
	b.Helper()
	raw := openTestDB(b)
	if _, err := raw.ExecContext(context.Background(), "CREATE TABLE bu (id INTEGER PRIMARY KEY, name TEXT, email TEXT, age INTEGER, score REAL)"); err != nil {
		b.Fatal(err)
	}
	raw.ExecContext(context.Background(), "INSERT INTO bu (name, email, age, score) VALUES ('name', 'a@b.c', 30, 1.5)")
	lg := logs.NewLogger(io.Discard, logs.WithConsoleFlag(false), logs.WithLevel(slog.LevelInfo))
	return dbs.New(raw, dbs.WithLogger(lg))
}

func BenchmarkSelectOneRow_DbsLoggerDebugOff(b *testing.B) {
	db := benchLoggedDB(b)
	ctx := context.Background()
	p := map[string]any{"id": 1}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := dbs.SelectOne[benchUser](ctx, db, "SELECT id, name, email, age, score FROM bu WHERE id = :id", p); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkUpdate_DbsLoggerDebugOff(b *testing.B) {
	db := benchLoggedDB(b)
	ctx := context.Background()
	p := map[string]any{"age": 31, "id": 1}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := dbs.Update(ctx, db, "UPDATE bu SET age = :age WHERE id = :id", p); err != nil {
			b.Fatal(err)
		}
	}
}

// 준비한 쿼리 캐시를 켠 경우. BenchmarkSelectOneRow_Dbs 와 비교한다.
func BenchmarkSelectOneRow_DbsStmtCache(b *testing.B) {
	_, raw := benchDB(b, 1)
	db := dbs.New(raw, dbs.WithStmtCache(16))
	ctx := context.Background()
	p := map[string]any{"id": 1}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := dbs.SelectOne[benchUser](ctx, db, "SELECT id, name, email, age, score FROM bu WHERE id = :id", p); err != nil {
			b.Fatal(err)
		}
	}
}

type benchBlob struct {
	ID   int64
	Data []byte
}

// 큰 BLOB 을 읽는 비용(복사 횟수). 크기가 클수록 차이가 크다.
func BenchmarkSelectOneBlob4K_Dbs(b *testing.B) {
	raw := openTestDB(b)
	ctx := context.Background()
	if _, err := raw.ExecContext(ctx, "CREATE TABLE bb (id INTEGER PRIMARY KEY, data BLOB)"); err != nil {
		b.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, "INSERT INTO bb (id, data) VALUES (1, zeroblob(4096))"); err != nil {
		b.Fatal(err)
	}
	db := dbs.New(raw)
	p := map[string]any{"id": 1}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := dbs.SelectOne[benchBlob](ctx, db, "SELECT id, data FROM bb WHERE id = :id", p); err != nil {
			b.Fatal(err)
		}
	}
}
