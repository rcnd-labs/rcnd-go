package apps

// 설정 우선순위(환경변수 > 지정한 flag > 설정 파일 > 기본값)와 재로딩을 검증한다.
// 비공개 함수와 전역 app 을 쓰므로 내부 테스트로 둔다. 전역 pflag.CommandLine 은 테스트마다 바꿨다가 되돌린다.

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/spf13/pflag"

	"github.com/rcnd-labs/rcnd-go/logs"
)

// confFixture : 설정 파일 디렉터리와 flag 집합을 가진 테스트 구성
type confFixture struct {
	dir   string
	fs    *pflag.FlagSet
	flags []*custFlag
}

func newConfFixture(t *testing.T, args ...string) *confFixture {
	t.Helper()

	f := &confFixture{
		dir: t.TempDir(),
		fs:  pflag.NewFlagSet("test", pflag.ContinueOnError),
	}
	f.flags = []*custFlag{
		{flagType: FlagTypeString, flagName: "configName", flagDefault: "app", confKey: "config_name"},
		{flagType: FlagTypeString, flagName: "configPath", flagDefault: f.dir, confKey: "config_path"},
		{flagType: FlagTypeString, flagName: "stage", flagDefault: "local", confKey: "stage"},
		{flagType: FlagTypeBool, flagName: "consoleLog", flagDefault: true, confKey: "console_log"},
		{flagType: FlagTypeString, flagName: "logPrefix", flagDefault: "", confKey: "log_prefix"},
	}
	for _, c := range f.flags {
		switch c.flagType {
		case FlagTypeString:
			f.fs.String(c.flagName, c.flagDefault.(string), "")
		case FlagTypeBool:
			f.fs.Bool(c.flagName, c.flagDefault.(bool), "")
		}
	}
	if err := f.fs.Parse(args); err != nil {
		t.Fatal(err)
	}

	return f
}

func (f *confFixture) writeConf(t *testing.T, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, "app.yaml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *confFixture) build(t *testing.T, required bool, envs ...*custEnv) (get func(string) string, err error) {
	t.Helper()
	vp, err := buildViper(f.fs, f.flags, envs, "inst-1", required)
	if err != nil {
		return nil, err
	}
	return vp.GetString, nil
}

