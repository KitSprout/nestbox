// Package clocktest is the fake clock for tests: time moves only when the test
// calls Advance or AdvanceTo, and every timer, ticker and AfterFunc due on the
// way fires at its own deadline, in deadline order.
package clocktest

import (
	"sort"
	"sync"
	"time"

	"nestbox/internal/clock"
)

// blockUntilLimit is how long BlockUntil waits, in real time, before it fails
// the test by panicking.
const blockUntilLimit = 10 * time.Second

// Fake is a clock.Clock that moves only when told to.
type Fake struct {
	mu  sync.Mutex
	now time.Time
	// host says that Now carries a monotonic reading; awake is that reading:
	// the time passed but for Sleep and SetBack.
	host    bool
	awake   time.Duration
	waiters []*waiter
	seq     int
	changed chan struct{} // closed and replaced whenever the waiters change
}

type waiter struct {
	at     time.Time
	period time.Duration // > 0 for tickers
	ch     chan time.Time
	fn     func() // set for AfterFunc
	seq    int
}

// New returns a fake clock reading start.
func New(start time.Time) *Fake {
	return &Fake{now: start, changed: make(chan struct{})}
}

// NewHost is New with a clock like that of a real host: Now carries a
// monotonic reading, as time.Now does, so what lies between two of its times is
// the time the host was awake, while the times themselves are the wall clock's
// (go doc time, "Monotonic Clocks").
func NewHost(start time.Time) *Fake {
	f := New(start)
	f.host = true
	return f
}

// Now returns the fake time.
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.host {
		return withReading(f.now, f.awake)
	}
	return f.now
}

// Sleep is d of sleep of the host: the wall clock goes on, the monotonic
// reading and the timers stand still.
func (f *Fake) Sleep(d time.Duration) { f.shift(d) }

// SetBack is somebody setting the wall clock back by d: the monotonic reading
// and the timers go on as if nothing had happened.
func (f *Fake) SetBack(d time.Duration) { f.shift(-d) }

// shift moves the wall clock alone.
func (f *Fake) shift(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	for _, w := range f.waiters {
		w.at = w.at.Add(d)
	}
}

// moveLocked moves the clock on to t.
func (f *Fake) moveLocked(t time.Time) {
	f.awake += t.Sub(f.now)
	f.now = t
}

// NewTimer returns a timer that fires once the fake time passes d from now; a
// timer of zero or less fires at once.
func (f *Fake) NewTimer(d time.Duration) clock.Timer {
	t := &fakeTimer{f: f, ch: make(chan time.Time, 1)}
	f.mu.Lock()
	defer f.mu.Unlock()
	t.w = f.armLocked(d, 0, t.ch, nil)
	return t
}

// NewTicker returns a ticker of period d; d must be positive.
func (f *Fake) NewTicker(d time.Duration) clock.Ticker {
	if d <= 0 {
		panic("clocktest: non-positive ticker period")
	}
	t := &fakeTicker{f: f, ch: make(chan time.Time, 1)}
	f.mu.Lock()
	defer f.mu.Unlock()
	t.w = f.armLocked(d, d, t.ch, nil)
	return t
}

// AfterFunc arranges for fn to run once the fake time passes d from now. It
// runs synchronously inside the Advance call that reaches its deadline, with
// Now reading that deadline, so when Advance returns every due function has
// run. A function of zero or less runs at the next Advance.
func (f *Fake) AfterFunc(d time.Duration, fn func()) clock.Timer {
	t := &fakeTimer{f: f, fn: fn}
	f.mu.Lock()
	defer f.mu.Unlock()
	if d < 0 {
		d = 0
	}
	t.w = f.armLocked(d, 0, nil, fn)
	return t
}

// armLocked adds a waiter. A channel timer due now fires at once and is not
// kept.
func (f *Fake) armLocked(d, period time.Duration, ch chan time.Time, fn func()) *waiter {
	f.seq++
	w := &waiter{at: f.now.Add(d), period: period, ch: ch, fn: fn, seq: f.seq}
	if d <= 0 && period == 0 && fn == nil {
		ch <- f.now
		return nil
	}
	f.waiters = append(f.waiters, w)
	f.notifyLocked()
	return w
}

func (f *Fake) notifyLocked() {
	close(f.changed)
	f.changed = make(chan struct{})
}

// removeLocked drops w and reports whether it was waiting.
func (f *Fake) removeLocked(w *waiter) bool {
	for i, x := range f.waiters {
		if x == w {
			f.waiters = append(f.waiters[:i], f.waiters[i+1:]...)
			f.notifyLocked()
			return true
		}
	}
	return false
}

