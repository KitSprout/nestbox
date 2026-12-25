package clock_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
)

var t0 = time.Date(2026, 11, 18, 8, 0, 0, 0, time.UTC)

func TestRealClockReadsTheSystemTime(t *testing.T) {
	c := clock.Real()
	before := time.Now()
	got := c.Now()
	after := time.Now()
	if got.Before(before) || got.After(after) {
		t.Fatalf("Real().Now() = %v, want between %v and %v", got, before, after)
	}
}

func TestRealTimerAndAfterFuncFire(t *testing.T) {
	c := clock.Real()
	tm := c.NewTimer(time.Millisecond)
	select {
	case <-tm.C():
	case <-time.After(time.Second):
		t.Fatal("real timer did not fire")
	}
	done := make(chan struct{})
	c.AfterFunc(time.Millisecond, func() { close(done) })
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("real AfterFunc did not run")
	}
	tk := c.NewTicker(time.Millisecond)
	defer tk.Stop()
	select {
	case <-tk.C():
	case <-time.After(time.Second):
		t.Fatal("real ticker did not tick")
	}
}

func TestWithTimeoutOnTheRealClockSetsTheDeadline(t *testing.T) {
	ctx, cancel := clock.WithTimeout(context.Background(), clock.Real(), time.Hour)
	defer cancel()
	d, ok := ctx.Deadline()
	if !ok || time.Until(d) < 59*time.Minute {
		t.Fatalf("deadline %v, %v; want about an hour from now", d, ok)
	}
}

func TestWithTimeoutEndsWhenTheFakeClockPassesTheDeadline(t *testing.T) {
	c := clocktest.New(t0)
	ctx, cancel := clock.WithTimeout(context.Background(), c, 10*time.Second)
	defer cancel()
	if d, ok := ctx.Deadline(); !ok || !d.Equal(t0.Add(10*time.Second)) {
		t.Fatalf("deadline %v, %v; want %v", d, ok, t0.Add(10*time.Second))
	}
	c.Advance(9 * time.Second)
	if ctx.Err() != nil {
		t.Fatalf("ended early: %v", ctx.Err())
	}
	c.Advance(time.Second)
	select {
	case <-ctx.Done():
	default:
		t.Fatal("not done at the deadline")
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("Err() = %v, want DeadlineExceeded", ctx.Err())
	}
	if !errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		t.Fatalf("Cause() = %v, want DeadlineExceeded", context.Cause(ctx))
	}
}

func TestWithTimeoutCancelReleasesTheTimer(t *testing.T) {
	c := clocktest.New(t0)
	ctx, cancel := clock.WithTimeout(context.Background(), c, time.Minute)
	if c.Waiters() != 1 {
		t.Fatalf("waiters %d, want 1", c.Waiters())
	}
	cancel()
	if c.Waiters() != 0 {
		t.Fatalf("waiters %d after cancel, want 0", c.Waiters())
	}
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("Err() = %v, want Canceled", ctx.Err())
	}
}

func TestWithTimeoutFollowsItsParent(t *testing.T) {
	c := clocktest.New(t0)
	parent, cancelParent := context.WithCancel(context.Background())
	ctx, cancel := clock.WithTimeout(parent, c, time.Minute)
	defer cancel()
	cancelParent()
	<-ctx.Done()
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("Err() = %v, want Canceled", ctx.Err())
	}
}

func TestWithDeadlineInThePastIsDoneAtOnce(t *testing.T) {
	c := clocktest.New(t0)
	ctx, cancel := clock.WithDeadline(context.Background(), c, t0.Add(-time.Second))
	defer cancel()
	select {
	case <-ctx.Done():
	default:
		t.Fatal("a past deadline did not end the context")
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("Err() = %v, want DeadlineExceeded", ctx.Err())
	}
}

func TestSleepWaitsForTheFakeClock(t *testing.T) {
	c := clocktest.New(t0)
	done := make(chan error, 1)
	go func() { done <- clock.Sleep(context.Background(), c, 5*time.Second) }()
	c.BlockUntil(1)
	c.Advance(5 * time.Second)
	if err := <-done; err != nil {
		t.Fatalf("Sleep = %v", err)
	}
	if got := c.Now(); !got.Equal(t0.Add(5 * time.Second)) {
		t.Fatalf("Now = %v", got)
	}
}

func TestSleepStopsWhenTheContextEnds(t *testing.T) {
	c := clocktest.New(t0)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- clock.Sleep(ctx, c, time.Hour) }()
	c.BlockUntil(1)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Sleep = %v, want Canceled", err)
	}
	if c.Waiters() != 0 {
		t.Fatalf("waiters %d, want 0: the timer was not stopped", c.Waiters())
	}
}

func TestSleepOfZeroReturnsAtOnce(t *testing.T) {
	if err := clock.Sleep(context.Background(), clocktest.New(t0), 0); err != nil {
		t.Fatalf("Sleep(0) = %v", err)
	}
}

func TestATimeByTheCalendarCountsASleep(t *testing.T) {
	c := clocktest.NewHost(t0)
	since := c.Now()
	c.Sleep(2 * time.Hour)
	if awake := c.Now().Sub(since); awake != 0 {
		t.Fatalf("time awake over a sleep: %v", awake)
	}
	if got := c.Now().Sub(clock.Calendar(since)); got != 2*time.Hour {
		t.Fatalf("time by the calendar over a sleep of two hours: %v", got)
	}
}
