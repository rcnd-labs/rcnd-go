package dss

import (
	"encoding/json"
	"maps"

	"github.com/rcnd-labs/rcnd-go/utils"
)

type MapStore struct {
	m map[string]any
}

func NewMapStore(m map[string]any) *MapStore {
	if m == nil {
		m = map[string]any{}
	}

	return &MapStore{
		m: m,
	}
}

func NewMapStoreWithJSONStr(jsonStr string) (*MapStore, error) {
	var err error

	jsonStr = utils.String.DefaultWithTrim(jsonStr, "{}")

	tmpMap := map[string]any{}
	err = json.Unmarshal([]byte(jsonStr), &tmpMap)
	return NewMapStore(tmpMap), err
}

func NewMapStoreWithObj(obj any) (*MapStore, error) {
	return NewMapStoreWithJSONStr(utils.String.JSON(obj))
}

func NewMapStoresWithMapJSONStr(jsonStr string) ([]*MapStore, error) {
	var err error

	jsonStr = utils.String.DefaultWithTrim(jsonStr, "[]")

	tmpMaps := []map[string]any{}
	if err = json.Unmarshal([]byte(jsonStr), &tmpMaps); err != nil {
		return []*MapStore{}, err
	}

	stores := make([]*MapStore, len(tmpMaps))
	for idx, va := range tmpMaps {
		stores[idx] = NewMapStore(va)
	}
	return stores, err
}

// JSON : Store의 내용을 담은 JSON string 반환
func (v *MapStore) JSON() string {
	jsonBytes, err := v.MarshalJSON()
	if err != nil {
		return "{}"
	}
	return string(jsonBytes)
}

// Map : Store의 내용을 담은 map[string]any 객체 생성하여 반환 (최상위만 복사하는 얕은 복사)
func (v *MapStore) Map() map[string]any {
	if v == nil || v.m == nil {
		return map[string]any{}
	}
	return maps.Clone(v.m)
}

// IsContain : Store에 등록된 key 여부를 확인
func (v *MapStore) IsContain(key string) bool {
	_, ok := v.raw(key)
	return ok
}

// Keys : Store에 등록된 Key 목록을 취합하여 반환 (순서 비보장)
func (v *MapStore) Keys() []string {
	if v == nil {
		return []string{}
	}

	keys := make([]string, 0, len(v.m))
	for k := range v.m {
		keys = append(keys, k)
	}
	return keys
}

// IsEmpty : Store 내부가 비어있는지 확인
func (v *MapStore) IsEmpty() bool {
	return v == nil || len(v.m) == 0
}

// PutStr : string 값을 등록
func (v *MapStore) PutStr(key string, val string) {
	v.Put(key, val)
}

// PutInt : int 값을 등록
func (v *MapStore) PutInt(key string, val int) {
	v.Put(key, val)
}

// PutInt64 : int64 값을 등록
func (v *MapStore) PutInt64(key string, val int64) {
	v.Put(key, val)
}

// Put : any 값을 등록
func (v *MapStore) Put(key string, val any) {
	if v.m == nil {
		v.m = map[string]any{}
	}
	v.m[key] = val
}

// Del : Store 에서 특정 Key의 값을 삭제
func (v *MapStore) Del(key string) {
	if v == nil {
		return
	}
	delete(v.m, key)
}

// Get : Store 에서 특정 Key의 값을 조회하여 반환, Key의 값이 존재하는가 여부를 bool 로 반환
func (v *MapStore) Get(key string, defVal any) (any, bool) {
	val, ok := v.raw(key)
	if !ok {
		return defVal, false
	}
	return val, true
}

// GetVal : Store 에서 특정 Key의 값을 조회하여 반환, Key가 존재하지 않는다면 nil 반환
func (v *MapStore) GetVal(key string) any {
	val, _ := v.Get(key, nil)
	return val
}

// GetStr : Store 에서 특정 Key의 값을 조회하여 string 타입으로 반환하고, 성공 여부를 bool 로 반환
// Key가 존재하지 않거나 처리를 실패하는 경우 defVal 을 반환
// int, int64, float64, any 인 경우 모두 string으로 적절하게 변환하여 반환
func (v *MapStore) GetStr(key, defVal string) (string, bool) {
	val, ok := v.raw(key)
	if !ok || val == nil {
		return defVal, false
	}
	return utils.String.ToString(val), true
}

