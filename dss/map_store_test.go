package dss_test

import (
	"encoding/json"
	"math"
	"reflect"
	"sort"
	"testing"

	"github.com/rcnd-labs/rcnd-go/dss"
)

func TestMapStore_PutGetDel(t *testing.T) {
	v := &dss.MapStore{} // zero-value 에서도 동작
	if _, ok := v.Get("a", nil); ok {
		t.Fatal("empty store must not contain a")
	}
	v.PutStr("s", "x")
	v.PutInt("i", 1)
	v.PutInt64("l", 2)
	v.Put("n", nil)

	if got, ok := v.Get("s", nil); !ok || got != "x" {
		t.Errorf("Get(s) = %v,%v", got, ok)
	}
	if got, ok := v.Get("zz", "def"); ok || got != "def" {
		t.Errorf("Get(zz) = %v,%v", got, ok)
	}
	if !v.IsContain("n") || v.IsContain("zz") {
		t.Error("IsContain mismatch")
	}
	v.Del("s")
	v.Del("zz")
	if v.IsContain("s") {
		t.Error("Del failed")
	}
}

func TestMapStore_KeysIsEmptyMap(t *testing.T) {
	v := dss.NewMapStore(nil)
	if !v.IsEmpty() {
		t.Error("new store should be empty")
	}
	v.PutStr("b", "1")
	v.PutStr("a", "2")
	if v.IsEmpty() {
		t.Error("should not be empty")
	}
	keys := v.Keys()
	sort.Strings(keys)
	if !reflect.DeepEqual(keys, []string{"a", "b"}) {
		t.Errorf("Keys = %v", keys)
	}

	m := v.Map()
	m["c"] = 3
	if v.IsContain("c") {
		t.Error("Map() must return a copy")
	}
	if got := (&dss.MapStore{}).Map(); got == nil || len(got) != 0 {
		t.Errorf("zero-value Map() = %v", got)
	}
}

func TestMapStore_GetStr(t *testing.T) {
	v := dss.NewMapStore(map[string]any{
		"s": "x", "i": 5, "l": int64(6), "f": 1.5, "f0": 3.0, "b": true, "n": nil,
	})
	tests := []struct {
		key  string
		want string
		ok   bool
	}{
		{"s", "x", true}, {"i", "5", true}, {"l", "6", true}, {"f", "1.5", true},
		{"f0", "3", true}, {"b", "true", true}, {"n", "def", false}, {"none", "def", false},
	}
	for _, tt := range tests {
		got, ok := v.GetStr(tt.key, "def")
		if got != tt.want || ok != tt.ok {
			t.Errorf("GetStr(%s) = %q,%v want %q,%v", tt.key, got, ok, tt.want, tt.ok)
		}
	}
}

func TestMapStore_GetStr_Composite(t *testing.T) {
	v := dss.NewMapStore(map[string]any{
		"m": map[string]any{"a": 1}, "l": []any{"a", 1},
	})
	tests := []struct{ key, want string }{
		{"m", `{"a":1}`}, {"l", `["a",1]`},
	}
	for _, tt := range tests {
		if got, ok := v.GetStr(tt.key, "def"); !ok || got != tt.want {
			t.Errorf("GetStr(%s) = %q,%v want %q,true", tt.key, got, ok, tt.want)
		}
	}
}

func TestMapStore_GetInt(t *testing.T) {
	v := dss.NewMapStore(map[string]any{
		"i": 3, "l": int64(4), "f": 7.0, "fh": 1.5, "fn": -1.5, "nan": math.NaN(),
		"inf": math.Inf(1), "big": 1e20, "s": " 12 ", "bad": "abc",
		"maxs": "9223372036854775807", "ovs": "9223372036854775808", "n": nil,
	})
	tests := []struct {
		key  string
		want int
		ok   bool
	}{
		{"i", 3, true}, {"l", 4, true}, {"f", 7, true}, {"fh", 1, true}, {"fn", -1, true},
		{"nan", -9, false}, {"inf", -9, false}, {"big", -9, false}, {"s", 12, true},
		{"bad", -9, false}, {"ovs", -9, false}, {"n", -9, false}, {"none", -9, false},
	}
	for _, tt := range tests {
		got, ok := v.GetInt(tt.key, -9)
		if got != tt.want || ok != tt.ok {
			t.Errorf("GetInt(%s) = %v,%v want %v,%v", tt.key, got, ok, tt.want, tt.ok)
		}
	}
	if got, ok := v.GetInt64("maxs", -9); !ok || got != math.MaxInt64 {
		t.Errorf("GetInt64(maxs) = %v,%v", got, ok)
	}
	if got, ok := v.GetInt64("big", -9); ok || got != -9 {
		t.Errorf("GetInt64(big) = %v,%v", got, ok)
	}
	if v.GetIntVal("none") != 0 || v.GetInt64Val("l") != 4 {
		t.Error("Val helpers mismatch")
	}
}

