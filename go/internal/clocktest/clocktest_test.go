package clocktest

import (
	"testing"
	"time"

	"nestbox/internal/clock"
)

var t0 = time.Date(2026, 11, 18, 8, 0, 0, 0, time.UTC)

var _ clock.Clock = (*Fake)(nil)

// received reports whether c holds a value right now. The fake delivers into
// buffered channels during Advance, so no waiting is needed.
func received(c <-chan time.Time) (time.Time, bool) {
	select {
	case v := <-c:
		return v, true
	default:
		return time.Time{}, false
	}
}

func TestTimerFiresAtItsDeadline(t *testing.T) {
	c := New(t0)
	tm := c.NewTimer(10 * time.Second)
	c.Advance(9 * time.Second)
	if _, ok := received(tm.C()); ok {
		t.Fatal("fired before its deadline")
	}
	c.Advance(time.Second)
	v, ok := received(tm.C())
	if !ok || !v.Equal(t0.Add(10*time.Second)) {
		t.Fatalf("got %v, %v; want %v", v, ok, t0.Add(10*time.Second))
	}
	if c.Waiters() != 0 {
		t.Fatalf("waiters %d after firing, want 0", c.Waiters())
	}
}

func TestTimerOfZeroFiresAtOnce(t *testing.T) {
	c := New(t0)
	if _, ok := received(c.NewTimer(0).C()); !ok {
		t.Fatal("a zero timer did not fire at once")
	}
}

func TestTimerStopAndReset(t *testing.T) {
	c := New(t0)
	tm := c.NewTimer(time.Second)
	if !tm.Stop() {
		t.Fatal("Stop of an armed timer returned false")
	}
	if tm.Stop() {
		t.Fatal("second Stop returned true")
	}
	c.Advance(time.Hour)
	if _, ok := received(tm.C()); ok {
		t.Fatal("a stopped timer fired")
	}
	if tm.Reset(2 * time.Second) {
		t.Fatal("Reset of a stopped timer returned true")
	}
	c.Advance(2 * time.Second)
	if v, ok := received(tm.C()); !ok || !v.Equal(t0.Add(time.Hour+2*time.Second)) {
		t.Fatalf("after Reset got %v, %v", v, ok)
	}
}

func TestTimerResetDropsAnUnreadValue(t *testing.T) {
	c := New(t0)
	tm := c.NewTimer(time.Second)
	c.Advance(time.Second) // fires; nobody reads
	tm.Reset(time.Second)
	if _, ok := received(tm.C()); ok {
		t.Fatal("a stale value survived Reset")
	}
	c.Advance(time.Second)
	if _, ok := received(tm.C()); !ok {
		t.Fatal("did not fire after Reset")
	}
}

func TestTickerRepeatsAndCanBeReset(t *testing.T) {
	c := New(t0)
	tk := c.NewTicker(5 * time.Second)
	for i := 1; i <= 3; i++ {
		c.Advance(5 * time.Second)
		v, ok := received(tk.C())
		if want := t0.Add(time.Duration(i) * 5 * time.Second); !ok || !v.Equal(want) {
			t.Fatalf("tick %d: %v, %v; want %v", i, v, ok, want)
		}
	}
	tk.Reset(time.Second)
	c.Advance(time.Second)
	if _, ok := received(tk.C()); !ok {
		t.Fatal("no tick after Reset")
	}
	tk.Stop()
	c.Advance(time.Minute)
	if _, ok := received(tk.C()); ok {
		t.Fatal("a stopped ticker ticked")
	}
}

func TestSlowTickerReaderLosesTicks(t *testing.T) {
	c := New(t0)
	tk := c.NewTicker(time.Second)
	defer tk.Stop()
	c.Advance(3 * time.Second)
	if v, ok := received(tk.C()); !ok || !v.Equal(t0.Add(time.Second)) {
		t.Fatalf("first tick %v, %v", v, ok)
	}
	if _, ok := received(tk.C()); ok {
		t.Fatal("ticks queued up beyond one")
	}
}

func TestAfterFuncRunsDuringAdvanceAtItsTime(t *testing.T) {
	c := New(t0)
	var at []time.Time
	c.AfterFunc(2*time.Second, func() { at = append(at, c.Now()) })
	c.AfterFunc(time.Second, func() {
		at = append(at, c.Now())
		// A timer armed by a callback fires in the same Advance when it is due.
		c.AfterFunc(500*time.Millisecond, func() { at = append(at, c.Now()) })
	})
	c.Advance(3 * time.Second)
	want := []time.Time{t0.Add(time.Second), t0.Add(1500 * time.Millisecond), t0.Add(2 * time.Second)}
	if len(at) != len(want) {
		t.Fatalf("ran at %v, want %v", at, want)
	}
	for i := range want {
		if !at[i].Equal(want[i]) {
			t.Fatalf("ran at %v, want %v", at, want)
		}
	}
	if !c.Now().Equal(t0.Add(3 * time.Second)) {
		t.Fatalf("Now = %v", c.Now())
	}
}