// GetStrVal : Store 에서 특정 Key의 값을 조회하여 string 타입으로 반환하고, Key가 존재하지 않는다면 빈 문자열을 반환
func (v *MapStore) GetStrVal(key string) string {
	val, _ := v.GetStr(key, "")
	return val
}

// GetStrs : Store 에서 특정 Key의 값을 조회하여 string slice 타입으로 반환, 성공 여부를 bool 로 반환
// 존재하지 않는 Key 이거나 처리를 실패하는 경우 defVal을 반환
// string 값이 들어있는 경우에도 string slice 로 생성하여 반환
func (v *MapStore) GetStrs(key string, defVal []string) ([]string, bool) {
	val, ok := v.raw(key)
	if !ok {
		return defVal, false
	}

	switch t := val.(type) {
	case string:
		return []string{t}, true
	case []string:
		return append([]string{}, t...), true
	case []any:
		strs := make([]string, len(t))
		for idx, item := range t {
			if item == nil {
				return defVal, false
			}
			strs[idx] = utils.String.ToString(item)
		}
		return strs, true
	}
	return defVal, false
}

// GetInt : Store 에서 특정 Key의 값을 조회하여 int 타입으로 변환하여 반환하고, 처리 성공 여부를 bool 로 반환
// 만약 Key가 존재하지 않는다면 defVal 을 반환
// int 타입으로 변환을 실패한다면 이 역시 defVal 을 반환
func (v *MapStore) GetInt(key string, defVal int) (int, bool) {
	i64, ok := v.GetInt64(key, 0)
	if !ok || int64(int(i64)) != i64 {
		return defVal, false
	}
	return int(i64), true
}

// GetIntVal : Store 에서 특정 Key의 값을 조회하여 int 타입으로 변환하여 반환, 만약 Key가 존재하지 않는다면 0을 반환
func (v *MapStore) GetIntVal(key string) int {
	val, _ := v.GetInt(key, 0)
	return val
}

// GetInt64 : Store 에서 특정 Key의 값을 조회하여 int64 타입으로 변환하여 반환하고, 성공 여부를 bool 로 반환
// 만약 Key가 존재하지 않거나 변환을 실패한다면 defVal을 반환
func (v *MapStore) GetInt64(key string, defVal int64) (int64, bool) {
	val, ok := v.raw(key)
	if !ok {
		return defVal, false
	}

	i64, ok := utils.ToInt64(val)
	if !ok {
		return defVal, false
	}
	return i64, true
}

// GetInt64Val : Store 에서 특정 Key의 값을 조회하여 int64 타입으로 변환하여 반환
func (v *MapStore) GetInt64Val(key string) int64 {
	val, _ := v.GetInt64(key, 0)
	return val
}

// GetBool : Store 에서 특정 Key의 값을 조회하여 bool 타입으로 변환하여 반환하고, 처리 성공 여부를 bool 로 반환
// 만약 Key가 존재하지 않는 다면 defVal 을 반환
// string 값인 경우 TRUE, FALSE, Y, N 에도 모두 대응
func (v *MapStore) GetBool(key string, defVal bool) (bool, bool) {
	val, ok := v.raw(key)
	if !ok {
		return defVal, false
	}

	b, ok := utils.ToBool(val)
	if !ok {
		return defVal, false
	}
	return b, true
}

// GetBoolVal : Store 에서 특정 Key의 값을 조회하여 bool 타입으로 변환하여 반환
func (v *MapStore) GetBoolVal(key string) bool {
	val, _ := v.GetBool(key, false)
	return val
}

// GetMapStore : Store 에서 특정 Key의 값을 조회하여 MapStore 타입으로 반환하고, 처리 성공 여부를 bool 로 반환
// 값이 map[string]any, *MapStore 타입인 경우만 성공 처리하며, 그 외의 경우에는 nil 로 초기화된 MapStore 를 반환
func (v *MapStore) GetMapStore(key string) (*MapStore, bool) {
	val, ok := v.raw(key)
	if ok {
		switch t := val.(type) {
		case map[string]any:
			return NewMapStore(t), true
		case *MapStore:
			if t != nil {
				return t, true
			}
		}
	}
	return NewMapStore(nil), false
}

