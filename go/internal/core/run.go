package core

import (
	"context"
	"errors"
	"sort"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/ipc"
)

// The warden's loop is in Loop; these are its ways to it.

func (w *Warden) at(t time.Time, p Phase, name string, f func()) *Timer {
	return w.loop.At(t, p, name, f)
}

// post puts a message on the loop's queue; any goroutine may call it.
func (w *Warden) post(m func()) { w.loop.Post(m) }

func (w *Warden) work(name string, timeout time.Duration, fn func(context.Context) (any, error), done func(any, error)) {
	w.loop.Work(name, timeout, fn, done)
}

func (w *Warden) handle(op, name string, f func()) { w.loop.Handle(op, name, f) }

// RunPending handles queued messages until the queue is empty, or RunawayLimit
// have been handled, and returns how many it handled. Run calls it whenever messages
// arrive; component tests call it to run the loop until it is quiet.
func (w *Warden) RunPending() int { return w.loop.RunPending() }

// Quiet reports whether nothing is queued and no worker runs.
func (w *Warden) Quiet() bool { return w.loop.Quiet() }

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
	defer func() { w.give(w.notifySubs[NotifyEnding], nil) }()
	for {
		w.RunPending()
		select {
		case <-ctx.Done():
			w.lastAnswers()
			return nil
		case <-w.exitCh:
			// The answer that asked for the end is on its way out first.
			_ = clock.Sleep(ctx, w.clk, exitGrace)
			return nil
		case <-w.loop.Woken():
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
