package utils_test

import (
	"testing"
	"time"

	"github.com/rcnd-labs/rcnd-go/utils"
)

func TestDate(t *testing.T) {
	t.Run("TestDate_GetTimestamp", TestDate_GetTimestamp)
	t.Run("TestDate_FormatAs", TestDate_FormatAs)
	t.Run("TestDate_FormatTimestamp", TestDate_FormatTimestamp)
}

func TestDate_GetTimestamp(t *testing.T) {
	tests := []struct {
		name string
	}{
		{"get_timestamp"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := utils.Date.GetTimestamp()
			t.Logf("get %s", result)
		})
	}
}

func TestDate_FormatAs(t *testing.T) {
	tests := []struct {
		name string
		tm   time.Time
		fm   string
	}{
		{"with_timestamp_format", time.Now(), utils.TimestampFm},
		{"with_date_format", time.Now(), utils.DateFm},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := utils.Date.FormatAs(tt.tm, tt.fm)
			t.Logf("FormatAs with %s : %s", tt.fm, result)
		})
	}
}

func TestDate_Formats(t *testing.T) {
	tm := time.Date(2026, 3, 7, 9, 5, 4, 0, time.UTC)
	tests := []struct {
		name string
		fm   string
		want string
	}{
		{"timestamp", utils.TimestampFm, "20260307090504"},
		{"date", utils.DateFm, "20260307"},
		{"date_hour", utils.DateHourFm, "2026030709"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := utils.Date.FormatAs(tm, tt.fm); got != tt.want {
				t.Errorf("FormatAs(%q) = %q; want %q", tt.fm, got, tt.want)
			}
		})
	}
	if got := utils.Date.FormatTimestamp(tm); got != "20260307090504" {
		t.Errorf("FormatTimestamp = %q", got)
	}
}

func TestDate_FormatTimestamp(t *testing.T) {
	tests := []struct {
		name string
		tm   time.Time
	}{
		{"current", time.Now()},
		{"yesterday", time.Now().AddDate(0, 0, -1)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := utils.Date.FormatTimestamp(tt.tm)
			t.Logf("FormatTimestamp : %s", result)
		})
	}
}