func TestMapStore_GetBool(t *testing.T) {
	v := dss.NewMapStore(map[string]any{
		"t": true, "f": false, "T": "TRUE", "F": "false", "y": "Y", "n": "n", "sp": " y ",
		"bad": "maybe", "nil": nil,
	})
	tests := []struct {
		key       string
		def, want bool
		wantOk    bool
	}{
		{"t", false, true, true}, {"f", true, false, true}, {"T", false, true, true},
		{"F", true, false, true}, {"y", false, true, true}, {"n", true, false, true},
		{"sp", false, true, true}, {"bad", true, true, false}, {"nil", true, true, false},
		{"none", true, true, false},
	}
	for _, tt := range tests {
		got, ok := v.GetBool(tt.key, tt.def)
		if got != tt.want || ok != tt.wantOk {
			t.Errorf("GetBool(%s) = %v,%v want %v,%v", tt.key, got, ok, tt.want, tt.wantOk)
		}
	}
}

func TestMapStore_GetStrs(t *testing.T) {
	def := []string{"d"}
	v := dss.NewMapStore(map[string]any{
		"ss": []string{"a", "b"}, "any": []any{"a", 1, true}, "one": "x",
		"nilelem": []any{"a", nil}, "m": map[string]any{}, "n": nil,
	})
	tests := []struct {
		key  string
		want []string
		ok   bool
	}{
		{"ss", []string{"a", "b"}, true}, {"any", []string{"a", "1", "true"}, true},
		{"one", []string{"x"}, true}, {"nilelem", def, false}, {"m", def, false},
		{"n", def, false}, {"none", def, false},
	}
	for _, tt := range tests {
		got, ok := v.GetStrs(tt.key, def)
		if !reflect.DeepEqual(got, tt.want) || ok != tt.ok {
			t.Errorf("GetStrs(%s) = %v,%v want %v,%v", tt.key, got, ok, tt.want, tt.ok)
		}
	}
}

func TestMapStore_GetMapStore(t *testing.T) {
	inner := dss.NewMapStore(map[string]any{"k": 1})
	v := dss.NewMapStore(map[string]any{
		"m": map[string]any{"a": "b"}, "p": inner, "s": "str",
		"list":  []any{map[string]any{"a": 1}, inner},
		"lmap":  []map[string]any{{"a": 1}},
		"lst":   []*dss.MapStore{inner},
		"badls": []any{map[string]any{}, 1},
	})
	if s, ok := v.GetMapStore("m"); !ok || s.GetStrVal("a") != "b" {
		t.Errorf("GetMapStore(m) = %v,%v", s, ok)
	}
	if s, ok := v.GetMapStore("p"); !ok || s != inner {
		t.Error("GetMapStore(p) should return same pointer")
	}
	for _, key := range []string{"s", "none"} {
		s, ok := v.GetMapStore(key)
		if ok || s == nil || !s.IsEmpty() {
			t.Errorf("GetMapStore(%s) = %v,%v", key, s, ok)
		}
	}
	if !v.GetMapStoreVal("none").IsEmpty() {
		t.Error("GetMapStoreVal(none) should be empty store")
	}

	for key, n := range map[string]int{"list": 2, "lmap": 1, "lst": 1} {
		got, ok := v.GetMapStores(key)
		if !ok || len(got) != n {
			t.Errorf("GetMapStores(%s) = %v,%v", key, got, ok)
		}
	}
	for _, key := range []string{"badls", "s", "none"} {
		got, ok := v.GetMapStores(key)
		if ok || got == nil || len(got) != 0 {
			t.Errorf("GetMapStores(%s) = %v,%v", key, got, ok)
		}
	}
}

