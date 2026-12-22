package dbs_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/rcnd-labs/rcnd-go/ctxs"
	"github.com/rcnd-labs/rcnd-go/dbs"
	"github.com/rcnd-labs/rcnd-go/logs"
)

type user struct {
	ID      int64
	Name    string
	Email   *string
	Age     int
	Active  bool
	Score   float64
	Created time.Time
	Photo   []byte
	Memo    sql.NullString
}

const userDDL = `CREATE TABLE users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	email TEXT,
	age INTEGER,
	active INTEGER NOT NULL DEFAULT 1,
	score REAL,
	created TIMESTAMP,
	photo BLOB,
	memo TEXT
)`

// newTestDB : 로그를 버퍼에 남기는 dbs.DB 와 users 테이블을 만든다.
func newTestDB(t *testing.T, opts ...dbs.DBOption) (*dbs.DB, *bytes.Buffer) {
	t.Helper()
	buf := &bytes.Buffer{}
	lg := logs.NewLogger(buf, logs.WithConsoleFlag(false), logs.WithLevel(slog.LevelDebug))
	db := dbs.New(openTestDB(t), append([]dbs.DBOption{dbs.WithLogger(lg)}, opts...)...)
	if _, err := dbs.Exec(context.Background(), db, userDDL, nil); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	return db, buf
}

func seed(t *testing.T, db *dbs.DB) {
	t.Helper()
	ctx := context.Background()
	for _, u := range []map[string]any{
		{"name": "kim", "email": "kim@example.com", "age": 30, "active": true, "score": 1.5, "created": time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), "photo": []byte{1, 2, 3}, "memo": "hi"},
		{"name": "lee", "email": nil, "age": nil, "active": false, "score": nil, "created": nil, "photo": nil, "memo": nil},
		{"name": "park", "email": "park@example.com", "age": 41, "active": true, "score": 2.5, "created": nil, "photo": nil, "memo": nil},
	} {
		if _, err := dbs.Insert(ctx, db, `INSERT INTO users (name, email, age, active, score, created, photo, memo)
			VALUES (:name, :email, :age, :active, :score, :created, :photo, :memo)`, u); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInsertReturnsLastInsertID(t *testing.T) {
	db, _ := newTestDB(t)
	id, err := dbs.Insert(context.Background(), db, "INSERT INTO users (name) VALUES (:n)", map[string]any{"n": "a"})
	if err != nil || id != 1 {
		t.Fatalf("id = %d, err = %v", id, err)
	}
	id, _ = dbs.Insert(context.Background(), db, "INSERT INTO users (name) VALUES (:n)", map[string]any{"n": "b"})
	if id != 2 {
		t.Fatalf("id = %d", id)
	}
}

func TestSelectMapsStructAndNull(t *testing.T) {
	db, _ := newTestDB(t)
	seed(t, db)

	users, err := dbs.Select[user](context.Background(), db, "SELECT * FROM users ORDER BY id", nil)
	if err != nil || len(users) != 3 {
		t.Fatalf("users = %v, err = %v", users, err)
	}

	k := users[0]
	if k.ID != 1 || k.Name != "kim" || k.Email == nil || *k.Email != "kim@example.com" || k.Age != 30 || !k.Active ||
		k.Score != 1.5 || !k.Created.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) ||
		!bytes.Equal(k.Photo, []byte{1, 2, 3}) || k.Memo != (sql.NullString{String: "hi", Valid: true}) {
		t.Fatalf("kim = %+v", k)
	}

	// NULL : 값 타입은 제로 값, 포인터는 nil, sql.Null* 은 그 타입의 규칙
	l := users[1]
	if l.Email != nil || l.Age != 0 || l.Active || l.Score != 0 || !l.Created.IsZero() || l.Photo != nil || l.Memo.Valid {
		t.Fatalf("lee = %+v", l)
	}
}

func TestSelectEmptyIsNotNil(t *testing.T) {
	db, _ := newTestDB(t)
	got, err := dbs.Select[user](context.Background(), db, "SELECT * FROM users", nil)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("got = %#v, err = %v", got, err)
	}
}

