package logs

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// now 는 파일 이름에 쓰는 현재 시각이다. (테스트에서 교체)
var now = time.Now

// DefaultBasePath 는 로그 파일을 두는 기본 디렉토리이다. (실행하는 현재 위치 아래의 logs)
// OpenFile 의 basePath 가 비었을 때 쓰며, apps 의 --logBasePath 기본값도 이 값이다.
const DefaultBasePath = "./logs"

// DefaultFilePrefix 는 OpenFile 의 prefix 가 비었을 때 쓰는 파일 이름 접두어이다.
const DefaultFilePrefix = "app"

// Rotation 은 로그 파일을 시간 단위로 나누는 주기이다.
type Rotation string

const (
	RotateNone   Rotation = "none"   // 나누지 않는다. 파일을 연 날짜의 파일 하나에 계속 쓴다. (기본)
	RotateDaily  Rotation = "daily"  // 날짜가 바뀌면 새 파일
	RotateHourly Rotation = "hourly" // 시각(시)이 바뀌면 새 파일
)

// ParseRotation 은 설정 문자열을 Rotation 으로 바꾼다. 빈 문자열은 RotateNone 이다. 대소문자는 구분하지 않는다.
func ParseRotation(s string) (Rotation, error) {
	switch r := Rotation(strings.ToLower(strings.TrimSpace(s))); r {
	case "", RotateNone:
		return RotateNone, nil
	case RotateDaily, RotateHourly:
		return r, nil
	}
	return "", fmt.Errorf("logs: unknown rotation %q (none, daily, hourly)", s)
}

// FileOption 은 OpenFile 의 옵션이다.
type FileOption func(*fileConf)

type fileConf struct {
	rotation Rotation
	maxFiles int
	maxSize  int64
}

// WithRotation 은 파일을 나누는 주기를 정한다. 기본은 RotateNone 이다.
func WithRotation(r Rotation) FileOption { return func(c *fileConf) { c.rotation = r } }

// WithMaxFiles 는 같은 prefix 로 보관할 파일 개수의 상한이다. (현재 쓰는 파일 포함)
// 넘으면 오래된 파일부터 지운다. 0 은 제한 없음이다.
func WithMaxFiles(n int) FileOption { return func(c *fileConf) { c.maxFiles = n } }

// WithMaxSize 는 파일 하나의 최대 크기(바이트)이다. 쓰려는 내용이 이 크기를 넘기게 되면 다음 파일로 넘어간다.
// 한 줄을 둘로 나누지는 않으므로 한 줄이 이 크기보다 크면 그 줄만 담은 파일이 이 크기를 넘는다. 0 은 제한 없음이다.
func WithMaxSize(n int64) FileOption { return func(c *fileConf) { c.maxSize = n } }

// FileWriter 는 로그 파일 출력용 io.WriteCloser 이다. OpenFile 로 만든다.
// 여러 goroutine 에서 Write 해도 안전하며, Close 이후의 Write 는 os.ErrClosed 를 돌려준다.
type FileWriter struct {
	mu     sync.Mutex
	f      *os.File
	path   string
	closed bool
	dir    string
	prefix string
	conf   fileConf
	nameRe *regexp.Regexp // 같은 prefix 가 만든 로그 파일 이름
	key    string         // 지금 쓰는 파일의 기간 (YYYYMMDD 또는 YYYYMMDD-HH)
	seq    int            // 같은 기간 안에서 크기로 나눈 번호. 0 이면 이름에 번호가 없다.
	size   int64
}

// OpenFile 은 basePath 디렉토리(없으면 생성)에 로그 파일을 이어쓰기로 연다.
// basePath 가 비면 DefaultBasePath(./logs), prefix 가 비면 DefaultFilePrefix 를 쓴다.
//
// 파일 이름은 `<prefix>-YYYYMMDD.log` 이다. 옵션을 주지 않으면 열린 날짜 기준 파일 하나만 쓰고 나누거나 지우지 않는다.
//   - WithRotation(RotateHourly) 이면 `<prefix>-YYYYMMDD-HH.log`. RotateDaily 는 `<prefix>-YYYYMMDD.log` 이다.
//   - WithMaxSize 로 크기를 넘기면 같은 기간 안에서 `<prefix>-YYYYMMDD.1.log`, `.2.log` 처럼 번호를 붙여 이어 쓴다.
//   - WithMaxFiles 는 같은 prefix 의 파일만 지운다. 다른 prefix 의 파일과 이름 규칙에 맞지 않는 파일은 건드리지 않는다.
//     파일을 열 때와 새 파일로 넘어갈 때 정리한다.
func OpenFile(basePath, prefix string, opts ...FileOption) (*FileWriter, error) {
	if basePath == "" {
		basePath = DefaultBasePath
	}
	if prefix == "" {
		prefix = DefaultFilePrefix
	}
	c := fileConf{rotation: RotateNone}
	for _, o := range opts {
		o(&c)
	}
	if c.rotation == "" {
		c.rotation = RotateNone
	}
	if _, err := ParseRotation(string(c.rotation)); err != nil {
		return nil, err
	}
	if c.maxFiles < 0 || c.maxSize < 0 {
		return nil, fmt.Errorf("logs: max files and max size must not be negative (%d, %d)", c.maxFiles, c.maxSize)
	}
	if err := os.MkdirAll(basePath, 0o755); err != nil {
		return nil, err
	}

	w := &FileWriter{
		dir:    basePath,
		prefix: prefix,
		conf:   c,
		nameRe: regexp.MustCompile("^" + regexp.QuoteMeta(prefix) + `-(\d{8})(?:-(\d{2}))?(?:\.(\d+))?\.log$`),
		key:    periodKey(now(), c.rotation),
	}
	w.seq = w.highestSeq(w.key)
	if err := w.open(); err != nil {
		return nil, err
	}
	// 재시작했을 때 마지막 파일이 이미 가득 찼으면 다음 파일로 시작한다.
	if c.maxSize > 0 && w.size >= c.maxSize {
		old := w.f
		w.seq++
		if err := w.open(); err != nil {
			w.seq--
			w.f = old
		} else {
			_ = old.Close()
		}
	}
	w.prune()
	return w, nil
}

