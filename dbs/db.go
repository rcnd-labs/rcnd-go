package dbs

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/rcnd-labs/rcnd-go/dss"
	"github.com/rcnd-labs/rcnd-go/logs"
)

// PlaceholderStyle : 위치 파라미터 형식
type PlaceholderStyle int

const (
	Question PlaceholderStyle = iota // ?
	Dollar                           // $1, $2, ...
)

// 파싱 결과 캐시의 항목 수 상한
const parseCacheSize = 512

// DB : *sql.DB 를 감싸 이름 기반 파라미터, 결과 매핑, 쿼리 로깅을 제공한다. 여러 고루틴이 함께 사용할 수 있다.
type DB struct {
	sql            *sql.DB
	style          PlaceholderStyle
	logger         *logs.Logger // nil 이면 logs.Default()
	slow           time.Duration
	logParams      bool
	ignoreUnmapped bool
	parsed         *dss.LRUCacheStore[*parsedQuery]
}

// settings : 옵션과 설정이 함께 만드는 값. 옵션은 Config 의 값보다 우선한다.
type settings struct {
	maxOpen, maxIdle int
	maxLifetime      time.Duration
	poolSet          bool
	style            PlaceholderStyle
	styleSet         bool
	logger           *logs.Logger
	slow             time.Duration
	slowSet          bool
	logParams        bool
	logParamsSet     bool
	ignoreUnmapped   bool
}

// DBOption : Open, New 의 옵션
type DBOption func(*settings)

// WithPool : 연결 풀을 설정한다. Open 에만 적용한다. (New 는 이미 만든 *sql.DB 를 그대로 쓴다)
func WithPool(maxOpen, maxIdle int, maxLifetime time.Duration) DBOption {
	return func(s *settings) {
		s.maxOpen, s.maxIdle, s.maxLifetime, s.poolSet = maxOpen, maxIdle, maxLifetime, true
	}
}

// WithPlaceholder : 플레이스홀더 형식을 지정한다. (Config 의 type 이 정한 형식보다 우선)
func WithPlaceholder(style PlaceholderStyle) DBOption {
	return func(s *settings) { s.style, s.styleSet = style, true }
}

// WithLogger : 쿼리 로그를 남길 로거를 지정한다. 기본은 logs.Default() 이다.
func WithLogger(l *logs.Logger) DBOption {
	return func(s *settings) { s.logger = l }
}

// WithSlowQuery : 느린 쿼리로 의심할 기준 시간을 지정한다. 0 이하이면 표시하지 않는다.
func WithSlowQuery(d time.Duration) DBOption {
	return func(s *settings) { s.slow, s.slowSet = d, true }
}

// WithLogParams : 쿼리 로그에 파라미터 값을 남길지 정한다. (기본 false)
func WithLogParams(on bool) DBOption {
	return func(s *settings) { s.logParams, s.logParamsSet = on, true }
}

// WithIgnoreUnmapped : 결과에 있는데 매핑할 필드가 없는 컬럼을 오류로 보지 않는다.
func WithIgnoreUnmapped(on bool) DBOption {
	return func(s *settings) { s.ignoreUnmapped = on }
}

// Open : 설정으로 연결을 만들고 풀을 설정한다. sql.Open 과 같이 연결을 바로 만들지 않으므로
// 시작 시 확인은 Ping 이나 CheckTables 로 한다. 옵션은 Config 의 값보다 우선한다.
func Open(cfg Config, opts ...DBOption) (*DB, error) {
	cfg = cfg.withDefaults()
	r, err := cfg.resolve()
	if err != nil {
		return nil, err
	}

	s := &settings{
		maxOpen: cfg.MaxOpenConns, maxIdle: cfg.MaxIdleConns, maxLifetime: cfg.ConnMaxLifetime,
		style: r.style,
		slow:  cfg.SlowQuery, logParams: cfg.LogParams,
	}
	for _, o := range opts {
		o(s)
	}

	sqlDB, err := sql.Open(r.driver, r.dsn)
	if err != nil {
		// 드라이버 오류 메시지에 DSN 이 들어 있을 수 있으므로 원인은 감싸지 않는다.
		return nil, fmt.Errorf("%w: cannot open driver %q", ErrInvalidConfig, r.driver)
	}
	sqlDB.SetMaxOpenConns(s.maxOpen)
	sqlDB.SetMaxIdleConns(s.maxIdle)
	sqlDB.SetConnMaxLifetime(s.maxLifetime)

	return newDB(sqlDB, s), nil
}

// New : 이미 만든 *sql.DB 를 감싼다. 연결을 특수하게 만들어야 하는 경우(SSH 터널 등)에 사용처가 *sql.DB 를 만들어 넘긴다.
// Close 는 감싼 *sql.DB 를 닫는다.
func New(sqlDB *sql.DB, opts ...DBOption) *DB {
	s := &settings{style: Question, slow: DefaultSlowQuery}
	for _, o := range opts {
		o(s)
	}
	return newDB(sqlDB, s)
}

func newDB(sqlDB *sql.DB, s *settings) *DB {
	return &DB{
		sql:            sqlDB,
		style:          s.style,
		logger:         s.logger,
		slow:           s.slow,
		logParams:      s.logParams,
		ignoreUnmapped: s.ignoreUnmapped,
		parsed:         dss.NewLRUCacheStore[*parsedQuery](parseCacheSize),
	}
}

// Ping : 연결을 확인한다.
func (d *DB) Ping(ctx context.Context) error {
	return d.sql.PingContext(ctx)
}

// Stats : 연결 풀 상태
func (d *DB) Stats() sql.DBStats {
	return d.sql.Stats()
}

// LogStats : 연결 풀 상태를 Debug 로 한 번 기록한다.
func (d *DB) LogStats(ctx context.Context) {
	st := d.sql.Stats()
	d.debug(ctx, "db pool stats",
		"open", st.OpenConnections, "in_use", st.InUse, "idle", st.Idle,
		"wait_count", st.WaitCount, "wait_ms", st.WaitDuration.Milliseconds())
}

// Close : 연결을 닫는다.
func (d *DB) Close() error {
	return d.sql.Close()
}