func TestMapStore_GetStrMapAnyMap(t *testing.T) {
	inner := dss.NewMapStore(map[string]any{"k": 1})
	v := dss.NewMapStore(map[string]any{
		"sm": map[string]string{"a": "b"}, "am": map[string]any{"a": 1, "n": nil},
		"ms": inner, "s": "x",
	})
	if got, ok := v.GetStrMap("sm"); !ok || !reflect.DeepEqual(got, map[string]string{"a": "b"}) {
		t.Errorf("GetStrMap(sm) = %v,%v", got, ok)
	}
	if got, ok := v.GetStrMap("am"); !ok || !reflect.DeepEqual(got, map[string]string{"a": "1"}) {
		t.Errorf("GetStrMap(am) = %v,%v", got, ok)
	}
	if got, ok := v.GetStrMap("s"); ok || got == nil || len(got) != 0 {
		t.Errorf("GetStrMap(s) = %v,%v", got, ok)
	}

	if got, ok := v.GetAnyMap("am"); !ok || len(got) != 2 {
		t.Errorf("GetAnyMap(am) = %v,%v", got, ok)
	}
	if got, ok := v.GetAnyMap("ms"); !ok || !reflect.DeepEqual(got, map[string]any{"k": 1}) {
		t.Errorf("GetAnyMap(ms) = %v,%v", got, ok)
	}
	if got, ok := v.GetAnyMap("sm"); !ok || !reflect.DeepEqual(got, map[string]any{"a": "b"}) {
		t.Errorf("GetAnyMap(sm) = %v,%v", got, ok)
	}
	if got, ok := v.GetAnyMap("s"); ok || got == nil || len(got) != 0 {
		t.Errorf("GetAnyMap(s) = %v,%v", got, ok)
	}
	if v.GetStrMapVal("none") == nil || v.GetAnyMapVal("none") == nil {
		t.Error("Val helpers should return non-nil empty map")
	}
}

func TestMapStore_JSON(t *testing.T) {
	v := dss.NewMapStore(nil)
	if v.JSON() != "{}" || (&dss.MapStore{}).JSON() != "{}" {
		t.Errorf("empty JSON = %s", v.JSON())
	}
	v.PutStr("a", "b")
	if v.JSON() != `{"a":"b"}` {
		t.Errorf("JSON = %s", v.JSON())
	}

	type wrap struct{ S *dss.MapStore }
	bs, err := json.Marshal(wrap{S: v})
	if err != nil || string(bs) != `{"S":{"a":"b"}}` {
		t.Errorf("Marshal wrap = %s,%v", bs, err)
	}
	if bs, _ := json.Marshal(&dss.MapStore{}); string(bs) != "{}" {
		t.Errorf("zero-value Marshal = %s", bs)
	}
}

func TestMapStore_UnmarshalJSON(t *testing.T) {
	v := dss.NewMapStore(map[string]any{"old": 1})
	if err := json.Unmarshal([]byte(`{"a":1}`), v); err != nil {
		t.Fatal(err)
	}
	if v.GetIntVal("a") != 1 || v.IsContain("old") {
		t.Error("Unmarshal should replace contents")
	}

	if err := json.Unmarshal([]byte(`{bad`), v); err == nil {
		t.Error("expected error")
	}
	if v.GetIntVal("a") != 1 {
		t.Error("contents must be preserved on error")
	}

	if err := v.UnmarshalJSON([]byte(`null`)); err != nil || !v.IsEmpty() {
		t.Errorf("null => %v, empty=%v", err, v.IsEmpty())
	}
}

func TestMapStore_CopyStore(t *testing.T) {
	dst := dss.NewMapStore(map[string]any{"a": 1, "keep": 2})
	src := dss.NewMapStore(map[string]any{"a": 9, "b": 3})
	dst.CopyStore(src)
	if dst.GetIntVal("a") != 9 || dst.GetIntVal("b") != 3 || dst.GetIntVal("keep") != 2 {
		t.Errorf("CopyStore result = %s", dst.JSON())
	}
	src.PutInt("b", 100)
	if dst.GetIntVal("b") != 3 {
		t.Error("later src change must not affect dst")
	}

	dst.CopyStore(nil)
	(&dss.MapStore{}).CopyStore(src) // lazy init, no panic
}
