package apps

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joho/godotenv"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/rcnd-labs/rcnd-go/logs"
)

// custFlag : 애플리케이션에서 등록한 사용자 정의 커맨드라인 flag 정보
type custFlag struct {
	flagType    FlagType
	flagName    string
	flagDefault any
	flagDesc    string
	confKey     string
	hidden      bool // true 면 도움말(usage)에 표시하지 않는다. flag 자체는 등록되어 값을 받는다.
}

// custEnv : 환경변수(envKey)와 설정 키(confKey)의 매핑 정보
type custEnv struct {
	confKey string
	envKey  string
	envDesc string
}

// BaseAppConf : 모든 애플리케이션이 공통으로 사용하는 기본 설정
type BaseAppConf struct {
	AppID       string    `json:"app_id" yaml:"app_id"`
	Stage       StageType `json:"stage" yaml:"stage"`
	InstanceID  string    `json:"instance_id" yaml:"instance_id"`
	ConfigPath  string    `json:"config_path"`
	ConfigName  string    `json:"config_name"`
	LicenseKey  string    `json:"license_key" yaml:"license_key"`
	ConsoleLog  bool      `json:"console_log" yaml:"console_log"`
	Verbose     bool      `json:"verbose" yaml:"verbose"`
	LogBasePath string    `json:"log_base_path" yaml:"log_base_path"`
	LogPrefix   string    `json:"log_prefix" yaml:"log_prefix"`

	// 파일 로그 분할과 보관 (log_rotate, log_max_files, log_max_size). 모두 기본값이면 분할하지 않고 지우지 않는다.
	LogRotate   logs.Rotation `json:"log_rotate" yaml:"log_rotate"`       // none(기본), daily, hourly
	LogMaxFiles int           `json:"log_max_files" yaml:"log_max_files"` // 보관할 파일 개수 상한. 0 은 제한 없음
	LogMaxSize  int64         `json:"log_max_size" yaml:"log_max_size"`   // 파일 하나의 최대 바이트. 0 은 제한 없음

	// ShutdownTimeout : Finalizer 전체가 공유하는 마감 (shutdown_timeout)
	ShutdownTimeout time.Duration `json:"shutdown_timeout" yaml:"shutdown_timeout"`
}

// parseLogFileConf : 파일 로그 분할과 보관 설정(log_rotate, log_max_files, log_max_size)을 해석한다.
// 값이 없으면 분할하지 않고(none) 개수와 크기를 제한하지 않는다. 잘못된 값은 오류.
func parseLogFileConf() (rotate logs.Rotation, maxFiles int, maxSize int64, err error) {
	rotate, err = logs.ParseRotation(GetConfStr("log_rotate", ""))
	if err != nil {
		return logs.RotateNone, 0, 0, fmt.Errorf("apps: invalid log_rotate %q: want none, daily or hourly", GetConfStr("log_rotate", ""))
	}

	s := strings.TrimSpace(GetConfStr("log_max_files", "0"))
	maxFiles, err = strconv.Atoi(s)
	if err != nil || maxFiles < 0 {
		return logs.RotateNone, 0, 0, fmt.Errorf("apps: invalid log_max_files %q: want an integer >= 0", s)
	}

	s = GetConfStr("log_max_size", "0")
	maxSize, err = parseSize(s)
	if err != nil {
		return logs.RotateNone, 0, 0, fmt.Errorf("apps: invalid log_max_size %q: %w", s, err)
	}
	return rotate, maxFiles, maxSize, nil
}

// parseSize : "100MB", "512k", "1GiB", "1048576" 같은 크기를 바이트로 바꾼다. 정수만 받고 단위는 1024 배수이다.
// 단위는 B, K, M, G(뒤에 B 또는 iB 가 붙어도 된다)이며 대소문자를 구분하지 않는다. 음수는 오류.
func parseSize(s string) (int64, error) {
	t := strings.ToLower(strings.TrimSpace(s))
	if t == "" {
		return 0, nil
	}
	mult := int64(1)
	for _, u := range []struct {
		suffix string
		mult   int64
	}{{"gib", 1 << 30}, {"mib", 1 << 20}, {"kib", 1 << 10}, {"gb", 1 << 30}, {"mb", 1 << 20}, {"kb", 1 << 10}, {"g", 1 << 30}, {"m", 1 << 20}, {"k", 1 << 10}, {"b", 1}} {
		if before, ok := strings.CutSuffix(t, u.suffix); ok {
			t = strings.TrimSpace(before)
			mult = u.mult
			break
		}
	}
	n, err := strconv.ParseInt(t, 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("want a size like 100MB, 512KB or a byte count")
	}
	if n > math.MaxInt64/mult {
		return 0, errors.New("too large")
	}
	return n * mult, nil
}

