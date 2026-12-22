package utils_test

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"

	"github.com/rcnd-labs/rcnd-go/utils"
)

func TestToInt64(t *testing.T) {
	tests := []struct {
		name string
		in   any
		want int64
		ok   bool
	}{
		{"int", 3, 3, true},
		{"int8", int8(-8), -8, true},
		{"int16", int16(16), 16, true},
		{"int32", int32(-32), -32, true},
		{"int64", int64(64), 64, true},
		{"int64 max", int64(math.MaxInt64), math.MaxInt64, true},
		{"uint", uint(5), 5, true},
		{"uint8", uint8(255), 255, true},
		{"uint16", uint16(65535), 65535, true},
		{"uint32", uint32(math.MaxUint32), math.MaxUint32, true},
		{"uint64 max int64", uint64(math.MaxInt64), math.MaxInt64, true},
		{"uint64 overflow", uint64(math.MaxInt64) + 1, 0, false},
		{"float64 whole", 7.0, 7, true},
		{"float64 truncates positive", 1.9, 1, true},
		{"float64 truncates negative", -1.9, -1, true},
		{"float32", float32(2.5), 2, true},
		{"float64 NaN", math.NaN(), 0, false},
		{"float64 +Inf", math.Inf(1), 0, false},
		{"float64 -Inf", math.Inf(-1), 0, false},
		{"float64 2^63", float64(math.MaxInt64), 0, false},
		{"float64 too big", 1e20, 0, false},
		{"float64 too small", -1e20, 0, false},
		{"float64 min int64", float64(math.MinInt64), math.MinInt64, true},
		{"string int", "12", 12, true},
		{"string padded", " 12 ", 12, true},
		{"string negative", "-4", -4, true},
		{"string max", "9223372036854775807", math.MaxInt64, true},
		{"string overflow", "9223372036854775808", 0, false},
		{"string float", "3.7", 3, true},
		{"string float exp", "1e3", 1000, true},
		{"string empty", "", 0, false},
		{"string text", "abc", 0, false},
		{"json.Number int", json.Number("42"), 42, true},
		{"json.Number float", json.Number("42.9"), 42, true},
		{"json.Number bad", json.Number("x"), 0, false},
		{"nil", nil, 0, false},
		{"bool", true, 0, false},
		{"slice", []int{1}, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := utils.ToInt64(tt.in)
			if got != tt.want || ok != tt.ok {
				t.Errorf("ToInt64(%#v) = %d,%v; want %d,%v", tt.in, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestToBool(t *testing.T) {
	tests := []struct {
		name string
		in   any
		want bool
		ok   bool
	}{
		{"true", true, true, true},
		{"false", false, false, true},
		{"TRUE", "TRUE", true, true},
		{"true lower", "true", true, true},
		{"Y", "Y", true, true},
		{"y padded", " y ", true, true},
		{"FALSE", "FALSE", false, true},
		{"false mixed", "False", false, true},
		{"N", "N", false, true},
		{"n lower", "n", false, true},
		{"maybe", "maybe", false, false},
		{"empty", "", false, false},
		{"number 1", 1, false, false},
		{"number 0", 0, false, false},
		{"nil", nil, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := utils.ToBool(tt.in)
			if got != tt.want || ok != tt.ok {
				t.Errorf("ToBool(%#v) = %v,%v; want %v,%v", tt.in, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func ExampleToInt64() {
	fmt.Println(utils.ToInt64(" 12 "))
	fmt.Println(utils.ToInt64(3.9))
	fmt.Println(utils.ToInt64("abc"))
	// Output:
	// 12 true
	// 3 true
	// 0 false
}

func ExampleToBool() {
	fmt.Println(utils.ToBool("Y"))
	fmt.Println(utils.ToBool("maybe"))
	// Output:
	// true true
	// false false
}