func TestSelectTagsEmbeddedAndCaseInsensitive(t *testing.T) {
	type audit struct {
		Memo string `db:"MEMO"` // 대소문자 구분 없음
	}
	type row struct {
		audit
		Who  string `db:"name"`
		Skip string `db:"-"`
		Age  int
	}
	db, _ := newTestDB(t)
	seed(t, db)
	got, err := dbs.Select[row](context.Background(), db, "SELECT name, age, memo FROM users WHERE id = :id", map[string]any{"id": 1})
	if err != nil || len(got) != 1 || got[0].Who != "kim" || got[0].Age != 30 || got[0].Memo != "hi" || got[0].Skip != "" {
		t.Fatalf("got = %+v, err = %v", got, err)
	}
}

func TestSelectRowAndSingleValue(t *testing.T) {
	db, _ := newTestDB(t)
	seed(t, db)
	ctx := context.Background()

	rows, err := dbs.Select[dbs.Row](ctx, db, "SELECT id, name, photo FROM users WHERE id = 1", nil)
	if err != nil || len(rows) != 1 || rows[0]["name"] != "kim" || rows[0]["id"] != int64(1) {
		t.Fatalf("rows = %v, err = %v", rows, err)
	}
	if _, isBytes := rows[0]["photo"].([]byte); isBytes {
		t.Fatalf("[]byte must become string: %#v", rows[0]["photo"])
	}

	n, err := dbs.SelectOne[int64](ctx, db, "SELECT COUNT(*) FROM users", nil)
	if err != nil || n != 3 {
		t.Fatalf("count = %d, err = %v", n, err)
	}
	names, err := dbs.Select[string](ctx, db, "SELECT name FROM users ORDER BY id", nil)
	if err != nil || strings.Join(names, ",") != "kim,lee,park" {
		t.Fatalf("names = %v, err = %v", names, err)
	}
	ptr, err := dbs.SelectOne[*string](ctx, db, "SELECT email FROM users WHERE id = 2", nil)
	if err != nil || ptr != nil {
		t.Fatalf("ptr = %v, err = %v", ptr, err)
	}
	if _, err := dbs.Select[int64](ctx, db, "SELECT id, age FROM users", nil); err == nil {
		t.Fatal("two columns into a single value must fail")
	}
}

func TestSelectOneCounts(t *testing.T) {
	db, buf := newTestDB(t)
	seed(t, db)
	ctx := context.Background()

	u, err := dbs.SelectOne[user](ctx, db, "SELECT * FROM users WHERE id = :id", map[string]any{"id": 3})
	if err != nil || u.Name != "park" {
		t.Fatalf("u = %+v, err = %v", u, err)
	}

	buf.Reset()
	_, err = dbs.SelectOne[user](ctx, db, "SELECT * FROM users WHERE id = :id", map[string]any{"id": 99})
	if !errors.Is(err, dbs.ErrNotFound) || !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(buf.String(), "db query failed") {
		t.Fatalf("not found is not a failure: %s", buf.String())
	}

	_, err = dbs.SelectOne[user](ctx, db, "SELECT * FROM users", nil)
	if !errors.Is(err, dbs.ErrTooManyRows) {
		t.Fatalf("err = %v", err)
	}
}

func TestUnmappedColumn(t *testing.T) {
	type small struct{ Name string }
	db, _ := newTestDB(t)
	seed(t, db)
	ctx := context.Background()

	_, err := dbs.Select[small](ctx, db, "SELECT name, age FROM users", nil)
	if !errors.Is(err, dbs.ErrUnmappedColumn) || !strings.Contains(err.Error(), "age") {
		t.Fatalf("err = %v", err)
	}

	// 같은 테스트 안에서는 같은 메모리 DB 를 쓰므로 옵션만 바꾼 DB 를 같은 연결 위에 만든다.
	ignoring := dbs.New(openTestDB(t), dbs.WithIgnoreUnmapped(true))
	got, err := dbs.Select[small](ctx, ignoring, "SELECT name, age FROM users WHERE id = 1", nil)
	if err != nil || len(got) != 1 || got[0].Name != "kim" {
		t.Fatalf("got = %v, err = %v", got, err)
	}
}

