package clocks_test

import (
	"testing"
	"time"

	"github.com/rcnd-labs/rcnd-go/clocks"
)

func TestSystemClock(t *testing.T) {
	c := clocks.SystemClock()
	before := time.Now()
	if now := c.Now(); now.Before(before) {
		t.Fatalf("Now() = %v, before %v", now, before)
	}
	select {
	case <-c.After(time.Millisecond):
	case <-time.After(time.Second):
		t.Fatal("After did not fire")
	}
}

func TestSystemClock_AfterFunc(t *testing.T) {
	c := clocks.SystemClock()
	done := make(chan struct{})
	c.AfterFunc(time.Millisecond, func() { close(done) })
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("AfterFunc did not run")
	}
	if !c.AfterFunc(time.Hour, func() {}).Stop() {
		t.Fatal("Stop = false, want true")
	}
}