// GetBaseAppConf : viper 에 로드된 설정에서 공통 기본 설정을 읽어 반환 (값이 없으면 기본값 사용)
func GetBaseAppConf() *BaseAppConf {
	ret := &BaseAppConf{}

	ret.AppID = GetConfStr("app_id", "")
	ret.Stage = StageType(GetConfStr("stage", "local"))
	ret.InstanceID = GetConfStr("instance_id", "")
	ret.ConfigPath = GetConfStr("config_path", "")
	ret.ConfigName = GetConfStr("config_name", "")
	ret.LicenseKey = GetConfStr("license_key", "")
	ret.ConsoleLog = GetConfBool("console_log", true)
	ret.Verbose = GetConfBool("verbose", false)
	ret.LogBasePath = GetConfStr("log_base_path", "")
	ret.LogPrefix = GetConfStr("log_prefix", "")
	if rot, files, size, err := parseLogFileConf(); err == nil {
		ret.LogRotate, ret.LogMaxFiles, ret.LogMaxSize = rot, files, size
	} else {
		ret.LogRotate = logs.RotateNone // 잘못된 값은 CreateAndRun 이 시작 단계에서 오류로 중단한다
	}
	if d, err := parseShutdownTimeout(GetConfStr("shutdown_timeout", "")); err == nil {
		ret.ShutdownTimeout = d
	} else {
		ret.ShutdownTimeout = DefaultShutdownTimeout // 잘못된 값은 CreateAndRun 이 시작 단계에서 오류로 중단한다
	}

	return ret
}

// initEnv : 환경변수 초기화 (.env 파일이 존재하지 않는다면 무시)
func (v *appSvc) initEnv() error {
	var err error

	// check .env file, 파일이 존재하지 않는 경우는 에러처리 없이 그냥 반환
	// 다른 에러는 godotenv.Load() 에서 다시 처리하도록 유지함
	if _, err = os.Stat(".env"); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}

	// dotenv file 처리를 위한 패키지 초기화
	if err = godotenv.Load(); err != nil {
		fmt.Fprintf(os.Stderr, "fail to load .env file\n")
	}

	return err
}

// activeFlags : 현재 실행에서 pflag 에 등록되는 flag 목록 (공통 flag + 선택된 서브커맨드의 flag)
func (v *appSvc) activeFlags() []*custFlag {
	if v.activeCmd == nil {
		return v.custFlags
	}

	flags := make([]*custFlag, 0, len(v.custFlags)+len(v.activeCmd.custFlags))
	flags = append(flags, v.custFlags...)
	flags = append(flags, v.activeCmd.custFlags...)

	return flags
}

// selectCommand : 커맨드라인의 첫 인자로 서브커맨드를 선택
//   - 서브커맨드가 등록되지 않았거나, 인자가 없거나, 첫 인자가 '-' 로 시작하면(--version, --help 등) 선택하지 않고 nil 을 반환
//   - 첫 인자가 등록된 서브커맨드 이름이면 activeCmd 로 지정
//   - 그 외에는 알 수 없는 서브커맨드인 경우 에러 반환 (flag 파싱 전에 중단하여 엉뚱한 flag 오류를 막음)
func (v *appSvc) selectCommand(args []string) error {
	v.activeCmd = nil

	if len(v.commands) == 0 || len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return nil
	}

	for _, c := range v.commands {
		if c.name == args[0] {
			v.activeCmd = c
			return nil
		}
	}

	return fmt.Errorf("unknown command %q", args[0])
}

