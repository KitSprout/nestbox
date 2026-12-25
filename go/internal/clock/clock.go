// Package clock is nestbox's only source of time. Every component that reads
// the time, waits or sets a deadline is given a Clock, so tests move a fake
// clock (package clocktest) instead of waiting, and timers fire at the moment
// they are due rather than on a poll. This is the one package allowed to call
// the time functions that read or wait on the system clock.
package clock

import (
	"context"
	"errors"
	"time"
)

// Clock is the time source every nestbox component takes.
type Clock interface {
	// Now returns the current time.
	Now() time.Time
	// NewTimer returns a timer that delivers the time on C once d has passed.
	NewTimer(d time.Duration) Timer
	// NewTicker returns a ticker that delivers the time on C every d.
	NewTicker(d time.Duration) Ticker
	// AfterFunc calls f once d has passed. The returned timer's C is nil.
	AfterFunc(d time.Duration, f func()) Timer
}

// Timer fires once. Stop and Reset follow time.Timer: after either returns, no
// value from before the call is received on C.
type Timer interface {
	C() <-chan time.Time
	Stop() bool
	Reset(d time.Duration) bool
}

// Ticker delivers ticks on C until stopped; a slow reader loses ticks.
type Ticker interface {
	C() <-chan time.Time
	Stop()
	Reset(d time.Duration)
}

// Calendar is t as a time by the calendar. A time from Now also carries a
// monotonic reading, which stands still while the host sleeps: what lies
// between two such times is the time the host was awake, the measure for how
// long a process has been silent. What is due by the clock on the wall, such as
// a daily check, or is told to people, such as how long the host was away, is
// counted from a time by the calendar.
func Calendar(t time.Time) time.Time { return t.Round(0) }

// Real returns the system clock. Adapters that must wait in real time even in
// tests (a socket deadline, a child process) are given this one explicitly.
func Real() Clock { return realClock{} }

type realClock struct{}

func (realClock) Now() time.Time                   { return time.Now() }
func (realClock) NewTimer(d time.Duration) Timer   { return realTimer{time.NewTimer(d)} }
func (realClock) NewTicker(d time.Duration) Ticker { return realTicker{time.NewTicker(d)} }
func (realClock) AfterFunc(d time.Duration, f func()) Timer {
	return realTimer{time.AfterFunc(d, f)}
}

type realTimer struct{ t *time.Timer }

func (r realTimer) C() <-chan time.Time        { return r.t.C }
func (r realTimer) Stop() bool                 { return r.t.Stop() }
func (r realTimer) Reset(d time.Duration) bool { return r.t.Reset(d) }

type realTicker struct{ t *time.Ticker }

func (r realTicker) C() <-chan time.Time   { return r.t.C }
func (r realTicker) Stop()                 { r.t.Stop() }
func (r realTicker) Reset(d time.Duration) { r.t.Reset(d) }

// WithTimeout is context.WithTimeout measured on clk.
func WithTimeout(parent context.Context, clk Clock, d time.Duration) (context.Context, context.CancelFunc) {
	return WithDeadline(parent, clk, clk.Now().Add(d))
}

// WithDeadline is context.WithDeadline measured on clk: the context ends with
// context.DeadlineExceeded when clk reaches deadline, or earlier when parent
// ends or cancel is called.
func WithDeadline(parent context.Context, clk Clock, deadline time.Time) (context.Context, context.CancelFunc) {
	if _, ok := clk.(realClock); ok {
		return context.WithDeadline(parent, deadline)
	}
	if pd, ok := parent.Deadline(); ok && pd.Before(deadline) {
		// The parent ends first; its own deadline governs.
		return context.WithCancel(parent)
	}
	inner, cancel := context.WithCancelCause(parent)
	c := &deadlineCtx{Context: inner, deadline: deadline}
	d := deadline.Sub(clk.Now())
	if d <= 0 {
		cancel(context.DeadlineExceeded)
		return c, func() { cancel(context.Canceled) }
	}
	t := clk.AfterFunc(d, func() { cancel(context.DeadlineExceeded) })
	return c, func() {
		t.Stop()
		cancel(context.Canceled)
	}
}

// deadlineCtx reports its deadline and reads as DeadlineExceeded once the
// clock passed it. Contexts derived from it report context.Canceled with
// context.DeadlineExceeded as their cause.
type deadlineCtx struct {
	context.Context
	deadline time.Time
}

func (c *deadlineCtx) Deadline() (time.Time, bool) { return c.deadline, true }

func (c *deadlineCtx) Err() error {
	err := c.Context.Err()
	if err != nil && errors.Is(context.Cause(c.Context), context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return err
}

// Sleep waits d on clk, or until ctx ends, whichever comes first, and returns
// ctx's error in the second case.
func Sleep(ctx context.Context, clk Clock, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := clk.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