// periodKey 는 t 가 속한 기간을 파일 이름에 쓰는 문자열로 만든다. RotateNone 과 RotateDaily 는 날짜, RotateHourly 는 날짜와 시이다.
func periodKey(t time.Time, r Rotation) string {
	if r == RotateHourly {
		return t.Format("20060102-15")
	}
	return t.Format("20060102")
}

func (w *FileWriter) fileName(key string, seq int) string {
	if seq == 0 {
		return fmt.Sprintf("%s-%s.log", w.prefix, key)
	}
	return fmt.Sprintf("%s-%s.%d.log", w.prefix, key, seq)
}

// open 은 w.key, w.seq 가 가리키는 파일을 열어 w.f, w.path, w.size 에 둔다. 실패하면 w 를 바꾸지 않는다.
func (w *FileWriter) open() error {
	path := filepath.Join(w.dir, w.fileName(w.key, w.seq))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	var size int64
	if st, err := f.Stat(); err == nil {
		size = st.Size()
	}
	w.f, w.path, w.size = f, path, size
	return nil
}

type logFile struct {
	name string
	date string
	hour int // 이름에 시가 없으면 -1
	seq  int
}

// files 는 같은 prefix 가 만든 로그 파일을 오래된 순서로 돌려준다. (이름의 날짜, 시, 번호 순서)
func (w *FileWriter) files() []logFile {
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		return nil
	}
	var out []logFile
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := w.nameRe.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		lf := logFile{name: e.Name(), date: m[1], hour: -1}
		if m[2] != "" {
			lf.hour, _ = strconv.Atoi(m[2])
		}
		if m[3] != "" {
			lf.seq, _ = strconv.Atoi(m[3])
		}
		out = append(out, lf)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.date != b.date {
			return a.date < b.date
		}
		if a.hour != b.hour {
			return a.hour < b.hour
		}
		return a.seq < b.seq
	})
	return out
}

// highestSeq 는 key 기간에 이미 있는 파일 중 가장 큰 번호이다. 없으면 0.
func (w *FileWriter) highestSeq(key string) int {
	date, hour := key, -1
	if before, after, ok := strings.Cut(key, "-"); ok {
		date = before
		hour, _ = strconv.Atoi(after)
	}
	max := 0
	for _, f := range w.files() {
		if f.date == date && f.hour == hour && f.seq > max {
			max = f.seq
		}
	}
	return max
}

// prune 은 보관 개수를 넘는 오래된 파일을 지운다. 지금 쓰는 파일은 지우지 않는다. 지우지 못한 파일은 건너뛴다.
func (w *FileWriter) prune() {
	if w.conf.maxFiles <= 0 {
		return
	}
	files := w.files()
	cur := filepath.Base(w.path)
	for i := 0; len(files)-i > w.conf.maxFiles; i++ {
		if files[i].name == cur {
			continue
		}
		_ = os.Remove(filepath.Join(w.dir, files[i].name))
	}
}

// Path 는 지금 쓰고 있는 로그 파일 경로이다. 파일을 나누면 바뀐다.
func (w *FileWriter) Path() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.path
}

func (w *FileWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	w.rotate(int64(len(p)))
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

// rotate 는 기간이 바뀌었거나 n 바이트를 더 쓰면 크기 상한을 넘을 때 새 파일로 넘어간다.
// 새 파일을 열지 못하면 쓰던 파일에 계속 쓴다. (로그를 잃지 않는 쪽을 택한다. 다음 쓰기에서 다시 시도한다.)
func (w *FileWriter) rotate(n int64) {
	key, seq := w.key, w.seq
	if w.conf.rotation != RotateNone {
		if k := periodKey(now(), w.conf.rotation); k != w.key {
			key = k
			seq = w.highestSeq(k)
		}
	}
	if key == w.key {
		if w.conf.maxSize <= 0 || w.size == 0 || w.size+n <= w.conf.maxSize {
			return
		}
		seq = w.seq + 1
	}

	old, oldKey, oldSeq := w.f, w.key, w.seq
	w.key, w.seq = key, seq
	if err := w.open(); err != nil {
		w.key, w.seq, w.f = oldKey, oldSeq, old
		return
	}
	_ = old.Close()
	w.prune()
}

// Close 는 파일을 닫는다. 여러 번 호출해도 안전하다.
func (w *FileWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	return w.f.Close()
}