// initFlags : 사용자 정의 flag 를 pflag 에 등록하고 커맨드라인 인자를 파싱
// 서브커맨드가 선택된 경우 해당 서브커맨드의 flag 도 등록한다. flag 정의 오류(기본값 타입 불일치 등)는 error 로 반환한다.
func (v *appSvc) initFlags() error {
	if v.custFlags == nil {
		v.custFlags = []*custFlag{}
	}

	// 서브커맨드 선택
	args := v.cmdArgs()
	if err := v.selectCommand(args); err != nil {
		return NewExitError(ExitCodeUsage, err)
	}

	// 호출마다 새 FlagSet 을 쓴다. 전역 pflag.CommandLine 에 계속 등록하면 같은 프로세스에서 다시 초기화할 때
	// "flag redefined" 로 패닉이 난다. (테스트에서 CreateAndRun 을 여러 번 부르는 경우)
	fs := pflag.NewFlagSet(os.Args[0], pflag.ExitOnError)
	fs.Usage = func() { pflag.Usage() }
	pflag.CommandLine = fs

	for _, custFlag := range v.activeFlags() {
		switch custFlag.flagType {
		case FlagTypeString:
			strDefVal, ok := custFlag.flagDefault.(string)
			if !ok {
				return fmt.Errorf("apps: flag --%s default must be string, got %T", custFlag.flagName, custFlag.flagDefault)
			}
			fs.String(custFlag.flagName, strDefVal, custFlag.flagDesc)
		case FlagTypeBool:
			boolDefVal, ok := custFlag.flagDefault.(bool)
			if !ok {
				return fmt.Errorf("apps: flag --%s default must be bool, got %T", custFlag.flagName, custFlag.flagDefault)
			}
			fs.Bool(custFlag.flagName, boolDefVal, custFlag.flagDesc)
		default:
			return fmt.Errorf("apps: flag --%s has unknown type %q", custFlag.flagName, custFlag.flagType)
		}
	}

	// 숨김 flag 는 pflag 의 기본 도움말(PrintDefaults)에서도 감춘다.
	for _, custFlag := range v.activeFlags() {
		if custFlag.hidden {
			_ = fs.MarkHidden(custFlag.flagName)
		}
	}

	// 표준 라이브러리 flag (go test 등에서 등록된 flag 포함) 를 pflag 에 통합
	fs.AddGoFlagSet(flag.CommandLine)
	if v.usage != nil {
		pflag.Usage = v.usage
	} else if len(v.commands) > 0 {
		// 서브커맨드가 있으면 기본 usage 를 서브커맨드 형식으로
		pflag.Usage = v.commandUsage
	}
	// pflag.Parse() 는 os.Args 를 쓰므로 직접 파싱한다. (CommandLine 은 ExitOnError 이므로 알 수 없는 flag 는 종료 코드 2 로 끝난다)
	_ = fs.Parse(args)

	return nil
}

// commandUsage : 서브커맨드가 등록된 앱의 기본 usage (stderr)
//   - 서브커맨드 미선택 : "Usage: app <command> [flags]" + 서브커맨드 목록 + 공통 flag
//   - 서브커맨드 선택됨 : "Usage: app <command> [flags]" + 설명 + 공통/서브커맨드 flag
func (v *appSvc) commandUsage() {
	out := os.Stderr

	if v.activeCmd == nil {
		fmt.Fprintf(out, "Usage: %s <command> [flags]\n\nCommands:\n%s\nFlags:\n%s\n", v.appName, UsageCommands(), UsageFlags())
		fmt.Fprintf(out, "Use \"%s <command> --help\" for more information about a command.\n", v.appName)
		return
	}

	// --version 은 서브커맨드 없이 쓰는 앱 전체 flag 이므로 서브커맨드 도움말에는 표시하지 않는다. (동작은 그대로)
	fmt.Fprintf(out, "Usage: %s %s [flags]\n\n%s\n\nFlags:\n%s", v.appName, v.activeCmd.name, v.activeCmd.desc, usageFlags("version"))
}

