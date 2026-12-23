package dbs_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rcnd-labs/rcnd-go/dbs"
	"github.com/rcnd-labs/rcnd-go/logs"
)

type kv struct {
	K string
	V int64
	B []byte
}

// newCacheDB : 준비한 쿼리 캐시를 켠 DB. maxOpen 이 1 이면 트랜잭션이 유일한 연결을 쥔다.
func newCacheDB(t *testing.T, capacity, maxOpen int, opts ...dbs.DBOption) *dbs.DB {
	t.Helper()
	raw := openTestDB(t)
	raw.SetMaxOpenConns(maxOpen)
	db := dbs.New(raw, append([]dbs.DBOption{dbs.WithStmtCache(capacity)}, opts...)...)
	ctx := context.Background()
	if _, err := dbs.Exec(ctx, db, "CREATE TABLE kv (k TEXT PRIMARY KEY, v INTEGER, b BLOB)", nil); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestStmtCacheCRUD(t *testing.T) {
	db := newCacheDB(t, 8, 1)
	ctx := context.Background()

	// 같은 SQL 을 되풀이해서 실행한다. 두 번째부터는 보관한 쿼리를 쓴다.
	for i := range 5 {
		if _, err := dbs.Insert(ctx, db, "INSERT INTO kv (k, v) VALUES (:k, :v)", dbs.P{"k": fmt.Sprint("k", i), "v": i}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 5 {
		got, err := dbs.SelectOne[kv](ctx, db, "SELECT k, v, b FROM kv WHERE k = :k", dbs.P{"k": fmt.Sprint("k", i)})
		if err != nil || got.V != int64(i) {
			t.Fatalf("i=%d got=%+v err=%v", i, got, err)
		}
	}
	if n, err := dbs.Update(ctx, db, "UPDATE kv SET v = v + 1 WHERE v >= :min", dbs.P{"min": 3}); err != nil || n != 2 {
		t.Fatalf("update n=%d err=%v", n, err)
	}
	if n, err := dbs.Delete(ctx, db, "DELETE FROM kv WHERE v >= :min", dbs.P{"min": 4}); err != nil || n != 2 {
		t.Fatalf("delete n=%d err=%v", n, err)
	}
	all, err := dbs.Select[kv](ctx, db, "SELECT k, v, b FROM kv ORDER BY k", nil)
	if err != nil || len(all) != 3 {
		t.Fatalf("select len=%d err=%v", len(all), err)
	}
	if _, err := dbs.SelectOne[kv](ctx, db, "SELECT k, v, b FROM kv WHERE k = :k", dbs.P{"k": "none"}); err == nil {
		t.Fatal("want ErrNotFound")
	}
}

func TestStmtCacheSameResultAsUncached(t *testing.T) {
	ctx := context.Background()
	results := map[int]string{}

	// 캐시를 켠 DB(8)와 끈 DB(0)가 같은 결과를 내야 한다. (테스트 DB 이름이 달라지도록 하위 테스트로 나눈다)
	for _, capacity := range []int{8, 0} {
		t.Run(fmt.Sprint("cap", capacity), func(t *testing.T) {
			db := newCacheDB(t, capacity, 1)
			for i := range 20 {
				if _, err := dbs.Insert(ctx, db, "INSERT INTO kv (k, v, b) VALUES (:k, :v, :b)", dbs.P{"k": fmt.Sprint("k", i), "v": i, "b": []byte{byte(i)}}); err != nil {
					t.Fatal(err)
				}
			}
			var out string
			for range 3 {
				rows, err := dbs.Select[kv](ctx, db, "SELECT k, v, b FROM kv WHERE v >= :min ORDER BY v", dbs.P{"min": 7})
				if err != nil {
					t.Fatal(err)
				}
				out += fmt.Sprint(rows)
			}
			results[capacity] = out
		})
	}
	if results[8] == "" || results[8] != results[0] {
		t.Fatalf("cached and uncached results differ:\n%v\n%v", results[8], results[0])
	}
}

// 보관 개수 상한보다 많은 서로 다른 SQL 을 쓰고, 여러 고루틴이 함께 쓰면서 밀려나도 오류가 없어야 한다. (-race)
func TestStmtCacheEvictionConcurrent(t *testing.T) {
	db := newCacheDB(t, 2, 4)
	ctx := context.Background()
	for i := range 10 {
		if _, err := dbs.Insert(ctx, db, "INSERT INTO kv (k, v) VALUES (:k, :v)", dbs.P{"k": fmt.Sprint("k", i), "v": i}); err != nil {
			t.Fatal(err)
		}
	}

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for g := range 8 {
		wg.Go(func() {
			for i := range 200 {
				// SQL 문자열이 6 가지 : 상한 2 를 넘어 계속 밀려난다
				q := fmt.Sprintf("SELECT k, v, b FROM kv WHERE v >= :min AND %d = %d ORDER BY v", i%6, i%6)
				rows, err := dbs.Select[kv](ctx, db, q, dbs.P{"min": g % 5})
				if err != nil {
					errs <- err
					return
				}
				if len(rows) == 0 {
					errs <- fmt.Errorf("no rows")
					return
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

// 연결이 1개일 때 트랜잭션 안에서 새 쿼리를 준비하려 하면 교착이 난다. 캐시에 없는 쿼리는 준비하지 않고 바로 실행해야 한다.
func TestStmtCacheInTxSingleConn(t *testing.T) {
	db := newCacheDB(t, 8, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 트랜잭션 밖에서 한 번 실행해 보관한다.
	ins := "INSERT INTO kv (k, v) VALUES (:k, :v)"
	if _, err := dbs.Insert(ctx, db, ins, dbs.P{"k": "a", "v": 1}); err != nil {
		t.Fatal(err)
	}

	err := dbs.RunTx(ctx, db, func(ctx context.Context) error {
		// 보관한 쿼리 : 트랜잭션의 연결에 맞춰 쓴다
		if _, err := dbs.Insert(ctx, db, ins, dbs.P{"k": "b", "v": 2}); err != nil {
			return err
		}
		// 보관하지 않은 새 쿼리 : 준비하지 않고 바로 실행해야 한다 (교착 없음)
		got, err := dbs.SelectOne[kv](ctx, db, "SELECT k, v, b FROM kv WHERE k = :k /* new */", dbs.P{"k": "b"})
		if err != nil || got.V != 2 {
			return fmt.Errorf("got=%+v err=%v", got, err)
		}
		// 같은 트랜잭션 안에서 반복
		for i := range 20 {
			if _, err := dbs.Insert(ctx, db, ins, dbs.P{"k": fmt.Sprint("t", i), "v": i}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := dbs.SelectOne[int64](ctx, db, "SELECT COUNT(*) FROM kv", nil); n != 22 {
		t.Fatalf("count = %d, want 22", n)
	}

	// 롤백
	err = dbs.RunTx(ctx, db, func(ctx context.Context) error {
		if _, err := dbs.Insert(ctx, db, ins, dbs.P{"k": "rb", "v": 0}); err != nil {
			return err
		}
		return fmt.Errorf("rollback")
	})
	if err == nil {
		t.Fatal("want error")
	}
	if n, _ := dbs.SelectOne[int64](ctx, db, "SELECT COUNT(*) FROM kv WHERE k = 'rb'", nil); n != 0 {
		t.Fatalf("rolled back row exists: %d", n)
	}
}

// 트랜잭션 안에서 읽은 값이 트랜잭션 밖의 보관한 쿼리 결과와 섞이지 않는다. (보관한 쿼리가 트랜잭션 연결에서 실행)
func TestStmtCacheTxSeesOwnWrites(t *testing.T) {
	db := newCacheDB(t, 8, 2)
	ctx := context.Background()
	sel := "SELECT COUNT(*) FROM kv"
	if n, err := dbs.SelectOne[int64](ctx, db, sel, nil); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	err := dbs.RunTx(ctx, db, func(ctx context.Context) error {
		if _, err := dbs.Insert(ctx, db, "INSERT INTO kv (k, v) VALUES ('x', 1)", nil); err != nil {
			return err
		}
		n, err := dbs.SelectOne[int64](ctx, db, sel, nil) // 보관한 쿼리
		if err != nil || n != 1 {
			return fmt.Errorf("in tx n=%d err=%v", n, err)
		}
		return fmt.Errorf("rollback")
	})
	if err == nil || err.Error() != "rollback" {
		t.Fatal(err)
	}
	if n, _ := dbs.SelectOne[int64](ctx, db, sel, nil); n != 0 {
		t.Fatalf("n = %d, want 0", n)
	}
}

// Exec 는 여러 문장을 이어 쓸 수 있으므로 준비한 쿼리를 쓰지 않는다.
func TestStmtCacheExecMultiStatement(t *testing.T) {
	db := newCacheDB(t, 8, 1)
	ctx := context.Background()
	ddl := "CREATE TABLE a (x INTEGER); CREATE TABLE b (y INTEGER)"
	for range 2 { // 두 번 : 두 번째에도 같은 SQL 을 그대로 실행
		_, _ = dbs.Exec(ctx, db, "DROP TABLE IF EXISTS a; DROP TABLE IF EXISTS b", nil)
		if _, err := dbs.Exec(ctx, db, ddl, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := dbs.Select[int64](ctx, db, "SELECT COUNT(*) FROM b", nil); err != nil {
			t.Fatalf("second table missing: %v", err)
		}
	}
}

func TestStmtCacheCloseAndBadSQL(t *testing.T) {
	db := newCacheDB(t, 8, 1)
	ctx := context.Background()

	if _, err := dbs.Select[int64](ctx, db, "SELEC nope", nil); err == nil {
		t.Fatal("want error for bad sql")
	}
	if _, err := dbs.Select[int64](ctx, db, "SELECT 1", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := dbs.Select[int64](ctx, db, "SELECT 1", nil); err == nil {
		t.Fatal("want error after close")
	}
}

func TestQueryDebugLogOff(t *testing.T) {
	buf := &bytes.Buffer{}
	lg := logs.NewLogger(buf, logs.WithConsoleFlag(false), logs.WithLevel(slog.LevelDebug))
	db := dbs.New(openTestDB(t), dbs.WithLogger(lg), dbs.WithQueryDebugLog(false), dbs.WithSlowQuery(time.Nanosecond))
	ctx := context.Background()

	// 느린 쿼리(Warn)는 남는다
	if _, err := dbs.Select[int64](ctx, db, "SELECT 1", nil); err != nil {
		t.Fatal(err)
	}
	if m := lastLog(t, buf); m["level"] != "WARN" || m["msg"] != "slow query suspected" {
		t.Fatalf("log = %v", m)
	}

	// 실패(Error)는 남는다
	buf.Reset()
	_, _ = dbs.Select[int64](ctx, db, "SELECT * FROM nope", nil)
	if m := lastLog(t, buf); m["level"] != "ERROR" || m["msg"] != "db query failed" {
		t.Fatalf("log = %v", m)
	}

	// 정상 쿼리(Debug)는 남기지 않는다
	quiet := dbs.New(openTestDB(t), dbs.WithLogger(lg), dbs.WithQueryDebugLog(false), dbs.WithSlowQuery(0))
	buf.Reset()
	if _, err := dbs.Select[int64](ctx, quiet, "SELECT 1", nil); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Fatalf("want no log, got %q", buf.String())
	}

	// 기본은 남긴다
	loud := dbs.New(openTestDB(t), dbs.WithLogger(lg), dbs.WithSlowQuery(0))
	buf.Reset()
	_, _ = dbs.Select[int64](ctx, loud, "SELECT 1", nil)
	if m := lastLog(t, buf); m["level"] != "DEBUG" || m["msg"] != "db query" {
		t.Fatalf("log = %v", m)
	}
	if !strings.Contains(buf.String(), "db query") {
		t.Fatal("default must log")
	}
}

// BLOB 은 복사본을 받는다. 다음 행을 읽어도 앞 행의 값이 바뀌지 않아야 한다.
func TestBlobNotSharedBetweenRows(t *testing.T) {
	db := newCacheDB(t, 0, 1)
	ctx := context.Background()
	for i := range 3 {
		if _, err := dbs.Insert(ctx, db, "INSERT INTO kv (k, v, b) VALUES (:k, :v, :b)", dbs.P{"k": fmt.Sprint("k", i), "v": i, "b": bytes.Repeat([]byte{byte('a' + i)}, 64)}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := dbs.Select[kv](ctx, db, "SELECT k, v, b FROM kv ORDER BY k", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range rows {
		if !bytes.Equal(r.B, bytes.Repeat([]byte{byte('a' + i)}, 64)) {
			t.Errorf("row %d blob = %q", i, r.B)
		}
	}
	// 각 행의 슬라이스가 서로 다른 메모리여야 한다
	rows[0].B[0] = 'Z'
	if rows[1].B[0] == 'Z' {
		t.Fatal("blobs share memory")
	}

	// NULL 은 nil, 빈 BLOB 은 빈 슬라이스
	if _, err := dbs.Insert(ctx, db, "INSERT INTO kv (k, v, b) VALUES ('n', 0, NULL), ('e', 0, x'')", nil); err != nil {
		t.Fatal(err)
	}
	n, _ := dbs.SelectOne[kv](ctx, db, "SELECT k, v, b FROM kv WHERE k = 'n'", nil)
	e, _ := dbs.SelectOne[kv](ctx, db, "SELECT k, v, b FROM kv WHERE k = 'e'", nil)
	if n.B != nil || len(e.B) != 0 {
		t.Errorf("null=%v empty=%v", n.B, e.B)
	}
}
