// Package loop is the warden's one loop: what is posted to it runs one after the other,
// so what belongs to the loop needs no lock. It keeps the timers and brings back what the
// workers found.
package loop

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/logx"
)

// A handler holds the one loop: nothing else is answered meanwhile.
const (
	// slowHandlerWarn: a handler slower than this is what a person notices and
	// logs a warn record.
	//
	//nestbox:fixed slow_handler_warn
	slowHandlerWarn = 1 * time.Second
	// slowHandlerDebug: one slower than this, which a loaded host makes common,
	// logs a debug record.
	//
	//nestbox:fixed slow_handler_debug
	slowHandlerDebug = 100 * time.Millisecond
)

// Loop runs what is posted to it, one after the other, and its timers.
type Loop struct {
	o   Options
	clk clock.Clock
	log *logx.Logger
	q   *queue
	// timers are the armed timers in no order: they are a few dozen, and which
	// comes first changes when the host sleeps, a time only some of them count.
	timers     []*Timer
	clockTimer clock.Timer
	seq        uint64
}

// Options are what a Loop is built with.
type Options struct {
	Clock clock.Clock
	Log   *logx.Logger
	// Inline and InlineTakes are the warden's InlineWorkers and InlineTakes.
	Inline      bool
	InlineTakes func(name string) time.Duration
	// After does what is collected over an iteration, once the queue is empty. It is
	// always given.
	After func()
}

// New is a loop with nothing to do.
func New(o Options) *Loop {
	return &Loop{o: o, clk: o.Clock, log: o.Log, q: newQueue()}
}

// Post puts a message on the loop's queue; any goroutine may call it.
func (l *Loop) Post(m func()) { l.q.post(m) }

// Woken gets a value once something was posted to an empty queue.
func (l *Loop) Woken() <-chan struct{} { return l.q.wake }

// Stop stops the clock timer that wakes the loop for its timers.
func (l *Loop) Stop() {
	if l.clockTimer != nil {
		l.clockTimer.Stop()
	}
}

// message is one thing for the loop to handle.
type message func()

// queue is the loop's inbox, where the keeper reader, the socket's
// connections and the workers post. Beside it other goroutines read only what
// the warden keeps in atomic fields.
type queue struct {
	mu      sync.Mutex
	items   []message
	wake    chan struct{}
	working int // workers running on goroutines
}

func newQueue() *queue { return &queue{wake: make(chan struct{}, 1)} }

func (q *queue) post(m message) {
	q.mu.Lock()
	q.items = append(q.items, m)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *queue) take() []message {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.items
	q.items = nil
	return out
}

func (q *queue) workers(delta int) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.working += delta
	return q.working
}

// Phase orders the work of different modules that falls on the same moment:
// subscribers of one notification and timers due at the same time run in
// phase order, then in the order they were registered.
type Phase int

const (
	Observe Phase = iota + 1 // read the world: process states, files, signals
	Judge                    // decide from what was observed: online, idle
	Act                      // carry out: restarts, rollouts, applies
	Report                   // tell: status, events
)

// Timer is a timer of the loop. Stop cancels it; a stopped or fired timer is
// re-armed with a new At.
type Timer struct {
	due time.Time
	// awake is when the host will have been awake for as long as the timer
	// had left when it was armed.
	awake time.Time
	phase Phase
	seq   uint64
	name  string
	f     func()
	index int // among the armed timers; -1 when not armed
	l     *Loop
}

// Stop cancels the timer; it reports whether it was armed.
func (t *Timer) Stop() bool {
	if t == nil || t.index < 0 {
		return false
	}
	t.l.disarm(t)
	t.l.armClock()
	return true
}

// Due is the time the timer fires.
func (t *Timer) Due() time.Time { return t.due }

// left is the time until the timer is due, by the clock its time is meant for:
// a time from Now by the time the host is awake, a time by the calendar
// (clock.Calendar) by the wall clock. A wall clock set back does not hold up a
// timer by the calendar: it is due at the latest once the host has been awake
// for as long as it had left. A handler that then finds nothing to do by the
// calendar arms it again with time left.
func (t *Timer) left(now time.Time) time.Duration {
	return min(t.due.Sub(now), t.awake.Sub(now))
}

// before says whether the timer runs before u in a tick at now: the one that
// has been due for longer, then by phase, then in the order they were armed.
func (t *Timer) before(u *Timer, now time.Time) bool {
	if a, b := t.left(now), u.left(now); a != b {
		return a < b
	}
	if t.phase != u.phase {
		return t.phase < u.phase
	}
	return t.seq < u.seq
}

// At arms a timer of the loop.
func (l *Loop) At(t time.Time, p Phase, name string, f func()) *Timer {
	l.seq++
	now := l.clk.Now()
	tm := &Timer{due: t, awake: now.Add(t.Sub(now)), phase: p, seq: l.seq, name: name, f: f, l: l, index: len(l.timers)}
	l.timers = append(l.timers, tm)
	l.armClock()
	return tm
}