// Advance moves the clock forward by d, firing everything that falls due.
func (f *Fake) Advance(d time.Duration) {
	f.AdvanceTo(f.Now().Add(d))
}

// AdvanceTo moves the clock to end, firing everything due up to and including
// end, each at its own deadline. A time before Now leaves the clock where it
// is.
func (f *Fake) AdvanceTo(end time.Time) {
	f.mu.Lock()
	for {
		next := f.nextDueLocked(end)
		if next == nil {
			break
		}
		f.moveLocked(next.at)
		if next.period > 0 {
			next.at = next.at.Add(next.period)
		} else {
			f.removeLocked(next)
		}
		if next.fn != nil {
			fn := next.fn
			f.mu.Unlock()
			fn()
			f.mu.Lock()
			continue
		}
		select {
		case next.ch <- f.now:
		default: // like time.Ticker, a slow reader loses ticks
		}
	}
	if end = end.Round(0); end.After(f.now) {
		f.moveLocked(end)
	}
	f.notifyLocked()
	f.mu.Unlock()
}

func (f *Fake) nextDueLocked(end time.Time) *waiter {
	var due []*waiter
	for _, w := range f.waiters {
		if !w.at.After(end) {
			due = append(due, w)
		}
	}
	if len(due) == 0 {
		return nil
	}
	sort.Slice(due, func(i, j int) bool {
		if !due[i].at.Equal(due[j].at) {
			return due[i].at.Before(due[j].at)
		}
		return due[i].seq < due[j].seq
	})
	return due[0]
}

// Next returns the earliest deadline of the armed timers, tickers and
// functions, so a test can jump straight to it.
func (f *Fake) Next() (time.Time, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var next time.Time
	for i, w := range f.waiters {
		if i == 0 || w.at.Before(next) {
			next = w.at
		}
	}
	return next, len(f.waiters) > 0
}

// Waiters reports how many timers, tickers and functions are armed.
func (f *Fake) Waiters() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.waiters)
}

// BlockUntil waits until at least n timers, tickers or functions are armed, so
// a test advances only after the code under test, running on another
// goroutine, has armed its timer. It panics after ten seconds of real time,
// which fails the test instead of hanging it.
func (f *Fake) BlockUntil(n int) {
	limit := clock.Real().NewTimer(blockUntilLimit)
	defer limit.Stop()
	for {
		f.mu.Lock()
		count := len(f.waiters)
		ch := f.changed
		f.mu.Unlock()
		if count >= n {
			return
		}
		select {
		case <-ch:
		case <-limit.C():
			panic("clocktest: BlockUntil timed out")
		}
	}
}

// drain empties a buffered channel, so no value from before a Stop or Reset
// is received after it.
func drain(ch chan time.Time) {
	if ch == nil {
		return
	}
	select {
	case <-ch:
	default:
	}
}

type fakeTimer struct {
	f  *Fake
	w  *waiter // nil once fired or stopped
	ch chan time.Time
	fn func()
}

func (t *fakeTimer) C() <-chan time.Time {
	if t.ch == nil {
		return nil
	}
	return t.ch
}

func (t *fakeTimer) Stop() bool {
	t.f.mu.Lock()
	defer t.f.mu.Unlock()
	was := t.w != nil && t.f.removeLocked(t.w)
	t.w = nil
	drain(t.ch)
	return was
}

// Reset re-arms the timer d from now on the same channel.
func (t *fakeTimer) Reset(d time.Duration) bool {
	t.f.mu.Lock()
	defer t.f.mu.Unlock()
	was := t.w != nil && t.f.removeLocked(t.w)
	drain(t.ch)
	if t.fn != nil && d < 0 {
		d = 0
	}
	t.w = t.f.armLocked(d, 0, t.ch, t.fn)
	return was
}

type fakeTicker struct {
	f  *Fake
	w  *waiter
	ch chan time.Time
}

func (t *fakeTicker) C() <-chan time.Time { return t.ch }

func (t *fakeTicker) Stop() {
	t.f.mu.Lock()
	defer t.f.mu.Unlock()
	if t.w != nil {
		t.f.removeLocked(t.w)
		t.w = nil
	}
	drain(t.ch)
}

// Reset changes the period to d, the next tick d from now.
func (t *fakeTicker) Reset(d time.Duration) {
	if d <= 0 {
		panic("clocktest: non-positive ticker period")
	}
	t.f.mu.Lock()
	defer t.f.mu.Unlock()
	if t.w != nil {
		t.f.removeLocked(t.w)
	}
	drain(t.ch)
	t.w = t.f.armLocked(d, d, t.ch, nil)
}
