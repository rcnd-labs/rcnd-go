package dbs

import (
	"container/list"
	"context"
	"database/sql"
	"sync"
)

// stmtOps : 준비한 쿼리를 쓰는 작업. 한 문장만 실행하는 작업으로 한정한다.
// Exec 는 여러 문장을 이어 쓰는 DDL 이 있어 준비한 쿼리를 쓰지 않는다. (드라이버에 따라 첫 문장만 실행될 수 있음)
var stmtOps = map[string]bool{"select": true, "select_one": true, "insert": true, "update": true, "delete": true}

// stmtEntry : 캐시에 있는 준비한 쿼리. refs 는 사용 중인 호출 수이다.
type stmtEntry struct {
	key     string
	stmt    *sql.Stmt
	refs    int
	evicted bool // 캐시에서 밀려남. 사용이 끝나면 닫는다
	elem    *list.Element
}

// stmtCache : SQL 문자열별로 준비한 쿼리를 보관한다. 개수 상한을 넘으면 가장 오래 쓰지 않은 것을 닫는다.
// 사용 중인 쿼리는 밀려나도 사용이 끝날 때까지 닫지 않는다.
type stmtCache struct {
	mu     sync.Mutex
	cap    int
	items  map[string]*stmtEntry
	lru    *list.List // 앞쪽이 최근 사용
	closed bool
}

func newStmtCache(capacity int) *stmtCache {
	return &stmtCache{cap: capacity, items: make(map[string]*stmtEntry, capacity), lru: list.New()}
}

// acquire : 캐시에 있으면 사용 횟수를 올려 반환한다. 없거나 닫혔으면 nil
func (c *stmtCache) acquire(key string) *stmtEntry {
	c.mu.Lock()
	defer c.mu.Unlock()

	e, ok := c.items[key]
	if !ok || c.closed {
		return nil
	}
	e.refs++
	c.lru.MoveToFront(e.elem)
	return e
}

// add : 준비한 쿼리를 보관하고 사용 중으로 반환한다. 같은 SQL 을 다른 고루틴이 먼저 넣었으면 그것을 쓰고 st 를 닫는다.
// 캐시가 닫혔으면 st 를 닫고 nil 을 반환한다.
func (c *stmtCache) add(key string, st *sql.Stmt) *stmtEntry {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = st.Close()
		return nil
	}
	if e, ok := c.items[key]; ok {
		e.refs++
		c.lru.MoveToFront(e.elem)
		c.mu.Unlock()
		_ = st.Close()
		return e
	}

	e := &stmtEntry{key: key, stmt: st, refs: 1}
	e.elem = c.lru.PushFront(e)
	c.items[key] = e

	var drop []*sql.Stmt
	for c.lru.Len() > c.cap {
		old := c.lru.Back().Value.(*stmtEntry)
		c.lru.Remove(old.elem)
		delete(c.items, old.key)
		old.evicted = true
		if old.refs == 0 {
			drop = append(drop, old.stmt)
		}
	}
	c.mu.Unlock()

	for _, s := range drop {
		_ = s.Close()
	}
	return e
}

// release : 사용을 마친다. 밀려났거나 캐시가 닫혔고 더 쓰는 곳이 없으면 닫는다.
func (c *stmtCache) release(e *stmtEntry) {
	c.mu.Lock()
	e.refs--
	closeNow := e.evicted && e.refs == 0
	c.mu.Unlock()

	if closeNow {
		_ = e.stmt.Close()
	}
}

// close : 보관한 쿼리를 모두 닫는다. 사용 중인 것은 사용이 끝나면 닫는다. 이후에는 새로 보관하지 않는다.
func (c *stmtCache) close() {
	c.mu.Lock()
	c.closed = true
	var drop []*sql.Stmt
	for key, e := range c.items {
		delete(c.items, key)
		c.lru.Remove(e.elem)
		e.evicted = true
		if e.refs == 0 {
			drop = append(drop, e.stmt)
		}
	}
	c.mu.Unlock()

	for _, s := range drop {
		_ = s.Close()
	}
}

// size : 보관 중인 쿼리 수 (테스트용)
func (c *stmtCache) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

// stmtExecutor : 준비한 쿼리를 쓰는 executor.
//   - 트랜잭션 밖: 캐시에 없으면 DB 에 준비해서 보관한다.
//   - 트랜잭션 안: 캐시에 있는 것만 tx.StmtContext 로 트랜잭션의 연결에 맞춰 쓴다. 없으면 준비하지 않고 바로 실행한다.
//     트랜잭션이 연결을 쥐고 있는 동안 DB 에 새로 준비하려면 다른 연결이 필요하여, 연결 수가 모자라면(SetMaxOpenConns(1) 등) 교착이 나기 때문이다.
//   - 준비에 실패하면 준비하지 않고 바로 실행하여 드라이버가 같은 오류를 내게 한다.
type stmtExecutor struct {
	base  executor // *sql.DB 또는 *sql.Tx
	db    *sql.DB
	tx    *sql.Tx // 트랜잭션 안이면 non-nil
	cache *stmtCache
}

// stmt : 쓸 준비한 쿼리와 사용을 마치는 함수. 준비한 쿼리를 쓰지 않으면 nil 을 반환한다.
func (s *stmtExecutor) stmt(ctx context.Context, query string) (*sql.Stmt, func()) {
	e := s.cache.acquire(query)
	if e == nil {
		if s.tx != nil {
			return nil, nil
		}
		st, err := s.db.PrepareContext(ctx, query)
		if err != nil {
			return nil, nil
		}
		if e = s.cache.add(query, st); e == nil {
			return nil, nil
		}
	}

	if s.tx != nil {
		ts := s.tx.StmtContext(ctx, e.stmt)
		return ts, func() {
			_ = ts.Close() // 열려 있는 Rows 가 있으면 그것이 닫힐 때까지 미뤄진다
			s.cache.release(e)
		}
	}
	return e.stmt, func() { s.cache.release(e) }
}

func (s *stmtExecutor) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	st, done := s.stmt(ctx, query)
	if st == nil {
		return s.base.QueryContext(ctx, query, args...)
	}
	defer done()
	return st.QueryContext(ctx, args...)
}

func (s *stmtExecutor) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	st, done := s.stmt(ctx, query)
	if st == nil {
		return s.base.ExecContext(ctx, query, args...)
	}
	defer done()
	return st.ExecContext(ctx, args...)
}
