package dbs

import (
	"context"
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func prepared(t *testing.T, db *sql.DB, q string) *sql.Stmt {
	t.Helper()
	st, err := db.PrepareContext(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestStmtCacheEvictsLeastRecentlyUsed(t *testing.T) {
	db, err := sql.Open("sqlite", "file:stmtcache_lru?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	c := newStmtCache(2)
	a := c.add("SELECT 1", prepared(t, db, "SELECT 1"))
	c.release(a)
	b := c.add("SELECT 2", prepared(t, db, "SELECT 2"))
	c.release(b)

	if e := c.acquire("SELECT 1"); e == nil { // 1 을 최근으로
		t.Fatal("SELECT 1 missing")
	} else {
		c.release(e)
	}
	d := c.add("SELECT 3", prepared(t, db, "SELECT 3")) // 2 가 밀려난다
	c.release(d)

	if c.size() != 2 {
		t.Fatalf("size = %d, want 2", c.size())
	}
	if e := c.acquire("SELECT 2"); e != nil {
		t.Fatal("SELECT 2 should be evicted")
	}
	if !b.evicted || a.evicted {
		t.Fatalf("evicted a=%v b=%v", a.evicted, b.evicted)
	}
}

// 사용 중인 쿼리는 밀려나도 사용이 끝나기 전에는 닫지 않는다.
func TestStmtCacheDefersCloseWhileInUse(t *testing.T) {
	db, err := sql.Open("sqlite", "file:stmtcache_inuse?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	c := newStmtCache(1)
	a := c.add("SELECT 1", prepared(t, db, "SELECT 1")) // 사용 중으로 둔다
	b := c.add("SELECT 2", prepared(t, db, "SELECT 2")) // a 가 밀려난다
	c.release(b)

	if !a.evicted {
		t.Fatal("a should be evicted")
	}
	// a 는 아직 닫히지 않았으므로 쓸 수 있다
	var v int
	if err := a.stmt.QueryRowContext(context.Background()).Scan(&v); err != nil || v != 1 {
		t.Fatalf("in-use stmt v=%d err=%v", v, err)
	}
	c.release(a) // 이제 닫는다
	if err := a.stmt.QueryRowContext(context.Background()).Scan(&v); err == nil {
		t.Fatal("want error: stmt closed after release")
	}
}

func TestStmtCacheClose(t *testing.T) {
	db, err := sql.Open("sqlite", "file:stmtcache_close?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	c := newStmtCache(4)
	c.release(c.add("SELECT 1", prepared(t, db, "SELECT 1")))
	c.close()
	if c.size() != 0 {
		t.Fatalf("size = %d", c.size())
	}
	if e := c.add("SELECT 2", prepared(t, db, "SELECT 2")); e != nil {
		t.Fatal("add after close must return nil")
	}
	if e := c.acquire("SELECT 1"); e != nil {
		t.Fatal("acquire after close must return nil")
	}
}