func TestAfterFuncStop(t *testing.T) {
	c := New(t0)
	ran := false
	tm := c.AfterFunc(time.Second, func() { ran = true })
	if tm.C() != nil {
		t.Fatal("an AfterFunc timer has a channel")
	}
	if !tm.Stop() {
		t.Fatal("Stop returned false")
	}
	c.Advance(time.Minute)
	if ran {
		t.Fatal("a stopped AfterFunc ran")
	}
}

func TestEqualDeadlinesFireInArmingOrder(t *testing.T) {
	c := New(t0)
	var order []int
	for i := range 3 {
		c.AfterFunc(time.Second, func() { order = append(order, i) })
	}
	c.Advance(time.Second)
	if len(order) != 3 || order[0] != 0 || order[1] != 1 || order[2] != 2 {
		t.Fatalf("order %v", order)
	}
}

func TestNextAndAdvanceTo(t *testing.T) {
	c := New(t0)
	if _, ok := c.Next(); ok {
		t.Fatal("Next with nothing armed")
	}
	c.NewTimer(time.Minute)
	c.NewTimer(time.Second)
	if n, ok := c.Next(); !ok || !n.Equal(t0.Add(time.Second)) {
		t.Fatalf("Next = %v, %v", n, ok)
	}
	c.AdvanceTo(t0.Add(time.Hour))
	if !c.Now().Equal(t0.Add(time.Hour)) || c.Waiters() != 0 {
		t.Fatalf("Now %v, waiters %d", c.Now(), c.Waiters())
	}
	c.AdvanceTo(t0) // never backwards
	if !c.Now().Equal(t0.Add(time.Hour)) {
		t.Fatalf("moved backwards to %v", c.Now())
	}
}

func TestBlockUntilWaitsForATimerArmedElsewhere(t *testing.T) {
	c := New(t0)
	fired := make(chan time.Time)
	go func() {
		tm := c.NewTimer(time.Second)
		fired <- <-tm.C()
	}()
	c.BlockUntil(1)
	c.Advance(time.Second)
	if v := <-fired; !v.Equal(t0.Add(time.Second)) {
		t.Fatalf("fired at %v", v)
	}
}

func TestAHostClockIsLikeTheRealOne(t *testing.T) {
	c := NewHost(t0)
	if now := c.Now(); now == now.Round(0) {
		t.Fatal("a time of a host clock has no monotonic reading, as time.Now gives one")
	}
	if now := c.Now(); !now.Round(0).Equal(t0) || now.UnixNano() != t0.UnixNano() {
		t.Fatalf("Now = %v", now)
	}
	before := c.Now()
	c.Advance(90*time.Second + 7)
	if got := c.Now().Sub(before); got != 90*time.Second+7 {
		t.Fatalf("the time passed: %v", got)
	}
}

func TestAHostClockStandsStillWhileTheHostSleeps(t *testing.T) {
	c := NewHost(t0)
	fired := false
	c.AfterFunc(time.Hour, func() { fired = true })
	before := c.Now()
	c.Sleep(3 * time.Hour)
	after := c.Now()
	if after.Sub(before) != 0 {
		t.Fatalf("time counted by the monotonic reading over a sleep: %v", after.Sub(before))
	}
	if got := after.Round(0).Sub(before.Round(0)); got != 3*time.Hour {
		t.Fatalf("the wall clock went on by %v", got)
	}
	c.Advance(59 * time.Minute)
	if fired {
		t.Fatal("a timer counted the sleep")
	}
	c.Advance(time.Minute)
	if !fired {
		t.Fatal("the timer did not fire after its time awake")
	}
}

func TestAHostClockSetBackLeavesItsTimersAlone(t *testing.T) {
	c := NewHost(t0)
	fired := false
	c.AfterFunc(time.Minute, func() { fired = true })
	before := c.Now()
	c.SetBack(time.Hour)
	if got := c.Now().Round(0).Sub(before.Round(0)); got != -time.Hour {
		t.Fatalf("the wall clock went by %v", got)
	}
	c.Advance(time.Minute)
	if !fired || c.Now().Sub(before) != time.Minute {
		t.Fatalf("fired %v, awake %v", fired, c.Now().Sub(before))
	}
}
