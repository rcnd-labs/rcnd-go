package clocks_test

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/rcnd-labs/rcnd-go/clocks"
)

var testStart = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// testReceive 는 채널에 값이 와 있으면 돌려준다. 기다리지 않는다.
func testReceive(ch <-chan time.Time) (time.Time, bool) {
	select {
	case v := <-ch:
		return v, true
	default:
		return time.Time{}, false
	}
}

func TestFakeClock_SetAndAdvance(t *testing.T) {
	f := clocks.NewFakeClock(testStart)
	if got := f.Now(); !got.Equal(testStart) {
		t.Fatalf("Now() = %v", got)
	}
	f.Advance(time.Hour)
	if got := f.Now(); !got.Equal(testStart.Add(time.Hour)) {
		t.Fatalf("after Advance: %v", got)
	}
	f.Set(testStart)
	if got := f.Now(); !got.Equal(testStart) {
		t.Fatalf("after Set: %v", got)
	}
}

func TestFakeClock_After(t *testing.T) {
	tests := []struct {
		name string
		d    time.Duration
		move func(f *clocks.FakeClock)
		fire bool
	}{
		{"zero fires at once", 0, func(*clocks.FakeClock) {}, true},
		{"negative fires at once", -time.Second, func(*clocks.FakeClock) {}, true},
		{"not moved", time.Second, func(*clocks.FakeClock) {}, false},
		{"advance short", time.Second, func(f *clocks.FakeClock) { f.Advance(999 * time.Millisecond) }, false},
		{"advance exact", time.Second, func(f *clocks.FakeClock) { f.Advance(time.Second) }, true},
		{"advance in steps", time.Second, func(f *clocks.FakeClock) { f.Advance(time.Second / 2); f.Advance(time.Second / 2) }, true},
		{"set forward", time.Second, func(f *clocks.FakeClock) { f.Set(testStart.Add(time.Minute)) }, true},
		{"set backward keeps deadline", time.Second, func(f *clocks.FakeClock) {
			f.Set(testStart.Add(-time.Hour))
			f.Advance(time.Hour)
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := clocks.NewFakeClock(testStart)
			ch := f.After(tt.d)
			tt.move(f)
			v, ok := testReceive(ch)
			if ok != tt.fire {
				t.Fatalf("fired = %v, want %v", ok, tt.fire)
			}
			if ok && !v.Equal(f.Now()) {
				t.Fatalf("value = %v, want %v", v, f.Now())
			}
			wantWaiters := 1
			if tt.fire {
				wantWaiters = 0
			}
			if got := f.Waiters(); got != wantWaiters {
				t.Fatalf("Waiters() = %d, want %d", got, wantWaiters)
			}
		})
	}
}

func TestFakeClock_FiresOnlyDue(t *testing.T) {
	f := clocks.NewFakeClock(testStart)
	long := f.After(time.Hour)
	short := f.After(time.Second)
	f.Advance(time.Minute)
	if _, ok := testReceive(short); !ok {
		t.Fatal("short must fire")
	}
	if _, ok := testReceive(long); ok || f.Waiters() != 1 {
		t.Fatalf("long must keep waiting (waiters=%d)", f.Waiters())
	}
	f.Advance(time.Hour)
	if _, ok := testReceive(long); !ok {
		t.Fatal("long must fire")
	}
	if _, ok := testReceive(short); ok {
		t.Fatal("short must fire only once")
	}
}

func TestFakeClock_Concurrent(t *testing.T) {
	f := clocks.NewFakeClock(testStart)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { <-f.After(time.Second) })
	}
	for f.Waiters() < 8 {
		time.Sleep(time.Millisecond)
	}
	f.Advance(time.Second)
	wg.Wait()
}

func TestFakeClock_AfterFunc(t *testing.T) {
	f := clocks.NewFakeClock(testStart)
	ran := 0
	timer := f.AfterFunc(time.Second, func() { ran++ })
	f.Advance(999 * time.Millisecond)
	if ran != 0 || f.Waiters() != 1 {
		t.Fatalf("early: ran=%d waiters=%d", ran, f.Waiters())
	}
	f.Advance(time.Millisecond)
	if ran != 1 || f.Waiters() != 0 {
		t.Fatalf("due: ran=%d waiters=%d", ran, f.Waiters())
	}
	f.Advance(time.Hour)
	if ran != 1 || timer.Stop() {
		t.Fatalf("must run once: ran=%d", ran)
	}
}

func TestFakeClock_AfterFuncStop(t *testing.T) {
	f := clocks.NewFakeClock(testStart)
	timer := f.AfterFunc(time.Second, func() { t.Error("stopped timer ran") })
	if !timer.Stop() || timer.Stop() || f.Waiters() != 0 {
		t.Fatalf("Stop must succeed once (waiters=%d)", f.Waiters())
	}
	f.Advance(time.Minute)
}

// 마감 순으로 실행하고, 실행 중의 Now 는 마감 시각이다. 콜백에서 다른 예약을 취소할 수 있다.
func TestFakeClock_AfterFuncOrder(t *testing.T) {
	f := clocks.NewFakeClock(testStart)
	var got []string
	record := func(name string) { got = append(got, name+"@"+f.Now().Sub(testStart).String()) }
	f.AfterFunc(3*time.Second, func() { record("c") })
	var cancelled clocks.Timer
	f.AfterFunc(time.Second, func() { record("a"); cancelled.Stop() })
	cancelled = f.AfterFunc(2*time.Second, func() { record("x") })
	f.AfterFunc(time.Second, func() { record("b") })
	f.Advance(time.Minute)
	if want := []string{"a@1s", "b@1s", "c@3s"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if !f.Now().Equal(testStart.Add(time.Minute)) {
		t.Fatalf("Now = %v", f.Now())
	}
}

// 콜백에서 다시 예약하면 마감이 옮긴 범위 안인 동안 같은 Advance 에서 실행한다.
func TestFakeClock_AfterFuncReschedule(t *testing.T) {
	f := clocks.NewFakeClock(testStart)
	ran := 0
	var tick func()
	tick = func() { ran++; f.AfterFunc(time.Second, tick) }
	f.AfterFunc(time.Second, tick)
	f.Advance(3 * time.Second)
	if ran != 3 || f.Waiters() != 1 {
		t.Fatalf("ran=%d waiters=%d, want 3, 1", ran, f.Waiters())
	}
}

// d <= 0 은 다음 Set, Advance 에서 실행하며, 콜백의 0 재예약이 Advance 를 붙잡지 않는다.
func TestFakeClock_AfterFuncZero(t *testing.T) {
	f := clocks.NewFakeClock(testStart)
	ran := 0
	var again func()
	again = func() { ran++; f.AfterFunc(0, again) }
	f.AfterFunc(0, again)
	if ran != 0 {
		t.Fatal("must not run inside AfterFunc")
	}
	f.Advance(0)
	f.Advance(0)
	if ran != 2 {
		t.Fatalf("ran = %d, want 2", ran)
	}
}