func TestScanConversionErrorsAreReported(t *testing.T) {
	type bad struct {
		Name bool // TEXT 'kim' → bool 불가
	}
	db, _ := newTestDB(t)
	seed(t, db)
	_, err := dbs.Select[bad](context.Background(), db, "SELECT name FROM users", nil)
	if !errors.Is(err, dbs.ErrQueryFail) || !strings.Contains(err.Error(), "name") {
		t.Fatalf("err = %v", err)
	}

	type overflow struct{ Age int8 }
	_, err = dbs.Select[overflow](context.Background(), db, "SELECT age FROM users WHERE id = 3", nil) // 41 은 담기지만
	if err != nil {
		t.Fatal(err)
	}
	dbs.Update(context.Background(), db, "UPDATE users SET age = 1000 WHERE id = 3", nil)
	if _, err = dbs.Select[overflow](context.Background(), db, "SELECT age FROM users WHERE id = 3", nil); !errors.Is(err, dbs.ErrQueryFail) {
		t.Fatalf("overflow err = %v", err)
	}
}

func TestScanTypeConversions(t *testing.T) {
	type conv struct {
		I   int8
		U   uint16
		F   float32
		B   bool
		S   string
		T   time.Time
		Any any
		P   *int
	}
	db, _ := newTestDB(t)
	got, err := dbs.SelectOne[conv](context.Background(), db,
		"SELECT 5 AS i, 7 AS u, 1.5 AS f, 1 AS b, 12 AS s, '2026-03-04 05:06:07' AS t, 'x' AS any, NULL AS p", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.I != 5 || got.U != 7 || got.F != 1.5 || !got.B || got.S != "12" ||
		!got.T.Equal(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)) || got.Any != "x" || got.P != nil {
		t.Fatalf("got = %+v", got)
	}
}

func TestUpdateDeleteAffected(t *testing.T) {
	db, _ := newTestDB(t)
	seed(t, db)
	ctx := context.Background()

	n, err := dbs.Update(ctx, db, "UPDATE users SET age = :age WHERE active = :a", map[string]any{"age": 50, "a": true})
	if err != nil || n != 2 {
		t.Fatalf("update = %d, err = %v", n, err)
	}
	n, err = dbs.Delete(ctx, db, "DELETE FROM users WHERE id IN (:ids)", map[string]any{"ids": []int64{1, 2}})
	if err != nil || n != 2 {
		t.Fatalf("delete = %d, err = %v", n, err)
	}
	left, _ := dbs.SelectOne[int64](ctx, db, "SELECT COUNT(*) FROM users", nil)
	if left != 1 {
		t.Fatalf("left = %d", left)
	}
}

func TestStructParams(t *testing.T) {
	type in struct {
		Name string `db:"name"`
		Age  int
	}
	db, _ := newTestDB(t)
	ctx := context.Background()
	id, err := dbs.Insert(ctx, db, "INSERT INTO users (name, age) VALUES (:name, :age)", in{Name: "kim", Age: 3})
	if err != nil || id != 1 {
		t.Fatalf("id = %d, err = %v", id, err)
	}
	id, err = dbs.Insert(ctx, db, "INSERT INTO users (name, age) VALUES (:name, :age)", &in{Name: "lee", Age: 4})
	if err != nil || id != 2 {
		t.Fatalf("id = %d, err = %v", id, err)
	}
}

func TestBindErrorsComeFromPublicAPI(t *testing.T) {
	db, buf := newTestDB(t)
	ctx := context.Background()
	if _, err := dbs.Select[user](ctx, db, "SELECT * FROM users WHERE id = :id", nil); !errors.Is(err, dbs.ErrMissingParam) {
		t.Fatalf("err = %v", err)
	}
	if _, err := dbs.Select[user](ctx, db, "SELECT * FROM users WHERE id IN :ids", map[string]any{"ids": []int{}}); !errors.Is(err, dbs.ErrEmptyInList) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(buf.String(), "db query failed") {
		t.Fatalf("bind failure must be logged: %s", buf.String())
	}
}