// conf : 설정을 담은 viper 인스턴스.
// 한 번 공개한 인스턴스는 바꾸지 않고(MergeConfig 제외), 다시 읽을 때는 새 인스턴스를 만들어 통째로 교체한다.
// 그래서 읽는 쪽은 잠금 없이 conf() 로 얻은 인스턴스를 쓰면 된다.
var (
	conf     atomic.Pointer[viper.Viper]
	reloadMu sync.Mutex // ReloadConf 끼리 직렬화
)

func init() {
	conf.Store(viper.New())
}

// cfg : 현재 설정 인스턴스
func cfg() *viper.Viper {
	return conf.Load()
}

// buildViper : 설정을 새 viper 인스턴스에 처음부터 구성한다.
// 우선순위는 환경변수 > 지정한 flag > 설정 파일 > 기본값 이다.
//   - 기본값 : flag 의 기본값 (SetDefault)
//   - 설정 파일 : 읽지 못하면 오류. configRequired 가 false 일 때 파일이 없는 경우만 무시한다.
//   - 지정한 flag : 커맨드라인에 실제로 쓴 flag(Changed) 만 반영한다. 쓰지 않은 flag 의 기본값은 설정 파일을 덮지 않는다.
//   - 환경변수 : 등록한 환경변수(custEnvs) 와 설정 키 이름의 대문자 환경변수(AutomaticEnv)
func buildViper(fs *pflag.FlagSet, flags []*custFlag, envs []*custEnv, instanceID string, configRequired bool) (*viper.Viper, error) {
	vp := viper.New()

	// flag 에 config_path, config_name 이 우선
	configPath := fs.Lookup("configPath").Value.String()
	configName := fs.Lookup("configName").Value.String()

	vp.AddConfigPath(configPath)
	vp.SetConfigName(configName)
	vp.AutomaticEnv()

	// read config file
	if err := vp.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		// config file 이 발견되지 않았지만, 필수사항이 아니라면 무시
		if !(errors.As(err, &notFound) && !configRequired) {
			return nil, fmt.Errorf("fail to read config: %w", err)
		}
	}

	// flags 항목을 수동으로 viper 에 등록 (flag 를 BindPFlag 하지 않는 이유는 지정하지 않은 flag 를 구분하기 위함)
	// pflag 에 등록된 flag(공통 + 선택된 서브커맨드)만 대상
	for _, item := range flags {
		vp.SetDefault(item.confKey, item.flagDefault)

		f := fs.Lookup(item.flagName)
		if f == nil || !f.Changed {
			continue
		}
		// AutomaticEnv 로 읽히는 환경변수가 있으면 flag 보다 환경변수가 우선한다.
		if os.Getenv(strings.ToUpper(item.confKey)) != "" {
			continue
		}
		vp.Set(item.confKey, f.Value.String())
	}

	// add app info
	vp.Set("instance_id", instanceID)

	// app env info
	// 값이 존재하는 환경변수만 설정 키로 덮어씀
	for _, custEnvItem := range envs {
		if envVal := os.Getenv(custEnvItem.envKey); len(envVal) > 0 {
			vp.Set(custEnvItem.confKey, envVal)
		}
	}

	return vp, nil
}

// initViper : 환경변수 > 지정한 flag > 설정 파일 > 기본값 순으로 설정을 구성
func (v *appSvc) initViper() error {
	vp, err := buildViper(pflag.CommandLine, v.activeFlags(), v.custEnvs, v.instanceID, v.configRequired)
	if err != nil {
		return err
	}
	conf.Store(vp)

	return nil
}

// ReloadConf : 설정 파일을 다시 읽어 설정 전체를 새로 구성한다. 실행 중에 설정 파일이 바뀌었을 때 쓴다.
//   - 이전 값에 덧붙이지 않고 처음부터 구성하므로 파일에서 지운 항목은 사라진다.
//   - 기동 때 지정한 flag 와 환경변수를 같은 우선순위로 다시 적용한다. (환경변수는 호출 시점의 값)
//   - 읽기에 실패하면 오류를 반환하고 기존 설정을 그대로 둔다. 재로딩에서는 설정 파일이 없는 것도 실패이다.
//   - 교체는 한 번에 일어나므로 GetConf* 를 부르는 다른 고루틴과 경합하지 않는다.
//   - MergeConfig 로 병합한 내용은 유지되지 않는다. 필요하면 재로딩 뒤에 다시 병합한다.
//   - 앱이 시작되기 전에는 오류를 반환한다.
func ReloadConf() error {
	reloadMu.Lock()
	defer reloadMu.Unlock()

	if app == nil {
		return errors.New("apps: ReloadConf: app is not initialized")
	}

	vp, err := buildViper(pflag.CommandLine, app.activeFlags(), app.custEnvs, app.instanceID, true)
	if err != nil {
		return err
	}
	conf.Store(vp)

	return nil
}

