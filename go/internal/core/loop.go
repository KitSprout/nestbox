package core

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
)

// A handler holds the one loop: nothing else is answered meanwhile. One
// slower than slowHandlerWarn is what a person notices and logs a warn
// record; one slower than slowHandlerDebug, which a loaded host makes
// common, logs a debug record.
const (
	slowHandlerWarn  = 1 * time.Second
	slowHandlerDebug = 100 * time.Millisecond
)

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

// Timer is a timer of the loop. Stop cancels it; a stopped or fired timer is
// re-armed with a new At.
type Timer struct {
	due   time.Time
	phase Phase
	seq   uint64
	name  string
	f     func()
	index int // in the heap; -1 when not armed
	w     *Warden
}

// Stop cancels the timer; it reports whether it was armed.
func (t *Timer) Stop() bool {
	if t == nil || t.index < 0 {
		return false
	}
	heap.Remove(&t.w.timers, t.index)
	t.w.armClock()
	return true
}

// Due is the time the timer fires.
func (t *Timer) Due() time.Time { return t.due }

type timerHeap []*Timer

func (h timerHeap) Len() int { return len(h) }
func (h timerHeap) Less(i, j int) bool {
	if !h[i].due.Equal(h[j].due) {
		return h[i].due.Before(h[j].due)
	}
	if h[i].phase != h[j].phase {
		return h[i].phase < h[j].phase
	}
	return h[i].seq < h[j].seq
}
func (h timerHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index, h[j].index = i, j
}
func (h *timerHeap) Push(x any) {
	t := x.(*Timer)
	t.index = len(*h)
	*h = append(*h, t)
}
func (h *timerHeap) Pop() any {
	old := *h
	t := old[len(old)-1]
	old[len(old)-1] = nil
	t.index = -1
	*h = old[:len(old)-1]
	return t
}

// at arms a timer of the loop.
func (w *Warden) at(t time.Time, p Phase, name string, f func()) *Timer {
	w.seq++
	tm := &Timer{due: t, phase: p, seq: w.seq, name: name, f: f, w: w, index: -1}
	heap.Push(&w.timers, tm)
	w.armClock()
	return tm
}

// armClock keeps one clock timer for the earliest due loop timer. When it
// fires it posts a tick; the tick runs every due timer in order of due time,
// phase and registration.
func (w *Warden) armClock() {
	if len(w.timers) == 0 {
		if w.clockTimer != nil {
			w.clockTimer.Stop()
			w.clockTimer = nil
		}
		return
	}
	due := w.timers[0].due
	if w.clockTimer != nil && w.clockDue.Equal(due) {
		return
	}
	if w.clockTimer != nil {
		w.clockTimer.Stop()
	}
	w.clockDue = due
	d := due.Sub(w.clk.Now())
	if d <= 0 {
		// Due already: tick after the current message.
		w.clockTimer, w.clockDue = nil, time.Time{}
		w.q.post(w.tick)
		return
	}
	w.clockTimer = w.clk.AfterFunc(d, func() { w.q.post(w.tick) })
}

func (w *Warden) tick() {
	// Stopping a timer that already fired does nothing; one armed since by a
	// message that ran before this tick must not be left running.
	if w.clockTimer != nil {
		w.clockTimer.Stop()
		w.clockTimer = nil
	}
	now := w.clk.Now()
	// Only the timers armed before this tick run in it: one that re-arms
	// itself at a time already past runs in the next tick, so the loop's
	// other messages and its runaway bound see it.
	for n := len(w.timers); n > 0 && len(w.timers) > 0 && !w.timers[0].due.After(now); n-- {
		t := heap.Pop(&w.timers).(*Timer)
		w.handle("core.timer", t.name, t.f)
	}
	w.armClock()
}