func TestQueryFailWrapsDriverError(t *testing.T) {
	db, _ := newTestDB(t)
	ctx := context.Background()
	_, err := dbs.Select[user](ctx, db, "SELECT * FROM nope", nil)
	if !errors.Is(err, dbs.ErrQueryFail) || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("err = %v", err)
	}
	// 드라이버 오류는 errors.As 로 꺼낼 수 있다 (제약 위반)
	dbs.Insert(ctx, db, "INSERT INTO users (name) VALUES ('a')", nil)
	_, err = dbs.Insert(ctx, db, "INSERT INTO users (id, name) VALUES (1, 'b')", nil)
	if !errors.Is(err, dbs.ErrQueryFail) {
		t.Fatalf("err = %v", err)
	}
	var unwrap interface{ Unwrap() []error }
	if !errors.As(err, &unwrap) || len(unwrap.Unwrap()) != 2 {
		t.Fatalf("err must wrap both sentinel and driver error: %#v", err)
	}
}

func TestContextCancel(t *testing.T) {
	db, _ := newTestDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := dbs.Select[user](ctx, db, "SELECT * FROM users", nil)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, dbs.ErrQueryFail) {
		t.Fatalf("err = %v", err)
	}
}

// ---------------------------------------------------------------------------
// 쿼리 로그
// ---------------------------------------------------------------------------

func lastLog(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &m); err != nil {
		t.Fatalf("log = %q: %v", buf.String(), err)
	}
	return m
}

func TestQueryLogLine(t *testing.T) {
	db, buf := newTestDB(t)
	seed(t, db)
	buf.Reset()

	ctx := ctxs.WithRequestID(context.Background(), "req-7")
	ctx = ctxs.WithAttr(ctx, "module", "sync")
	_, err := dbs.Select[user](ctx, db, "/* user.list */ SELECT *\n   FROM users\n WHERE id > :id", map[string]any{"id": 0})
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(buf.String(), "\n"); n != 1 {
		t.Fatalf("one line per query, got %d:\n%s", n, buf.String())
	}
	m := lastLog(t, buf)
	if m["level"] != "DEBUG" || m["msg"] != "db query" || m["request_id"] != "req-7" || m["module"] != "sync" ||
		m["op"] != "select" || m["query"] != "user.list" || m["rows"] != float64(3) || m["in_tx"] != false ||
		m["sql"] != "/* user.list */ SELECT * FROM users WHERE id > :id" {
		t.Fatalf("log = %v", m)
	}
	if _, has := m["param.id"]; has {
		t.Fatalf("params are hidden by default: %v", m)
	}
	if _, has := m["elapsed_ms"]; !has {
		t.Fatalf("log = %v", m)
	}
}

func TestQueryLogOpsAndNoQueryName(t *testing.T) {
	db, buf := newTestDB(t)
	ctx := context.Background()
	for op, call := range map[string]func(){
		"insert":     func() { dbs.Insert(ctx, db, "INSERT INTO users (name) VALUES ('a')", nil) },
		"update":     func() { dbs.Update(ctx, db, "UPDATE users SET age = 1", nil) },
		"delete":     func() { dbs.Delete(ctx, db, "DELETE FROM users", nil) },
		"exec":       func() { dbs.Exec(ctx, db, "UPDATE users SET age = 1", nil) },
		"select_one": func() { dbs.SelectOne[int64](ctx, db, "SELECT 1", nil) },
	} {
		buf.Reset()
		call()
		m := lastLog(t, buf)
		if m["op"] != op {
			t.Errorf("op = %v, want %s", m["op"], op)
		}
		if _, has := m["query"]; has {
			t.Errorf("no query name expected: %v", m)
		}
	}
}