// UsageFlags : 등록된 사용자 정의 flag 의 도움말 문자열 생성 (usage 출력용)
// 서브커맨드가 선택되었으면 공통 flag 와 해당 서브커맨드의 flag 를 함께 보여준다.
// 숨김(hidden) flag 는 표시하지 않는다.
func UsageFlags() string {
	return usageFlags()
}

// usageFlags : UsageFlags 와 같고, exclude 에 이름이 있는 flag 도 표시하지 않는다.
func usageFlags(exclude ...string) string {
	//pflag.PrintDefaults()

	if app == nil {
		return ""
	}

	buf := []string{}

	for _, item := range app.activeFlags() {
		if item.hidden || slices.Contains(exclude, item.flagName) {
			continue
		}
		flag := pflag.CommandLine.Lookup(item.flagName)
		if flag == nil {
			continue
		}
		switch item.flagType {
		case FlagTypeString:
			if item.flagDefault.(string) == "" {
				buf = append(buf, fmt.Sprintf("\t--%s\tstring\t%s\n", flag.Name, flag.Usage))
			} else {
				buf = append(buf, fmt.Sprintf("\t--%s\tstring\t%s (%v)\n", flag.Name, flag.Usage, item.flagDefault))
			}
		case FlagTypeBool:
			buf = append(buf, fmt.Sprintf("\t--%s\t\t%s (%v)\n", flag.Name, flag.Usage, item.flagDefault))
		}
	}

	return strings.Join(buf, "")
}

// UsageCommands : 등록된 서브커맨드의 도움말 문자열 생성 (usage 출력용, 서브커맨드가 없으면 "")
func UsageCommands() string {
	if app == nil {
		return ""
	}

	buf := []string{}

	for _, c := range app.commands {
		buf = append(buf, fmt.Sprintf("\t%s\t%s\n", c.name, c.desc))
	}

	return strings.Join(buf, "")
}

// UsageEnvs : 등록된 사용자 정의 환경변수의 도움말 문자열 생성 (usage 출력용)
func UsageEnvs() string {
	if app == nil {
		return ""
	}

	buf := []string{}

	for _, envItem := range app.custEnvs {
		buf = append(buf, fmt.Sprintf("\t%s: %s\n", envItem.envKey, envItem.envDesc))
	}

	return strings.Join(buf, "")
}

// MergeConfig : 문자열 형태의 설정(config 포맷)을 기존 viper 설정에 병합
func MergeConfig(confStr string) error {
	if len(confStr) == 0 {
		return nil
	}

	return cfg().MergeConfig(bytes.NewBuffer([]byte(confStr)))
}

// GetConfStr : 문자열 설정값 조회 (키가 없거나 빈 문자열이면 defaultStr 반환)
func GetConfStr(key, defaultStr string) string {
	if cfg().IsSet(key) == true {
		str := cfg().GetString(key)
		if len(str) == 0 {
			return defaultStr
		}
		return str
	}
	return defaultStr
}

// GetConfStrVal : 문자열 설정값 조회 (기본값 "")
func GetConfStrVal(key string) string {
	return GetConfStr(key, "")
}

// GetConfStrs : 문자열 슬라이스 설정값 조회 (키가 없거나 비어 있으면 defaultStrs 반환)
func GetConfStrs(key string, defaultStrs []string) []string {
	if cfg().IsSet(key) == true {
		strs := cfg().GetStringSlice(key)
		if len(strs) == 0 {
			return defaultStrs
		}
		return strs
	}
	return defaultStrs
}