// work runs fn off the loop and posts its result to done. With inline
// workers (component tests) fn runs as a message of the loop itself, so the
// test knows the loop is quiet when the queue is empty.
func (w *Warden) work(name string, timeout time.Duration, fn func(context.Context) (any, error), done func(any, error)) {
	run := func() (out any, err error) {
		ctx, cancel := context.Background(), func() {}
		if timeout > 0 {
			ctx, cancel = clock.WithTimeout(ctx, w.clk, timeout)
		}
		defer cancel()
		defer func() {
			if r := recover(); r != nil {
				err = logx.Code(fmt.Errorf("worker %s: %v", name, r), "worker_panic")
			}
		}()
		return fn(ctx)
	}
	if w.inline {
		w.q.post(func() {
			out, err := run()
			w.q.post(func() { w.handle("core.worker", name, func() { done(out, err) }) })
		})
		return
	}
	w.q.workers(1)
	go func() {
		out, err := run()
		w.q.post(func() {
			w.q.workers(-1)
			w.handle("core.worker", name, func() { done(out, err) })
		})
	}()
}

// handle runs one handler, timing it and keeping a panic from ending the
// loop.
func (w *Warden) handle(op, name string, f func()) {
	start := w.clk.Now()
	defer func() {
		if r := recover(); r != nil {
			w.log.Error(op, logx.Code(fmt.Errorf("%s: %v", name, r), "handler_panic"), "a handler failed")
		}
		switch d := w.clk.Now().Sub(start); {
		case d >= slowHandlerWarn:
			w.log.Warn(op, "slow_handler", "a handler held the loop", "name", name, "ms", d.Milliseconds())
		case d > slowHandlerDebug:
			w.log.Debug(op, "a handler was slow", "name", name, "ms", d.Milliseconds())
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
func (w *Warden) RunPending() int {
	n := 0
	for {
		batch := w.q.take()
		if len(batch) == 0 {
			w.afterIteration()
			if len(w.q.take0()) == 0 {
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
func (w *Warden) Quiet() bool {
	return len(w.q.take0()) == 0 && w.q.workers(0) == 0
}

// afterIteration does what is collected over an iteration: the desired state
// is sent to the keeper once, however many holds and specs changed.
func (w *Warden) afterIteration() {
	if w.stateDirty {
		w.pushState()
	}
}

// Run starts the warden if Start was not called, then runs the loop until
// ctx ends, and closes it.
func (w *Warden) Run(ctx context.Context) error {
	if !w.started {
		if err := w.Start(ctx); err != nil {
			return err
		}
	}
	defer w.Close()
	for {
		w.RunPending()
		select {
		case <-ctx.Done():
			return nil
		case <-w.exitCh:
			// The answer that asked for the end is on its way out first.
			_ = clock.Sleep(ctx, w.clk, exitGrace)
			return nil
		case <-w.q.wake:
		}
	}
}

// exitGrace is how long the warden waits, after a module asked it to end,
// for the answers already given to leave through the socket.
const exitGrace = 500 * time.Millisecond

// exit asks the warden to end; the keeper starts it again. Waiting actions
// stay as they are, to be carried out by the next warden.
func (w *Warden) exit() {
	if w.exiting {
		return
	}
	w.exiting = true
	// The keeper learns the end is asked for, so it does not count it as a failed start of a warden on trial.
	w.sendKeeper(ipc.Message{Type: ipc.TypeWardenEnding}, nil)
	w.log.Info("core.exit", "a module asked the warden to end; the keeper starts it again")
	close(w.exitCh)
}

// Exiting reports whether a module asked the warden to end.
func (w *Warden) Exiting() bool { return w.exiting }

// post puts a message on the loop's queue; any goroutine may call it.
func (w *Warden) post(m message) { w.q.post(m) }

// subscriber is one registered function with its phase and order.
type subscriber[F any] struct {
	phase  Phase
	seq    uint64
	module string
	fn     F
}

func sortSubs[F any](s []subscriber[F]) {
	sort.SliceStable(s, func(i, j int) bool {
		if s[i].phase != s[j].phase {
			return s[i].phase < s[j].phase
		}
		return s[i].seq < s[j].seq
	})
}

var errStarted = errors.New("the warden is already started")
