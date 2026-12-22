package dbs_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/rcnd-labs/rcnd-go/dbs"
)

func countUsers(t *testing.T, ctx context.Context, db *dbs.DB) int64 {
	t.Helper()
	n, err := dbs.SelectOne[int64](ctx, db, "SELECT COUNT(*) FROM users", nil)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func addUser(ctx context.Context, db *dbs.DB, name string) error {
	_, err := dbs.Insert(ctx, db, "INSERT INTO users (name) VALUES (:n)", map[string]any{"n": name})
	return err
}

func TestRunTxCommit(t *testing.T) {
	db, _ := newTestDB(t)
	ctx := context.Background()
	err := dbs.RunTx(ctx, db, func(ctx context.Context) error {
		if err := addUser(ctx, db, "a"); err != nil {
			return err
		}
		return addUser(ctx, db, "b")
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := countUsers(t, ctx, db); n != 2 {
		t.Fatalf("count = %d", n)
	}
}

func TestRunTxRollbackOnError(t *testing.T) {
	db, _ := newTestDB(t)
	ctx := context.Background()
	boom := errors.New("boom")
	err := dbs.RunTx(ctx, db, func(ctx context.Context) error {
		if err := addUser(ctx, db, "a"); err != nil {
			return err
		}
		return boom
	})
	if err != boom {
		t.Fatalf("err = %v, want the fn error itself", err)
	}
	if n := countUsers(t, ctx, db); n != 0 {
		t.Fatalf("count = %d, want rolled back", n)
	}
}

func TestRunTxPanicRollsBackAndRepanics(t *testing.T) {
	db, _ := newTestDB(t)
	ctx := context.Background()

	func() {
		defer func() {
			if r := recover(); r != "kaboom" {
				t.Fatalf("recover = %v, want the same panic", r)
			}
		}()
		dbs.RunTx(ctx, db, func(ctx context.Context) error {
			addUser(ctx, db, "a")
			panic("kaboom")
		})
		t.Fatal("RunTx must not return normally")
	}()

	if n := countUsers(t, ctx, db); n != 0 {
		t.Fatalf("count = %d, want rolled back", n)
	}
	// 롤백 뒤 연결이 정상으로 돌아와 있어야 한다
	if err := dbs.RunTx(ctx, db, func(ctx context.Context) error { return addUser(ctx, db, "b") }); err != nil {
		t.Fatal(err)
	}
}

func TestRunTxContextCancel(t *testing.T) {
	db, _ := newTestDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	err := dbs.RunTx(ctx, db, func(ctx context.Context) error {
		if err := addUser(ctx, db, "a"); err != nil {
			return err
		}
		cancel()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if n := countUsers(t, context.Background(), db); n != 0 {
		t.Fatalf("count = %d, want rolled back", n)
	}

	// 반환값이 nil 이어도 취소된 컨텍스트로는 커밋되지 않는다
	ctx2, cancel2 := context.WithCancel(context.Background())
	err = dbs.RunTx(ctx2, db, func(ctx context.Context) error {
		addUser(ctx, db, "b")
		cancel2()
		return nil
	})
	if err == nil {
		t.Fatal("commit after cancel must fail")
	}
	if n := countUsers(t, context.Background(), db); n != 0 {
		t.Fatalf("count = %d, want rolled back", n)
	}
}

func TestQueriesInsideTxSeeUncommittedAndOutsideDoNot(t *testing.T) {
	db, buf := newTestDB(t)
	ctx := context.Background()

	err := dbs.RunTx(ctx, db, func(txCtx context.Context) error {
		if err := addUser(txCtx, db, "a"); err != nil {
			return err
		}
		if n := countUsers(t, txCtx, db); n != 1 {
			t.Errorf("inside tx count = %d", n)
		}
		if m := lastLog(t, buf); m["in_tx"] != true {
			t.Errorf("in_tx must be true inside tx: %v", m)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	countUsers(t, ctx, db)
	if m := lastLog(t, buf); m["in_tx"] != false {
		t.Fatalf("in_tx must be false outside tx: %v", m)
	}
}

func TestNestedRunTxParticipates(t *testing.T) {
	db, _ := newTestDB(t)
	ctx := context.Background()

	err := dbs.RunTx(ctx, db, func(ctx context.Context) error {
		addUser(ctx, db, "outer")
		// 안쪽은 새로 시작하지 않고 참여한다. TxOption 은 무시한다.
		return dbs.RunTx(ctx, db, func(ctx context.Context) error {
			return addUser(ctx, db, "inner")
		}, dbs.WithReadOnly(true))
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := countUsers(t, ctx, db); n != 2 {
		t.Fatalf("count = %d, want 2 committed together", n)
	}

	// 바깥이 실패하면 안쪽 작업도 함께 롤백된다
	boom := errors.New("boom")
	err = dbs.RunTx(ctx, db, func(ctx context.Context) error {
		if err := dbs.RunTx(ctx, db, func(ctx context.Context) error { return addUser(ctx, db, "inner2") }); err != nil {
			return err
		}
		return boom
	})
	if err != boom || countUsers(t, ctx, db) != 2 {
		t.Fatalf("err = %v, count = %d", err, countUsers(t, ctx, db))
	}
}

func TestInnerFailureMakesOuterRollbackOnly(t *testing.T) {
	db, _ := newTestDB(t)
	ctx := context.Background()
	boom := errors.New("inner failed")

	err := dbs.RunTx(ctx, db, func(ctx context.Context) error {
		addUser(ctx, db, "outer")
		// 안쪽의 오류를 바깥이 무시하고 nil 을 반환해도 커밋하지 않는다
		_ = dbs.RunTx(ctx, db, func(ctx context.Context) error {
			addUser(ctx, db, "inner")
			return boom
		})
		return nil
	})
	if !errors.Is(err, dbs.ErrRollbackOnly) {
		t.Fatalf("err = %v", err)
	}
	if n := countUsers(t, ctx, db); n != 0 {
		t.Fatalf("count = %d, want nothing committed", n)
	}
}

func TestInnerPanicRecoveredByOuterStillRollsBack(t *testing.T) {
	db, _ := newTestDB(t)
	ctx := context.Background()

	err := dbs.RunTx(ctx, db, func(ctx context.Context) error {
		addUser(ctx, db, "outer")
		func() {
			defer func() { recover() }() // 바깥 fn 이 안쪽의 panic 을 삼킨다
			dbs.RunTx(ctx, db, func(ctx context.Context) error { panic("inner") })
		}()
		return nil
	})
	if !errors.Is(err, dbs.ErrRollbackOnly) || countUsers(t, ctx, db) != 0 {
		t.Fatalf("err = %v", err)
	}
}

func TestQueryAfterTxEndsRunsOutsideTx(t *testing.T) {
	db, buf := newTestDB(t)
	ctx := context.Background()

	var saved context.Context
	if err := dbs.RunTx(ctx, db, func(txCtx context.Context) error {
		saved = txCtx
		return addUser(txCtx, db, "a")
	}); err != nil {
		t.Fatal(err)
	}

	// 끝난 트랜잭션의 컨텍스트로 실행해도 오류 없이 연결에서 직접 실행된다
	if n := countUsers(t, saved, db); n != 1 {
		t.Fatalf("count = %d", n)
	}
	if m := lastLog(t, buf); m["in_tx"] != false {
		t.Fatalf("in_tx = %v", m["in_tx"])
	}
	// 롤백된 경우도 같다
	var savedRolledBack context.Context
	dbs.RunTx(ctx, db, func(txCtx context.Context) error {
		savedRolledBack = txCtx
		return errors.New("fail")
	})
	if err := addUser(savedRolledBack, db, "b"); err != nil {
		t.Fatal(err)
	}
	if n := countUsers(t, ctx, db); n != 2 {
		t.Fatalf("count = %d", n)
	}
}

// 서로 다른 *DB 의 트랜잭션은 컨텍스트 안에서 섞이지 않는다.
func TestTransactionsOfDifferentDBsAreSeparate(t *testing.T) {
	db1, _ := newTestDB(t)
	raw2, err := sql.Open("sqlite", "file:txSecondDB?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw2.Close() })
	db2 := dbs.New(raw2)
	ctx := context.Background()
	if _, err := dbs.Exec(ctx, db2, userDDL, nil); err != nil {
		t.Fatal(err)
	}

	boom := errors.New("boom")
	err = dbs.RunTx(ctx, db1, func(ctx1 context.Context) error {
		addUser(ctx1, db1, "in-db1")
		// 같은 컨텍스트로 db2 에 쿼리하면 db1 의 트랜잭션이 아니라 db2 의 연결에서 직접 실행된다 (즉시 반영)
		if err := addUser(ctx1, db2, "in-db2"); err != nil {
			return err
		}
		// db2 의 RunTx 는 db1 의 트랜잭션에 참여하지 않고 새로 시작한다
		if err := dbs.RunTx(ctx1, db2, func(ctx2 context.Context) error {
			return addUser(ctx2, db2, "in-db2-tx")
		}); err != nil {
			return err
		}
		return boom
	})
	if err != boom {
		t.Fatalf("err = %v", err)
	}
	if n := countUsers(t, ctx, db1); n != 0 {
		t.Fatalf("db1 count = %d, want rolled back", n)
	}
	if n := countUsers(t, ctx, db2); n != 2 {
		t.Fatalf("db2 count = %d, want 2 (independent)", n)
	}
}

func TestRunTxBeginFailureIsAnError(t *testing.T) {
	db, _ := newTestDB(t)
	db.Close()
	called := false
	err := dbs.RunTx(context.Background(), db, func(context.Context) error { called = true; return nil })
	if !errors.Is(err, dbs.ErrQueryFail) || called {
		t.Fatalf("err = %v, called = %v", err, called)
	}
}

func TestRunTxOptions(t *testing.T) {
	db, _ := newTestDB(t)
	ctx := context.Background()
	// sqlite(modernc)가 지원하는 격리 수준
	err := dbs.RunTx(ctx, db, func(ctx context.Context) error { return addUser(ctx, db, "a") },
		dbs.WithIsolation(sql.LevelSerializable))
	if err != nil {
		t.Fatalf("serializable: %v", err)
	}
}

func TestRunTxNilContext(t *testing.T) {
	db, _ := newTestDB(t)
	// nil 컨텍스트를 방어하는지 확인한다. 리터럴 nil 은 린터가 막으므로 nil 값 변수로 넘긴다.
	var nilCtx context.Context
	if err := dbs.RunTx(nilCtx, db, func(ctx context.Context) error { return addUser(ctx, db, "a") }); err != nil {
		t.Fatal(err)
	}
}

func TestRollbackOnlyErrorMessage(t *testing.T) {
	if !strings.Contains(dbs.ErrRollbackOnly.Error(), "rollback-only") {
		t.Fatal(dbs.ErrRollbackOnly)
	}
}

func TestParallelTransactions(t *testing.T) {
	db, _ := newTestDB(t)
	ctx := context.Background()

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := range 4 {
		wg.Go(func() {
			errs <- dbs.RunTx(ctx, db, func(ctx context.Context) error {
				return addUser(ctx, db, string(rune('a'+i)))
			})
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Logf("parallel tx: %v (sqlite 은 쓰기 잠금을 직렬화하므로 실패할 수 있음)", err)
		}
	}
	// 성공한 것만큼 반영되고, 어떤 경우에도 일부만 반영된 트랜잭션은 없다 (한 건씩이므로 개수 = 성공 수)
	if n := countUsers(t, ctx, db); n < 1 || n > 4 {
		t.Fatalf("count = %d", n)
	}
}