// GetConfStrsVal : 문자열 슬라이스 설정값 조회 (기본값 빈 슬라이스)
func GetConfStrsVal(key string) []string {
	if cfg().IsSet(key) == true {
		strs := cfg().GetStringSlice(key)
		if len(strs) == 0 {
			return []string{}
		}
		return strs
	}
	return []string{}
}

// GetConfInt : int 설정값 조회 (키가 없으면 defaultNum 반환)
func GetConfInt(key string, defaultNum int) int {
	if cfg().IsSet(key) == true {
		if strings.TrimSpace(cfg().GetString(key)) != "" {
			num := cfg().GetInt(key)
			return num
		}
	}
	return defaultNum
}

// GetConfIntVal : int 설정값 조회 (기본값 0)
func GetConfIntVal(key string) int {
	return GetConfInt(key, 0)
}

// GetConfInt64 : int64 설정값 조회 (키가 없으면 defaultNum 반환)
func GetConfInt64(key string, defaultNum int64) int64 {
	if cfg().IsSet(key) == true {
		if strings.TrimSpace(cfg().GetString(key)) != "" {
			num := cfg().GetInt64(key)
			return num
		}
	}
	return defaultNum
}

// GetConfInt64Val : int64 설정값 조회 (기본값 0)
func GetConfInt64Val(key string) int64 {
	return GetConfInt64(key, int64(0))
}

// GetConfBool : bool 설정값 조회 (키가 없으면 defaultBool 반환)
func GetConfBool(key string, defaultBool bool) bool {
	if cfg().IsSet(key) == true {
		return cfg().GetBool(key)
	}
	return defaultBool
}

// GetConfBoolVal : bool 설정값 조회 (기본값 false)
func GetConfBoolVal(key string) bool {
	return GetConfBool(key, false)
}

// GetConfMaps : map 목록 형태(YAML 의 list of map 등)의 설정값 조회
// 키가 없거나 slice 가 아니면 빈 슬라이스를 반환하며, 문자열 키를 가진 map 항목만 포함
func GetConfMaps(key string) []map[string]any {
	obj := cfg().Get(key)
	/*
		logger.Debug("app-api.rest-configs=[%v]", obj)
		if obj != nil && reflect.ValueOf(obj).Type() == reflect.Slice {
			s := reflect.ValueOf(obj)

		}
	*/
	ret := make([]map[string]any, 0)
	if obj == nil {
		return ret
	}

	switch reflect.TypeOf(obj).Kind() {
	case reflect.Slice:
		s := reflect.ValueOf(obj)
		//logger.Debug("obj is slice : len=[%d]", s.Len())

		for i := 0; i < s.Len(); i++ {
			//restConf := &models.RESTAPIConfig{}

			sliceItem := reflect.ValueOf(s.Index(i).Interface())
			//logger.Debug("obj[%d].type=[%v], [%v]", i, m.Kind(), m)

			if sliceItem.Kind() == reflect.Map {
				mapObj := map[string]any{}
				for _, key := range sliceItem.MapKeys() {
					if key.Kind() == reflect.String {
						val := sliceItem.MapIndex(key)
						//fmt.Println(key.Interface(), val.Interface())
						mapObj[key.String()] = val.Interface()
					}
				}
				ret = append(ret, mapObj)
			}

			//appConfig.AppAPI.RESTConfigs = append(appConfig.AppAPI.RESTConfigs, restConf)
		}
	}

	return ret
}

// GetConfMap : map 형태의 설정값 조회
// 키가 없거나 map 이 아니면 빈 map 을 반환하며, 문자열 키만 포함
func GetConfMap(key string) map[string]any {
	obj := cfg().Get(key)
	ret := map[string]any{}
	if obj == nil {
		return ret
	}

	if reflect.TypeOf(obj).Kind() == reflect.Map {
		mapObj := reflect.ValueOf(obj)

		for _, key := range mapObj.MapKeys() {
			if key.Kind() == reflect.String {
				val := mapObj.MapIndex(key)
				//fmt.Println(key.Interface(), val.Interface())
				ret[key.String()] = val.Interface()
			}
		}
	}

	return ret
}