// disarm takes a timer out of the armed ones.
func (l *Loop) disarm(t *Timer) {
	last := len(l.timers) - 1
	l.timers[t.index] = l.timers[last]
	l.timers[t.index].index = t.index
	l.timers[last] = nil
	l.timers = l.timers[:last]
	t.index = -1
}

// calendarLook is how long the loop waits at most on a host's own clock. Its
// clock timer stands still while the host sleeps, so what came due by the
// calendar meanwhile is found by looking.
//
//nestbox:fixed calendar_look
const calendarLook = time.Minute

// armClock keeps one clock timer for the timer that is due next. When it fires
// it posts a tick, which runs every timer that is due.
func (l *Loop) armClock() {
	if l.clockTimer != nil {
		l.clockTimer.Stop()
		l.clockTimer = nil
	}
	if len(l.timers) == 0 {
		return
	}
	now := l.clk.Now()
	next := l.timers[0].left(now)
	for _, t := range l.timers[1:] {
		next = min(next, t.left(now))
	}
	if next <= 0 {
		// Due already: tick after the current message.
		l.q.post(l.tick)
		return
	}
	if now != clock.Calendar(now) {
		next = min(next, calendarLook)
	}
	l.clockTimer = l.clk.AfterFunc(next, func() { l.q.post(l.tick) })
}

func (l *Loop) tick() {
	// Stopping a timer that already fired does nothing; one armed since by a
	// message that ran before this tick must not be left running.
	if l.clockTimer != nil {
		l.clockTimer.Stop()
		l.clockTimer = nil
	}
	now := l.clk.Now()
	// Only the timers armed before this tick run in it: one that re-arms
	// itself at a time already past runs in the next tick, so the loop's
	// other messages and its runaway bound see it.
	var due []*Timer
	for _, t := range l.timers {
		if t.left(now) <= 0 {
			due = append(due, t)
		}
	}
	sort.Slice(due, func(i, j int) bool { return due[i].before(due[j], now) })
	for _, t := range due {
		if t.index < 0 {
			continue // stopped by one that ran before it
		}
		l.disarm(t)
		l.Handle("core.timer", t.name, t.f)
	}
	l.armClock()
}

// Work runs fn off the loop and posts its result to done. With inline
// workers (component tests) fn runs as a message of the loop itself, so the
// test knows the loop is quiet when the queue is empty.
func (l *Loop) Work(name string, timeout time.Duration, fn func(context.Context) (any, error), done func(any, error)) {
	run := func() (out any, err error) {
		ctx, cancel := context.Background(), func() {}
		if timeout > 0 {
			ctx, cancel = clock.WithTimeout(ctx, l.clk, timeout)
		}
		defer cancel()
		defer func() {
			if r := recover(); r != nil {
				err = logx.Code(fmt.Errorf("worker %s: %v", name, r), "worker_panic")
			}
		}()
		return fn(ctx)
	}
	if l.o.Inline {
		begin := func() {
			out, err := run()
			l.q.post(func() { l.Handle("core.worker", name, func() { done(out, err) }) })
		}
		if l.o.InlineTakes != nil && l.o.InlineTakes(name) > 0 {
			l.At(l.clk.Now().Add(l.o.InlineTakes(name)), Observe, name, begin)
			return
		}
		l.q.post(begin)
		return
	}
	l.q.workers(1)
	go func() {
		out, err := run()
		l.q.post(func() {
			l.q.workers(-1)
			l.Handle("core.worker", name, func() { done(out, err) })
		})
	}()
}

// Handle runs one handler, timing it and keeping a panic from ending the
// loop.
func (l *Loop) Handle(op, name string, f func()) {
	start := l.clk.Now()
	defer func() {
		if r := recover(); r != nil {
			l.log.Error(op, logx.Code(fmt.Errorf("%s: %v", name, r), "handler_panic"), "a handler failed")
		}
		switch d := l.clk.Now().Sub(start); {
		case d >= slowHandlerWarn:
			l.log.Warn(op, "slow_handler", "a handler held the loop", "name", name, "ms", d.Milliseconds())
		case d > slowHandlerDebug:
			l.log.Debug(op, "a handler was slow", "name", name, "ms", d.Milliseconds())
		}
	}()
	f()
}

// RunawayLimit is how many messages one RunPending handles at most: a timer
// that re-arms itself at a time already past would keep it going for good. A
// caller that gets this many back knows the loop does not become quiet.
const RunawayLimit = 10000

// RunPending handles queued messages until the queue is empty, or RunawayLimit
// have been handled, and returns how many it handled. Run calls it whenever messages arrive; component tests
// call it to run the loop until it is quiet.
func (l *Loop) RunPending() int {
	n := 0
	for {
		batch := l.q.take()
		if len(batch) == 0 {
			l.o.After()
			if len(l.q.take0()) == 0 {
				return n
			}
			continue
		}
		for _, m := range batch {
			m()
			n++
		}
		if n >= RunawayLimit {
			return n
		}
	}
}

// take0 reports what is queued without taking it.
func (q *queue) take0() []message {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.items
}

// Quiet reports whether nothing is queued and no worker runs.
func (l *Loop) Quiet() bool {
	return len(l.q.take0()) == 0 && l.q.workers(0) == 0
}
