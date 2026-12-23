package dbs

import (
	"database/sql"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	timeType    = reflect.TypeFor[time.Time]()
	scannerType = reflect.TypeFor[sql.Scanner]()
	rowType     = reflect.TypeFor[Row]()
)

// fieldInfo : 매핑 대상 필드
type fieldInfo struct {
	index []int
	typ   reflect.Type
}

// structPlan : struct 타입의 매핑 계획. 타입 단위로 한 번 만들어 캐시한다.
type structPlan struct {
	byName map[string]fieldInfo // 소문자 이름 → 필드
}

var planCache sync.Map // reflect.Type → *structPlan

// planFor : 필드 이름은 db 태그이며 없으면 필드 이름이다. 비교는 대소문자를 구분하지 않는다. "-" 이면 건너뛴다.
// 태그가 없는 임베디드 구조체는 펼친다.
func planFor(t reflect.Type) *structPlan {
	if p, ok := planCache.Load(t); ok {
		return p.(*structPlan)
	}
	p := &structPlan{byName: map[string]fieldInfo{}}
	collectFields(p, t, nil, map[reflect.Type]bool{})
	actual, _ := planCache.LoadOrStore(t, p)
	return actual.(*structPlan)
}

func collectFields(p *structPlan, t reflect.Type, prefix []int, seen map[reflect.Type]bool) {
	if seen[t] {
		return
	}
	seen[t] = true
	defer delete(seen, t)

	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag, hasTag := f.Tag.Lookup("db")
		if tag == "-" {
			continue
		}
		idx := append(append([]int(nil), prefix...), i)

		if f.Anonymous && !hasTag {
			ft := f.Type
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct && !isLeafStruct(ft) {
				collectFields(p, ft, idx, seen)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		name := tag
		if i := strings.IndexByte(name, ','); i >= 0 {
			name = name[:i]
		}
		if name == "" {
			name = f.Name
		}
		key := strings.ToLower(name)
		if _, dup := p.byName[key]; dup { // 얕은(먼저 만난) 필드가 우선
			continue
		}
		p.byName[key] = fieldInfo{index: idx, typ: f.Type}
	}
}

// isLeafStruct : 하나의 값으로 다루는 struct (time.Time, sql.Scanner 구현)
func isLeafStruct(t reflect.Type) bool {
	return t == timeType || reflect.PointerTo(t).Implements(scannerType)
}

// fieldByIndexAlloc : 필드를 찾되 nil 임베디드 포인터는 만든다.
func fieldByIndexAlloc(v reflect.Value, index []int) reflect.Value {
	for i, x := range index {
		if i > 0 && v.Kind() == reflect.Pointer {
			if v.IsNil() {
				v.Set(reflect.New(v.Type().Elem()))
			}
			v = v.Elem()
		}
		v = v.Field(x)
	}
	return v
}

// ---------------------------------------------------------------------------
// 결과 행 읽기
// ---------------------------------------------------------------------------

type targetKind int

const (
	kindStruct targetKind = iota
	kindRow
	kindValue
)

// rowScanner : 결과 행을 T 로 읽는다. 컬럼은 한 번 해석하고 행마다 재사용한다.
type rowScanner[T any] struct {
	rows *sql.Rows
	kind targetKind
	cols []string
	raw  []any
	ptrs []any
	dest []fieldInfo // kindStruct : 컬럼별 필드 (index 가 nil 이면 무시)
	typ  reflect.Type
}

func newRowScanner[T any](rows *sql.Rows, ignoreUnmapped bool) (*rowScanner[T], error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	typ := reflect.TypeFor[T]()
	s := &rowScanner[T]{rows: rows, cols: cols, typ: typ, raw: make([]any, len(cols)), ptrs: make([]any, len(cols))}
	for i := range s.raw {
		s.ptrs[i] = &s.raw[i]
	}

	switch {
	case typ == rowType:
		s.kind = kindRow
	case typ.Kind() == reflect.Struct && !isLeafStruct(typ):
		s.kind = kindStruct
		plan := planFor(typ)
		s.dest = make([]fieldInfo, len(cols))
		for i, c := range cols {
			f, ok := plan.byName[strings.ToLower(c)]
			if !ok {
				if !ignoreUnmapped {
					return nil, fmt.Errorf("%w: %s", ErrUnmappedColumn, c)
				}
				continue
			}
			s.dest[i] = f
		}
	default:
		s.kind = kindValue
		if len(cols) != 1 {
			return nil, fmt.Errorf("dbs: single value result needs exactly one column, got %d", len(cols))
		}
	}
	return s, nil
}

// scan : 현재 행을 T 로 읽는다.
func (s *rowScanner[T]) scan() (T, error) {
	var out T
	if err := s.rows.Scan(s.ptrs...); err != nil {
		return out, err
	}

	switch s.kind {
	case kindRow:
		m := make(Row, len(s.cols))
		for i, c := range s.cols {
			if b, ok := s.raw[i].([]byte); ok {
				m[c] = string(b)
			} else {
				m[c] = s.raw[i]
			}
		}
		return any(m).(T), nil

	case kindStruct:
		v := reflect.ValueOf(&out).Elem()
		for i, f := range s.dest {
			if f.index == nil {
				continue
			}
			if err := assign(fieldByIndexAlloc(v, f.index), s.raw[i]); err != nil {
				return out, fmt.Errorf("column %s: %w", s.cols[i], err)
			}
		}
		return out, nil

	default:
		if err := assign(reflect.ValueOf(&out).Elem(), s.raw[0]); err != nil {
			return out, fmt.Errorf("column %s: %w", s.cols[0], err)
		}
		return out, nil
	}
}

// ---------------------------------------------------------------------------
// 값 변환
// ---------------------------------------------------------------------------

// assign : 드라이버가 준 값(nil, int64, float64, bool, []byte, string, time.Time)을 dst 에 변환하여 담는다.
// NULL 은 값 타입이면 제로 값, 포인터이면 nil 이다. sql.Scanner 구현 타입은 그 규칙을 따른다.
func assign(dst reflect.Value, src any) error {
	if dst.CanAddr() && dst.Addr().Type().Implements(scannerType) {
		return dst.Addr().Interface().(sql.Scanner).Scan(src)
	}

	if src == nil {
		dst.SetZero()
		return nil
	}

	switch dst.Kind() {
	case reflect.Pointer:
		n := reflect.New(dst.Type().Elem())
		if err := assign(n.Elem(), src); err != nil {
			return err
		}
		dst.Set(n)
		return nil

	case reflect.Interface:
		if b, ok := src.([]byte); ok {
			src = string(b)
		}
		sv := reflect.ValueOf(src)
		if !sv.Type().AssignableTo(dst.Type()) {
			return convErr(src, dst)
		}
		dst.Set(sv)
		return nil

	case reflect.String:
		switch x := src.(type) {
		case string:
			dst.SetString(x)
		case []byte:
			dst.SetString(string(x))
		case int64:
			dst.SetString(strconv.FormatInt(x, 10))
		case float64:
			dst.SetString(strconv.FormatFloat(x, 'g', -1, 64))
		case bool:
			dst.SetString(strconv.FormatBool(x))
		case time.Time:
			dst.SetString(x.Format(time.RFC3339Nano))
		default:
			return convErr(src, dst)
		}
		return nil

	case reflect.Bool:
		switch x := src.(type) {
		case bool:
			dst.SetBool(x)
		case int64:
			if x != 0 && x != 1 {
				return convErr(src, dst)
			}
			dst.SetBool(x == 1)
		case string, []byte:
			b, err := strconv.ParseBool(strings.TrimSpace(asString(x)))
			if err != nil {
				return convErr(src, dst)
			}
			dst.SetBool(b)
		default:
			return convErr(src, dst)
		}
		return nil

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		var n int64
		switch x := src.(type) {
		case int64:
			n = x
		case float64:
			if x != float64(int64(x)) {
				return convErr(src, dst)
			}
			n = int64(x)
		case bool:
			if x {
				n = 1
			}
		case string, []byte:
			v, err := strconv.ParseInt(strings.TrimSpace(asString(x)), 10, 64)
			if err != nil {
				return convErr(src, dst)
			}
			n = v
		default:
			return convErr(src, dst)
		}
		if dst.OverflowInt(n) {
			return convErr(src, dst)
		}
		dst.SetInt(n)
		return nil

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		var n uint64
		switch x := src.(type) {
		case int64:
			if x < 0 {
				return convErr(src, dst)
			}
			n = uint64(x)
		case float64:
			if x < 0 || x != float64(uint64(x)) {
				return convErr(src, dst)
			}
			n = uint64(x)
		case bool:
			if x {
				n = 1
			}
		case string, []byte:
			v, err := strconv.ParseUint(strings.TrimSpace(asString(x)), 10, 64)
			if err != nil {
				return convErr(src, dst)
			}
			n = v
		default:
			return convErr(src, dst)
		}
		if dst.OverflowUint(n) {
			return convErr(src, dst)
		}
		dst.SetUint(n)
		return nil

	case reflect.Float32, reflect.Float64:
		var f float64
		switch x := src.(type) {
		case float64:
			f = x
		case int64:
			f = float64(x)
		case string, []byte:
			v, err := strconv.ParseFloat(strings.TrimSpace(asString(x)), 64)
			if err != nil {
				return convErr(src, dst)
			}
			f = v
		default:
			return convErr(src, dst)
		}
		if dst.OverflowFloat(f) {
			return convErr(src, dst)
		}
		dst.SetFloat(f)
		return nil

	case reflect.Slice:
		if dst.Type().Elem().Kind() == reflect.Uint8 {
			switch x := src.(type) {
			case []byte:
				// *any 로 Scan 한 []byte 는 database/sql 이 이미 복사한 값이라 드라이버 버퍼와 공유하지 않는다. 다시 복사하지 않는다.
				dst.SetBytes(x)
			case string:
				dst.SetBytes([]byte(x))
			default:
				return convErr(src, dst)
			}
			return nil
		}

	case reflect.Struct:
		if dst.Type() == timeType {
			switch x := src.(type) {
			case time.Time:
				dst.Set(reflect.ValueOf(x))
				return nil
			case string, []byte:
				t, err := parseTime(strings.TrimSpace(asString(x)))
				if err != nil {
					return convErr(src, dst)
				}
				dst.Set(reflect.ValueOf(t))
				return nil
			}
		}
	}
	return convErr(src, dst)
}

func asString(v any) string {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return v.(string)
}

var timeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02",
}

func parseTime(s string) (time.Time, error) {
	for _, l := range timeLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unsupported time format")
}

func convErr(src any, dst reflect.Value) error {
	return fmt.Errorf("cannot convert %T to %s", src, dst.Type())
}