func TestQueryLogFailureAndSlow(t *testing.T) {
	db, buf := newTestDB(t, dbs.WithSlowQuery(time.Nanosecond))
	ctx := context.Background()

	dbs.Select[int64](ctx, db, "SELECT 1", nil)
	if m := lastLog(t, buf); m["level"] != "WARN" || m["msg"] != "slow query suspected" {
		t.Fatalf("log = %v", m)
	}

	buf.Reset()
	dbs.Select[user](ctx, db, "SELECT * FROM nope", nil)
	if m := lastLog(t, buf); m["level"] != "ERROR" || m["msg"] != "db query failed" || m["err"] == nil || !strings.Contains(m["err"].(string), "nope") {
		t.Fatalf("log = %v", m)
	}
}

func TestQueryLogNotSlowBelowThreshold(t *testing.T) {
	db, buf := newTestDB(t, dbs.WithSlowQuery(time.Hour))
	dbs.Select[int64](context.Background(), db, "SELECT 1", nil)
	if m := lastLog(t, buf); m["level"] != "DEBUG" {
		t.Fatalf("log = %v", m)
	}
}

func TestQueryLogParams(t *testing.T) {
	db, buf := newTestDB(t, dbs.WithLogParams(true))
	ctx := context.Background()
	dbs.Select[user](ctx, db, "SELECT * FROM users WHERE name = :name AND email = :email AND id > :password", map[string]any{"name": "kim", "email": "kim@example.com", "password": "s3cret"})
	m := lastLog(t, buf)
	if m["param.name"] != "kim" || m["param.email"] != "k***@example.com" || m["param.password"] != "***" {
		t.Fatalf("params must be logged with masking: %v", m)
	}
	if strings.Contains(buf.String(), "s3cret") {
		t.Fatalf("secret leaked: %s", buf.String())
	}
}

func TestQueryLogWithoutContextValues(t *testing.T) {
	db, buf := newTestDB(t)
	dbs.Select[int64](context.Background(), db, "SELECT 1", nil)
	if m := lastLog(t, buf); m["request_id"] != nil {
		t.Fatalf("log = %v", m)
	}
}

func TestQueryLogUsesDefaultLogger(t *testing.T) {
	buf := &bytes.Buffer{}
	logs.SetDefault(logs.NewLogger(buf, logs.WithConsoleFlag(false), logs.WithLevel(slog.LevelDebug)))
	t.Cleanup(func() { logs.SetDefault(nil) })

	db := dbs.New(openTestDB(t)) // WithLogger 없음
	dbs.Select[int64](context.Background(), db, "SELECT 1", nil)
	if m := lastLog(t, buf); m["msg"] != "db query" {
		t.Fatalf("log = %v", m)
	}

	// 기본 로거도 없으면 아무것도 하지 않는다
	logs.SetDefault(nil)
	if _, err := dbs.Select[int64](context.Background(), db, "SELECT 1", nil); err != nil {
		t.Fatal(err)
	}
}

func TestLogStats(t *testing.T) {
	db, buf := newTestDB(t)
	db.LogStats(context.Background())
	if m := lastLog(t, buf); m["msg"] != "db pool stats" || m["level"] != "DEBUG" {
		t.Fatalf("log = %v", m)
	}
	if db.Stats().OpenConnections < 0 {
		t.Fatal("stats")
	}
}

// ---------------------------------------------------------------------------
// CheckTables, Open
// ---------------------------------------------------------------------------

