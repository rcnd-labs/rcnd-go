package utils_test

import (
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/rcnd-labs/rcnd-go/utils"
)

func TestString_Default(t *testing.T) {
	tests := []struct {
		name     string
		param1   string
		param2   string
		expected string
	}{
		{"SUCCESS_EMPTY", "", "DEFAULT", "DEFAULT"},
		{"SUCCESS_VAL", "VAL", "DEFAULT", "VAL"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := utils.String.Default(tt.param1, tt.param2)
			if result != tt.expected {
				t.Errorf("Default(%s, %s) = %s; expected = %s", tt.param1, tt.param2, result, tt.expected)
			}
		})
	}
}

func TestString_Int64ToStr(t *testing.T) {
	tests := []struct {
		name     string
		param1   int64
		expected string
	}{
		{"SUCCESS", int64(1234), "1234"},
		{"MAX", math.MaxInt64, "9223372036854775807"},
		{"MIN", math.MinInt64, "-9223372036854775808"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := utils.String.Int64ToStr(tt.param1)
			if result != tt.expected {
				t.Errorf("Int64ToStr(%d) = %s; expected = %s", tt.param1, result, tt.expected)
			}
		})
	}
}

func TestString_IntToStr(t *testing.T) {
	tests := []struct {
		name     string
		param1   int
		expected string
	}{
		{"SUCCESS", int(1234), "1234"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := utils.String.IntToStr(tt.param1)
			if result != tt.expected {
				t.Errorf("IntToStr(%d) = %s; expected = %s", tt.param1, result, tt.expected)
			}
		})
	}
}

func TestString_Float64ToStr(t *testing.T) {
	tests := []struct {
		name     string
		param1   float64
		expected string
	}{
		{"SUCCESS", float64(12.34), "12.34"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := utils.String.Float64ToStr(tt.param1)
			if result != tt.expected {
				t.Errorf("Float64ToStr(%f) = %s; expectd = %s", tt.param1, result, tt.expected)
			}
		})
	}
}

func TestString_Float32ToStr(t *testing.T) {
	tests := []struct {
		name     string
		param1   float32
		expected string
	}{
		{"SUCCESS", float32(12.34), "12.34"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := utils.String.Float32ToStr(tt.param1)
			if result != tt.expected {
				t.Errorf("Float32ToStr(%f) = %s; expected = %s", tt.param1, result, tt.expected)
			}
		})
	}
}

func TestString_Str2Int(t *testing.T) {
	tests := []struct {
		name     string
		param1   string
		param2   int
		expected int
	}{
		{"SUCCESS", "123", -1, 123},
		{"SUCCESS_DEFAULT_VAL", "123A", -1, -1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := utils.String.Str2Int(tt.param1, tt.param2)
			if result != tt.expected {
				t.Errorf("Str2Int(%s, %d) = %d; expected = %d", tt.param1, tt.param2, result, tt.expected)
			}
		})
	}
}

func TestString_Str2Int64(t *testing.T) {
	tests := []struct {
		name     string
		param1   string
		param2   int64
		expected int64
	}{
		{"SUCCESS", "1234", int64(-1), int64(1234)},
		{"SUCCESS_DEFAULT_VAL", "1234A", int64(-1), int64(-1)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := utils.String.Str2Int64(tt.param1, tt.param2)
			if result != tt.expected {
				t.Errorf("Str2Int64(%s, %d) = %d; expected = %d", tt.param1, tt.param2, result, tt.expected)
			}
		})
	}
}

func TestString_CutFirst(t *testing.T) {
	tests := []struct {
		name     string
		param1   string
		param2   string
		expected string
	}{
		{"SUCCESS", "FIRST:SECOND", ":", "FIRST"},
		{"SUCCESS_NO_DEL", "NO_DELIM_STR", ":", "NO_DELIM_STR"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := utils.String.CutFirst(tt.param1, tt.param2)
			if result != tt.expected {
				t.Errorf("CutFirst(%s, %s) = %s; expected = %s", tt.param1, tt.param2, result, tt.expected)
			}
		})
	}
}

func TestString_ToString(t *testing.T) {
	tests := []struct {
		name     string
		param    any
		expected string
	}{
		{"NIL", nil, ""},
		{"STRING", "x", "x"},
		{"BYTES", []byte("hi"), "hi"},
		{"JSON_NUMBER", json.Number("12"), "12"},
		{"FLOAT64_INT_VALUE", 3.0, "3"},
		{"FLOAT64_FRACTION", 1.5, "1.5"},
		{"FLOAT32", float32(0.1), "0.1"},
		{"INT", 7, "7"},
		{"INT8_NEGATIVE", int8(-3), "-3"},
		{"INT64", int64(9), "9"},
		{"UINT64_MAX", uint64(math.MaxUint64), "18446744073709551615"},
		{"BOOL", true, "true"},
		{"MAP", map[string]any{"a": 1}, `{"a":1}`},
		{"SLICE_ANY", []any{"a", 1}, `["a",1]`},
		{"SLICE_EMPTY", []string{}, `[]`},
		{"STRUCT", struct{ A int }{1}, `{"A":1}`},
		{"STRINGER_DURATION", 1500 * time.Millisecond, "1.5s"},
		{"ERROR", errors.New("e"), "e"},
		{"NAN", math.NaN(), "NaN"},
		{"POS_INF", math.Inf(1), "+Inf"},
		{"NEG_INF", math.Inf(-1), "-Inf"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := utils.String.ToString(tt.param)
			if result != tt.expected {
				t.Errorf("ToString(%v) = %q; expected = %q", tt.param, result, tt.expected)
			}
		})
	}
}

func TestString_ContainInSlice(t *testing.T) {
	tests := []struct {
		name string
		sl   []string
		str  string
		want bool
	}{
		{"found", []string{"a", "b"}, "b", true},
		{"missing", []string{"a", "b"}, "c", false},
		{"empty slice", nil, "a", false},
		{"empty str", []string{"", "a"}, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := utils.String.ContainInSlice(tt.sl, tt.str); got != tt.want {
				t.Errorf("ContainInSlice(%v, %q) = %v; want %v", tt.sl, tt.str, got, tt.want)
			}
		})
	}
}