// GetMapStoreVal : Store 에서 특정 Key의 값을 조회하여 MapStore 타입으로 반환
func (v *MapStore) GetMapStoreVal(key string) *MapStore {
	val, _ := v.GetMapStore(key)
	return val
}

// GetMapStores : Store 에서 특정 Key의 값을 조회하여 MapStore slice 타입으로 반환하고, 처리 성공 여부를 bool 로 반환
func (v *MapStore) GetMapStores(key string) ([]*MapStore, bool) {
	val, ok := v.raw(key)
	if !ok {
		return []*MapStore{}, false
	}

	switch t := val.(type) {
	case []*MapStore:
		return append([]*MapStore{}, t...), true
	case []map[string]any:
		stores := make([]*MapStore, len(t))
		for idx, m := range t {
			stores[idx] = NewMapStore(m)
		}
		return stores, true
	case []any:
		stores := make([]*MapStore, len(t))
		for idx, item := range t {
			switch it := item.(type) {
			case map[string]any:
				stores[idx] = NewMapStore(it)
			case *MapStore:
				if it == nil {
					return []*MapStore{}, false
				}
				stores[idx] = it
			default:
				return []*MapStore{}, false
			}
		}
		return stores, true
	}
	return []*MapStore{}, false
}

// GetStrMap : Store 에서 특정 Key의 값을 조회하여 string map 으로 반환하고, 처리 성공 여부를 bool 로 반환
func (v *MapStore) GetStrMap(key string) (map[string]string, bool) {
	val, ok := v.raw(key)
	if !ok {
		return map[string]string{}, false
	}

	switch t := val.(type) {
	case map[string]string:
		return maps.Clone(t), true
	case map[string]any:
		strMap := make(map[string]string, len(t))
		for k, item := range t {
			if item == nil {
				continue
			}
			strMap[k] = utils.String.ToString(item)
		}
		return strMap, true
	}
	return map[string]string{}, false
}

// GetStrMapVal : Store 에서 특정 Key의 값을 조회하여 string map 으로 반환
func (v *MapStore) GetStrMapVal(key string) map[string]string {
	val, _ := v.GetStrMap(key)
	return val
}

// GetAnyMap : Store 에서 특정 Key의 값을 조회하여 any map 으로 변환하고, 처리 성공 여부를 bool 로 반환
func (v *MapStore) GetAnyMap(key string) (map[string]any, bool) {
	val, ok := v.raw(key)
	if !ok {
		return map[string]any{}, false
	}

	switch t := val.(type) {
	case map[string]any:
		return t, true
	case *MapStore:
		if t != nil {
			return t.Map(), true
		}
	case map[string]string:
		anyMap := make(map[string]any, len(t))
		for k, item := range t {
			anyMap[k] = item
		}
		return anyMap, true
	}
	return map[string]any{}, false
}

// GetAnyMapVal : Store 에서 특정 Key의 값을 조회하여 any map 으로 반환
func (v *MapStore) GetAnyMapVal(key string) map[string]any {
	val, _ := v.GetAnyMap(key)
	return val
}

// raw : nil 안전한 내부 조회
func (v *MapStore) raw(key string) (any, bool) {
	if v == nil || v.m == nil {
		return nil, false
	}
	val, ok := v.m[key]
	return val, ok
}

// MarshalJSON : Store 내부를 JSON 문자열([]byte) 로 마샬링 하여 반환
func (v *MapStore) MarshalJSON() ([]byte, error) {
	return json.Marshal(v.Map())
}

// UnmarshalJSON : JSON 문자열([]byte)을 언마샬 하여 Store 내부에 적재
func (v *MapStore) UnmarshalJSON(jsonBytes []byte) error {
	tmpMap := map[string]any{}
	if err := json.Unmarshal(jsonBytes, &tmpMap); err != nil {
		return err
	}
	if tmpMap == nil { // JSON null
		tmpMap = map[string]any{}
	}
	v.m = tmpMap
	return nil
}

// CopyStore : 다른 store 의 내용을 현재 스토어로 복사
func (v *MapStore) CopyStore(ms *MapStore) {
	if ms == nil || len(ms.m) == 0 {
		return
	}
	if v.m == nil {
		v.m = map[string]any{}
	}
	maps.Copy(v.m, ms.m)
}