func TestCheckTables(t *testing.T) {
	db, _ := newTestDB(t)
	ctx := context.Background()

	if err := db.CheckTables(ctx, "users"); err != nil {
		t.Fatal(err)
	}
	if err := db.CheckTables(ctx); err != nil {
		t.Fatal("no names is ok:", err)
	}

	err := db.CheckTables(ctx, "users", "orders", "items")
	if !errors.Is(err, dbs.ErrTableUnavailable) || !strings.Contains(err.Error(), "orders") || !strings.Contains(err.Error(), "items") || strings.Contains(err.Error(), "users:") {
		t.Fatalf("err = %v", err)
	}

	for _, bad := range []string{"users; DROP TABLE users", "1users", "a.b.c", "", "us ers", "users--"} {
		if err := db.CheckTables(ctx, "users", bad); !errors.Is(err, dbs.ErrInvalidIdentifier) {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
	if n, _ := dbs.SelectOne[int64](ctx, db, "SELECT COUNT(*) FROM users", nil); n != 0 {
		t.Fatal("users must be untouched")
	}
}

func TestPingAndClose(t *testing.T) {
	db, _ := newTestDB(t)
	if err := db.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := db.Ping(context.Background()); err == nil {
		t.Fatal("ping after close must fail")
	}
}

func TestOpenWithLoadedConfig(t *testing.T) {
	cfg, err := dbs.LoadConfig(map[string]any{
		"type": "sqlite", "name": "file:openTest?mode=memory&cache=shared",
		"max_open_conns": 3, "slow_query": "1h", "log_params": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	db, err := dbs.Open(cfg)
	if err != nil {
		t.Fatal(err) // sqlite 드라이버가 등록되어 있어야 한다 (testdb_test.go 가 import)
	}
	defer db.Close()

	if err := db.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := db.Stats().MaxOpenConnections; got != 3 {
		t.Fatalf("max open = %d", got)
	}
	if n, err := dbs.SelectOne[int64](context.Background(), db, "SELECT :v", map[string]any{"v": 7}); err != nil || n != 7 {
		t.Fatalf("n = %d, err = %v", n, err)
	}
}

func TestOpenOptionsOverrideConfig(t *testing.T) {
	cfg := dbs.Config{Type: "sqlite", Name: "file:openOverride?mode=memory&cache=shared", MaxOpenConns: 3}
	db, err := dbs.Open(cfg, dbs.WithPool(7, 2, time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := db.Stats().MaxOpenConnections; got != 7 {
		t.Fatalf("max open = %d, want 7", got)
	}
}

func TestOpenDollarPlaceholderOverride(t *testing.T) {
	// sqlite 는 $1 도 받는다. WithPlaceholder 가 type 의 형식보다 우선한다.
	cfg := dbs.Config{Type: "sqlite", Name: "file:openDollar?mode=memory&cache=shared"}
	db, err := dbs.Open(cfg, dbs.WithPlaceholder(dbs.Dollar))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if n, err := dbs.SelectOne[int64](context.Background(), db, "SELECT :a + :b + :a", map[string]any{"a": 1, "b": 10}); err != nil || n != 12 {
		t.Fatalf("n = %d, err = %v", n, err)
	}
}

func TestOpenErrorsHideSecrets(t *testing.T) {
	cases := []dbs.Config{
		{},
		{Type: "mysql", Host: "h", Name: "d", Password: "s3cret"},                 // mysql 드라이버 없음
		{Type: "sqlite", Driver: "no-such-driver", Name: "x", Password: "s3cret"}, // 등록되지 않은 드라이버
		{Type: "postgres", Driver: "no-such-driver", DSN: "postgres://u:s3cret@h/d"},
	}
	for i, c := range cases {
		_, err := dbs.Open(c)
		if !errors.Is(err, dbs.ErrInvalidConfig) {
			t.Fatalf("case %d: err = %v", i, err)
		}
		if strings.Contains(err.Error(), "s3cret") {
			t.Fatalf("case %d: secret leaked: %v", i, err)
		}
	}
}

func TestSelectIsRaceFree(t *testing.T) {
	db, _ := newTestDB(t)
	seed(t, db)
	done := make(chan error, 8)
	for range 8 {
		go func() {
			for range 50 {
				if _, err := dbs.Select[user](context.Background(), db, "SELECT * FROM users WHERE id > :id", map[string]any{"id": 0}); err != nil {
					done <- err
					return
				}
			}
			done <- nil
		}()
	}
	for range 8 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}