func TestConfFileValuesApplyWhenFlagNotGiven(t *testing.T) {
	f := newConfFixture(t)
	f.writeConf(t, "stage: prod\nconsole_log: false\nlog_prefix: svc\nextra: x\n")

	get, err := f.build(t, true)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"stage": "prod", "console_log": "false", "log_prefix": "svc", "extra": "x", "instance_id": "inst-1"} {
		if got := get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

func TestConfDefaultWhenNoFileValueAndNoFlag(t *testing.T) {
	f := newConfFixture(t)
	f.writeConf(t, "extra: x\n")

	get, err := f.build(t, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := get("stage"); got != "local" {
		t.Errorf("stage = %q, want local", got)
	}
	if got := get("console_log"); got != "true" {
		t.Errorf("console_log = %q, want true", got)
	}
}

func TestConfGivenFlagBeatsFile(t *testing.T) {
	f := newConfFixture(t, "--stage=dev", "--consoleLog=false")
	f.writeConf(t, "stage: prod\nconsole_log: true\nlog_prefix: svc\n")

	get, err := f.build(t, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := get("stage"); got != "dev" {
		t.Errorf("stage = %q, want dev (flag)", got)
	}
	if got := get("console_log"); got != "false" {
		t.Errorf("console_log = %q, want false (flag)", got)
	}
	if got := get("log_prefix"); got != "svc" {
		t.Errorf("log_prefix = %q, want svc (file, flag not given)", got)
	}
}

func TestConfGivenFlagEqualToDefaultStillBeatsFile(t *testing.T) {
	f := newConfFixture(t, "--stage=local")
	f.writeConf(t, "stage: prod\n")

	get, err := f.build(t, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := get("stage"); got != "local" {
		t.Errorf("stage = %q, want local (explicit flag)", got)
	}
}

func TestConfEnvBeatsGivenFlag(t *testing.T) {
	f := newConfFixture(t, "--stage=dev", "--logPrefix=fromflag")
	f.writeConf(t, "stage: prod\n")

	t.Setenv("APP_STAGE", "stg")   // 등록한 환경변수
	t.Setenv("LOG_PREFIX", "auto") // 설정 키의 대문자 이름 (AutomaticEnv)

	get, err := f.build(t, true, &custEnv{confKey: "stage", envKey: "APP_STAGE"})
	if err != nil {
		t.Fatal(err)
	}
	if got := get("stage"); got != "stg" {
		t.Errorf("stage = %q, want stg (registered env)", got)
	}
	if got := get("log_prefix"); got != "auto" {
		t.Errorf("log_prefix = %q, want auto (automatic env)", got)
	}
}

func TestConfEnvBeatsFile(t *testing.T) {
	f := newConfFixture(t)
	f.writeConf(t, "stage: prod\nlog_prefix: svc\n")
	t.Setenv("STAGE", "stg")

	get, err := f.build(t, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := get("stage"); got != "stg" {
		t.Errorf("stage = %q, want stg", got)
	}
}

func TestConfMissingFile(t *testing.T) {
	f := newConfFixture(t)

	if _, err := f.build(t, true); err == nil {
		t.Error("required: want error for missing file")
	}
	get, err := f.build(t, false)
	if err != nil {
		t.Fatalf("optional: %v", err)
	}
	if got := get("stage"); got != "local" {
		t.Errorf("stage = %q, want local (default)", got)
	}
}

func TestConfBrokenFileIsError(t *testing.T) {
	f := newConfFixture(t)
	f.writeConf(t, "stage: [unterminated\n")

	for _, required := range []bool{true, false} {
		if _, err := f.build(t, required); err == nil {
			t.Errorf("required=%v: want error for broken file", required)
		}
	}
}

// withApp : 전역 app 과 pflag.CommandLine 을 테스트용으로 바꾸고, 끝나면 되돌린다. conf 도 함께 되돌린다.
func withApp(t *testing.T, f *confFixture, envs ...*custEnv) {
	t.Helper()

	prevApp, prevFS, prevConf := app, pflag.CommandLine, conf.Load()
	t.Cleanup(func() {
		app, pflag.CommandLine = prevApp, prevFS
		conf.Store(prevConf)
	})

	pflag.CommandLine = f.fs
	app = &appSvc{instanceID: "inst-1", custFlags: f.flags, custEnvs: envs, configRequired: true}
	if err := app.initViper(); err != nil {
		t.Fatal(err)
	}
}

func TestReloadConfReplacesWholeConfig(t *testing.T) {
	f := newConfFixture(t, "--logPrefix=fromflag")
	f.writeConf(t, "stage: prod\nremoved: yes\nnested:\n  a: 1\n")
	withApp(t, f)

	if got := GetConfStr("removed", ""); got != "yes" {
		t.Fatalf("before reload removed = %q", got)
	}

	f.writeConf(t, "stage: dev\nnested:\n  b: 2\nadded: new\n")
	if err := ReloadConf(); err != nil {
		t.Fatal(err)
	}

	if got := GetConfStr("stage", ""); got != "dev" {
		t.Errorf("stage = %q, want dev", got)
	}
	if got := GetConfStr("removed", "gone"); got != "gone" {
		t.Errorf("removed = %q, want gone (삭제한 항목이 남으면 안 된다)", got)
	}
	if got := GetConfStr("added", ""); got != "new" {
		t.Errorf("added = %q, want new", got)
	}
	nested := GetConfMap("nested")
	if _, ok := nested["a"]; ok || len(nested) != 1 {
		t.Errorf("nested = %v, want only b (이전 값에 덧붙이면 안 된다)", nested)
	}
	if got := GetConfStr("log_prefix", ""); got != "fromflag" {
		t.Errorf("log_prefix = %q, want fromflag (기동 때 지정한 flag 를 다시 적용)", got)
	}
	if got := GetConfStr("instance_id", ""); got != "inst-1" {
		t.Errorf("instance_id = %q, want inst-1", got)
	}
}

func TestReloadConfKeepsOldOnFailure(t *testing.T) {
	f := newConfFixture(t)
	f.writeConf(t, "stage: prod\nkeep: me\n")
	withApp(t, f)

	f.writeConf(t, "stage: [unterminated\n")
	if err := ReloadConf(); err == nil {
		t.Fatal("broken file: want error")
	}
	if got := GetConfStr("stage", ""); got != "prod" {
		t.Errorf("stage = %q, want prod (기존 설정 유지)", got)
	}
	if got := GetConfStr("keep", ""); got != "me" {
		t.Errorf("keep = %q, want me", got)
	}

	if err := os.Remove(filepath.Join(f.dir, "app.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := ReloadConf(); err == nil {
		t.Fatal("missing file: want error")
	}
	if got := GetConfStr("stage", ""); got != "prod" {
		t.Errorf("stage = %q, want prod (기존 설정 유지)", got)
	}
}

func TestReloadConfReappliesEnv(t *testing.T) {
	f := newConfFixture(t)
	f.writeConf(t, "stage: prod\n")
	t.Setenv("APP_STAGE", "stg")
	withApp(t, f, &custEnv{confKey: "stage", envKey: "APP_STAGE"})

	f.writeConf(t, "stage: dev\n")
	if err := ReloadConf(); err != nil {
		t.Fatal(err)
	}
	if got := GetConfStr("stage", ""); got != "stg" {
		t.Errorf("stage = %q, want stg (환경변수가 파일보다 우선)", got)
	}
}

func TestReloadConfWithoutApp(t *testing.T) {
	prev := app
	app = nil
	t.Cleanup(func() { app = prev })

	if err := ReloadConf(); err == nil {
		t.Error("want error before app init")
	}
}

// -race 로 실행해 재로딩과 읽기가 경합하지 않는지 본다.
func TestReloadConfConcurrentReads(t *testing.T) {
	f := newConfFixture(t)
	f.writeConf(t, "stage: prod\nlist:\n  - {a: 1}\nm: {k: v}\n")
	withApp(t, f)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_ = GetConfStr("stage", "")
					_ = GetConfBool("console_log", false)
					_ = GetConfMap("m")
					_ = GetConfMaps("list")
					_ = GetBaseAppConf()
				}
			}
		})
	}

	for range 50 {
		if err := ReloadConf(); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{
		"": 0, "0": 0, "1048576": 1 << 20, "10b": 10, "512k": 512 << 10, "512KB": 512 << 10, "2KiB": 2 << 10,
		"100MB": 100 << 20, " 100 mb ": 100 << 20, "1g": 1 << 30, "1GiB": 1 << 30, "3GB": 3 << 30,
	} {
		got, err := parseSize(in)
		if err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"abc", "-1", "-1MB", "1.5MB", "MB", "1TB", "9999999999GB"} {
		if got, err := parseSize(in); err == nil {
			t.Errorf("parseSize(%q) = %d, want error", in, got)
		}
	}
}

// 설정 파일에 정수(7)로 써도, 문자열 flag 로 받은 값("7")처럼 읽는다.
func TestLogFileConfFromFileEnvAndDefaults(t *testing.T) {
	f := newConfFixture(t)
	f.writeConf(t, "log_rotate: Daily\nlog_max_files: 7\nlog_max_size: 100MB\n")
	envs := []*custEnv{
		{"log_rotate", "APP_LOG_ROTATE", ""},
		{"log_max_files", "APP_LOG_MAX_FILES", ""},
		{"log_max_size", "APP_LOG_MAX_SIZE", ""},
	}
	withApp(t, f, envs...)

	c := GetBaseAppConf()
	if c.LogRotate != logs.RotateDaily || c.LogMaxFiles != 7 || c.LogMaxSize != 100<<20 {
		t.Fatalf("from file: %q %d %d", c.LogRotate, c.LogMaxFiles, c.LogMaxSize)
	}

	t.Setenv("APP_LOG_ROTATE", "hourly")
	t.Setenv("APP_LOG_MAX_FILES", "3")
	t.Setenv("APP_LOG_MAX_SIZE", "1GB")
	if err := ReloadConf(); err != nil {
		t.Fatal(err)
	}
	c = GetBaseAppConf()
	if c.LogRotate != logs.RotateHourly || c.LogMaxFiles != 3 || c.LogMaxSize != 1<<30 {
		t.Fatalf("env must win: %q %d %d", c.LogRotate, c.LogMaxFiles, c.LogMaxSize)
	}

	// 아무것도 지정하지 않으면 지금까지와 같다 : 분할 없음, 제한 없음
	f2 := newConfFixture(t)
	f2.writeConf(t, "stage: prod\n")
	t.Setenv("APP_LOG_ROTATE", "")
	t.Setenv("APP_LOG_MAX_FILES", "")
	t.Setenv("APP_LOG_MAX_SIZE", "")
	withApp(t, f2, envs...)
	c = GetBaseAppConf()
	if c.LogRotate != logs.RotateNone || c.LogMaxFiles != 0 || c.LogMaxSize != 0 {
		t.Fatalf("defaults: %q %d %d", c.LogRotate, c.LogMaxFiles, c.LogMaxSize)
	}
}

func TestParseLogFileConfRejectsBadValues(t *testing.T) {
	for _, body := range []string{
		"log_rotate: weekly\n",
		"log_max_files: -1\n",
		"log_max_files: many\n",
		"log_max_size: abc\n",
		"log_max_size: -5\n",
	} {
		f := newConfFixture(t)
		f.writeConf(t, body)
		withApp(t, f)
		if _, _, _, err := parseLogFileConf(); err == nil {
			t.Errorf("%q: want error", body)
		}
		// GetBaseAppConf 는 오류를 내지 않고 기본값을 돌려준다. (오류는 CreateAndRun 이 시작 단계에서 낸다)
		if c := GetBaseAppConf(); c.LogMaxFiles != 0 || c.LogMaxSize != 0 || c.LogRotate != logs.RotateNone {
			t.Errorf("%q: GetBaseAppConf = %q %d %d", body, c.LogRotate, c.LogMaxFiles, c.LogMaxSize)
		}
	}
}
