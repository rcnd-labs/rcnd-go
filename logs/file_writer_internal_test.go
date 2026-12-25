package logs

// 파일 이름에 쓰는 시각(now)을 바꿔 가며 확인하므로 내부 테스트로 둔다.

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// setNow 는 now 를 t 로 고정하고, 끝나면 되돌린다. 반환한 함수로 시각을 바꾼다.
func setNow(t *testing.T, at time.Time) func(time.Time) {
	t.Helper()
	cur := at
	old := now
	now = func() time.Time { return cur }
	t.Cleanup(func() { now = old })
	return func(n time.Time) { cur = n }
}

func day(d int) time.Time  { return time.Date(2026, 12, d, 9, 0, 0, 0, time.Local) }
func hour(h int) time.Time { return time.Date(2026, 12, 20, h, 30, 0, 0, time.Local) }

func names(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func touch(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func eq(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("files = %v, want %v", got, want)
	}
}

// 옵션이 없으면 날짜가 바뀌어도 열 때의 파일 하나에 계속 쓰고, 아무것도 지우지 않는다.
func TestFileWriterDefaultNeverSplitsNorDeletes(t *testing.T) {
	set := setNow(t, day(1))
	dir := t.TempDir()
	for d := 2; d <= 9; d++ {
		touch(t, dir, fmt.Sprintf("app-202612%02d.log", d))
	}
	w, err := OpenFile(dir, "app")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for d := 1; d <= 5; d++ {
		set(day(d))
		w.Write([]byte(strings.Repeat("x", 1000) + "\n"))
	}
	if filepath.Base(w.Path()) != "app-20261201.log" {
		t.Fatalf("path = %q", w.Path())
	}
	if got := names(t, dir); len(got) != 9 {
		t.Fatalf("files = %v", got)
	}
	b, _ := os.ReadFile(w.Path())
	if len(b) != 5*1001 {
		t.Fatalf("size = %d", len(b))
	}
}

func TestFileWriterDailyRotation(t *testing.T) {
	set := setNow(t, day(1))
	dir := t.TempDir()
	w, err := OpenFile(dir, "svc", WithRotation(RotateDaily))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.Write([]byte("a\n"))
	set(day(1).Add(5 * time.Hour)) // 같은 날 : 그대로
	w.Write([]byte("b\n"))
	set(day(2))
	w.Write([]byte("c\n"))
	eq(t, names(t, dir), []string{"svc-20261201.log", "svc-20261202.log"})
	if filepath.Base(w.Path()) != "svc-20261202.log" {
		t.Fatalf("path = %q", w.Path())
	}
	b, _ := os.ReadFile(filepath.Join(dir, "svc-20261201.log"))
	if string(b) != "a\nb\n" {
		t.Fatalf("first file = %q", b)
	}
}

func TestFileWriterHourlyRotation(t *testing.T) {
	set := setNow(t, hour(8))
	dir := t.TempDir()
	w, err := OpenFile(dir, "svc", WithRotation(RotateHourly))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.Write([]byte("a\n"))
	set(hour(9))
	w.Write([]byte("b\n"))
	set(hour(9).Add(10 * time.Minute))
	w.Write([]byte("c\n"))
	eq(t, names(t, dir), []string{"svc-20261220-08.log", "svc-20261220-09.log"})
}

func TestFileWriterMaxSizeSplitsWithSequence(t *testing.T) {
	setNow(t, day(1))
	dir := t.TempDir()
	w, err := OpenFile(dir, "svc", WithMaxSize(100))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	line := strings.Repeat("x", 39) + "\n" // 40 바이트
	for range 7 {
		w.Write([]byte(line))
	}
	// 100 바이트 상한에 40 바이트 줄은 파일마다 2 개. 7 줄이면 4 파일.
	eq(t, names(t, dir), []string{"svc-20261201.1.log", "svc-20261201.2.log", "svc-20261201.3.log", "svc-20261201.log"})
	for _, n := range names(t, dir) {
		st, _ := os.Stat(filepath.Join(dir, n))
		if st.Size() > 100 {
			t.Fatalf("%s size %d > 100", n, st.Size())
		}
	}
	if filepath.Base(w.Path()) != "svc-20261201.3.log" {
		t.Fatalf("path = %q", w.Path())
	}
}

// 한 줄이 상한보다 커도 줄은 나누지 않고, 그 줄만 담은 파일이 된다.
func TestFileWriterOversizedLineIsNotSplit(t *testing.T) {
	setNow(t, day(1))
	dir := t.TempDir()
	w, err := OpenFile(dir, "svc", WithMaxSize(10))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	big := strings.Repeat("y", 50) + "\n"
	w.Write([]byte(big)) // 빈 파일에는 그대로 쓴다
	w.Write([]byte("s\n"))
	w.Write([]byte(big))
	b0, _ := os.ReadFile(filepath.Join(dir, "svc-20261201.log"))
	b1, _ := os.ReadFile(filepath.Join(dir, "svc-20261201.1.log"))
	b2, _ := os.ReadFile(filepath.Join(dir, "svc-20261201.2.log"))
	if string(b0) != big || string(b1) != "s\n" || string(b2) != big {
		t.Fatalf("contents: %q %q %q", b0, b1, b2)
	}
}

// 다시 열면 가장 큰 번호의 파일에 이어 쓰고, 그 파일이 이미 가득 찼으면 다음 번호로 시작한다.
func TestFileWriterReopenContinuesLastSequence(t *testing.T) {
	setNow(t, day(1))
	dir := t.TempDir()
	opts := []FileOption{WithMaxSize(100)}
	w, _ := OpenFile(dir, "svc", opts...)
	for range 3 {
		w.Write([]byte(strings.Repeat("x", 39) + "\n")) // .log 에 2 줄(80), .1.log 에 1 줄(40)
	}
	w.Close()

	w2, err := OpenFile(dir, "svc", opts...)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(w2.Path()) != "svc-20261201.1.log" {
		t.Fatalf("reopen path = %q", w2.Path())
	}
	w2.Write([]byte(strings.Repeat("x", 39) + "\n")) // 80
	w2.Close()

	w3, err := OpenFile(dir, "svc", WithMaxSize(80)) // 상한이 줄어 이미 가득 찬 상태
	if err != nil {
		t.Fatal(err)
	}
	defer w3.Close()
	if filepath.Base(w3.Path()) != "svc-20261201.2.log" {
		t.Fatalf("full file must move on: %q", w3.Path())
	}
}

func TestFileWriterMaxFilesPrunesOldestOfSamePrefixOnly(t *testing.T) {
	set := setNow(t, day(10))
	dir := t.TempDir()
	for _, n := range []string{
		"svc-20261201.log", "svc-20261202.log", "svc-20261203.log", "svc-20261203.1.log", // 같은 prefix
		"svc-api-20261201.log", // 다른 prefix
		"svcx-20261201.log",    // 다른 prefix
		"other-20261201.log",   // 다른 prefix
		"svc-20261201.log.gz",  // 이름 규칙 밖
		"svc-notes.log",        // 이름 규칙 밖
	} {
		touch(t, dir, n)
	}
	if err := os.Mkdir(filepath.Join(dir, "svc-20261101.log"), 0o755); err != nil { // 디렉토리는 건드리지 않는다
		t.Fatal(err)
	}

	w, err := OpenFile(dir, "svc", WithRotation(RotateDaily), WithMaxFiles(3))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	// 열 때 정리 : svc 파일 4 개 + 현재 파일(20261210) = 5 개 중 가장 오래된 2 개를 지운다.
	eq(t, names(t, dir), []string{
		"other-20261201.log", "svc-20261101.log", "svc-20261201.log.gz", "svc-20261203.1.log", "svc-20261203.log",
		"svc-20261210.log", "svc-api-20261201.log", "svc-notes.log", "svcx-20261201.log",
	})

	// 새 파일로 넘어갈 때도 정리한다.
	set(day(11))
	w.Write([]byte("a\n"))
	eq(t, names(t, dir), []string{
		"other-20261201.log", "svc-20261101.log", "svc-20261201.log.gz", "svc-20261203.1.log",
		"svc-20261210.log", "svc-20261211.log", "svc-api-20261201.log", "svc-notes.log", "svcx-20261201.log",
	})
}

// 주기, 크기, 개수를 함께 쓰면 하루 동안 요청이 몰려도 디스크 사용량이 개수 x 크기를 넘지 않는다.
func TestFileWriterCombinedLimitsDiskUse(t *testing.T) {
	set := setNow(t, day(1))
	dir := t.TempDir()
	const maxSize, maxFiles = 200, 4
	w, err := OpenFile(dir, "svc", WithRotation(RotateDaily), WithMaxSize(maxSize), WithMaxFiles(maxFiles))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	line := []byte(strings.Repeat("x", 49) + "\n") // 50 바이트
	for d := 1; d <= 5; d++ {
		set(day(d))
		for range 30 { // 하루에 1500 바이트 -> 8 파일
			w.Write(line)
		}
		var total int64
		files := names(t, dir)
		if len(files) > maxFiles {
			t.Fatalf("day %d: %d files > %d: %v", d, len(files), maxFiles, files)
		}
		for _, n := range files {
			st, _ := os.Stat(filepath.Join(dir, n))
			if st.Size() > maxSize {
				t.Fatalf("%s size %d > %d", n, st.Size(), maxSize)
			}
			total += st.Size()
		}
		if total > maxSize*maxFiles {
			t.Fatalf("day %d: total %d > %d", d, total, maxSize*maxFiles)
		}
	}
	// 남은 파일은 가장 최근 것이다.
	for _, n := range names(t, dir) {
		if !strings.HasPrefix(n, "svc-20261205") {
			t.Fatalf("old file kept: %s", n)
		}
	}
}

func TestFileWriterConcurrentWritesKeepEveryLine(t *testing.T) {
	setNow(t, day(1))
	dir := t.TempDir()
	w, err := OpenFile(dir, "svc", WithMaxSize(500))
	if err != nil {
		t.Fatal(err)
	}
	const goroutines, perG = 8, 200
	var wg sync.WaitGroup
	for g := range goroutines {
		wg.Go(func() {
			for i := range perG {
				w.Write([]byte(fmt.Sprintf("g%d-%04d\n", g, i))) // 9 바이트 (g0-0000\n)
			}
		})
	}
	wg.Wait()
	w.Close()

	lines := 0
	for _, n := range names(t, dir) {
		b, _ := os.ReadFile(filepath.Join(dir, n))
		if len(b) > 500 {
			t.Fatalf("%s size %d > 500", n, len(b))
		}
		lines += strings.Count(string(b), "\n")
	}
	if lines != goroutines*perG {
		t.Fatalf("lines = %d, want %d", lines, goroutines*perG)
	}
}

func TestOpenFileOptionErrors(t *testing.T) {
	dir := t.TempDir()
	for name, opt := range map[string]FileOption{
		"rotation": WithRotation("weekly"),
		"files":    WithMaxFiles(-1),
		"size":     WithMaxSize(-1),
	} {
		if w, err := OpenFile(dir, "x", opt); err == nil {
			w.Close()
			t.Fatalf("%s: want error", name)
		}
	}
	if got := names(t, dir); len(got) != 0 {
		t.Fatalf("files created on error: %v", got)
	}
}

func TestParseRotation(t *testing.T) {
	for in, want := range map[string]Rotation{"": RotateNone, "none": RotateNone, " Daily ": RotateDaily, "HOURLY": RotateHourly} {
		if got, err := ParseRotation(in); err != nil || got != want {
			t.Fatalf("ParseRotation(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := ParseRotation("weekly"); err == nil {
		t.Fatal("want error")
	}
}

// 새 파일을 열지 못해도 로그는 쓰던 파일에 계속 쓴다.
func TestFileWriterKeepsWritingWhenRotationFails(t *testing.T) {
	set := setNow(t, day(1))
	dir := filepath.Join(t.TempDir(), "logs")
	w, err := OpenFile(dir, "svc", WithRotation(RotateDaily))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.Write([]byte("a\n"))
	if err := os.RemoveAll(dir); err != nil { // 새 파일을 만들 디렉토리가 없어진다.
		t.Fatal(err)
	}
	set(day(2))
	if n, err := w.Write([]byte("b\n")); err != nil || n != 2 {
		t.Fatalf("write = %d, %v", n, err)
	}
	if filepath.Base(w.Path()) != "svc-20261201.log" {
		t.Fatalf("path = %q", w.Path())
	}
	// 디렉토리가 돌아오면 다음 쓰기에서 새 파일로 넘어간다.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("c\n"))
	if filepath.Base(w.Path()) != "svc-20261202.log" {
		t.Fatalf("path after recovery = %q", w.Path())
	}
}
