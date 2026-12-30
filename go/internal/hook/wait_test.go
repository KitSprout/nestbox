package hook

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

// waiter is a run of the hook that waits, with the test's clock.
type waiter struct {
	t      *testing.T
	lay    layout.Layout
	clk    *clocktest.Fake
	parent atomic.Int64
	begun  chan struct{} // it knows who is above it
	done   chan int
	said   bytes.Buffer // read once it has ended
}

func waits(t *testing.T, lay layout.Layout) *waiter {
	w := &waiter{t: t, lay: lay, clk: clocktest.New(t0), begun: make(chan struct{}), done: make(chan int, 1)}
	w.parent.Store(40)
	o := Options{Layout: lay, Clock: w.clk, Stdin: strings.NewReader(`{"session_id":"sess-1","source":"startup"}`), PID: os.Getpid()}
	go func() {
		first := sync.OnceFunc(func() { close(w.begun) })
		w.done <- Wait(context.Background(), o, &w.said, func() int { defer first(); return int(w.parent.Load()) })
	}()
	<-w.begun
	return w
}

// ends waits for its end while the clock goes on by step.
func (w *waiter) ends(step time.Duration) int {
	w.t.Helper()
	code := -1
	clocktest.Until("the end of the hook that waits", func() bool {
		select {
		case code = <-w.done:
			return true
		default:
			w.clk.Advance(step)
			return false
		}
	})
	return code
}

func (w *waiter) wants(code int, said, why string) {
	w.t.Helper()
	tr := traces(w.t, w.lay, w.clk.Now())
	if len(tr) != 1 || tr[0]["event"] != WaitEvent || tr[0]["session"] != "sess-1" {
		w.t.Fatalf("trace %v", tr)
	}
	if got, _ := tr[0]["code"].(string); got != why {
		w.t.Errorf("the trace says %q, want %q", got, why)
	}
	if w.said.String() != said {
		w.t.Errorf("with %d it said %q, want %q", code, w.said.String(), said)
	}
}

func lineOf(line string) func(api.Request) (api.Response, bool) {
	return func(api.Request) (api.Response, bool) {
		r, err := api.Reply(WaitReply{Line: line})
		return r, err == nil
	}
}

func TestTheHookThatWaitsWakesItsSessionWithTheLine(t *testing.T) {
	t.Parallel()
	lay := coretest.TempLayout(t)
	free := make(chan struct{})
	reqs := fakeWarden(t, lay, func(r api.Request) (api.Response, bool) { <-free; return lineOf("nestbox: a line")(r) })
	w := waits(t, lay)
	req := <-reqs
	var a textArgs
	if req.Op != OpWait || req.PV != api.PluginProtocol || req.DecodeArgs(&a) != nil || a.LocalSession != "sess-1" {
		t.Errorf("it asked %+v", req)
	}
	w.clk.Advance(3 * 24 * time.Hour) // however long the warden holds it
	select {
	case code := <-w.done:
		t.Fatalf("it ended with %d before there was a line", code)
	default:
	}
	close(free)
	if code := w.ends(0); code != Wakes {
		t.Errorf("status %d, want %d", code, Wakes)
	}
	w.wants(Wakes, "nestbox: a line\n", "")
}

func TestASecondHookThatWaitsEndsWithoutAWord(t *testing.T) {
	t.Parallel()
	lay := coretest.TempLayout(t)
	fakeWarden(t, lay, lineOf(""))
	w := waits(t, lay)
	if code := w.ends(0); code != 0 {
		t.Errorf("status %d", code)
	}
	w.wants(0, "", "waits_already")
}

// Without a warden, and with one that is starting, it asks again, at most wakeAskAgain
// apart, until there is an answer.
func TestTheHookThatWaitsAsksAgainUntilAWardenIsThere(t *testing.T) {
	t.Parallel()
	lay := coretest.TempLayout(t)
	w := waits(t, lay)
	for range 20 {
		w.clk.Advance(wakeAskAgain)
	}
	var asked atomic.Int64
	fakeWarden(t, lay, func(r api.Request) (api.Response, bool) {
		if asked.Add(1) < 3 {
			return failWith(api.CodeStarting)(r)
		}
		return lineOf("nestbox: a line")(r)
	})
	if code := w.ends(wakeAskAgain); code != Wakes || asked.Load() != 3 {
		t.Errorf("status %d after %d requests", code, asked.Load())
	}
	w.wants(Wakes, "nestbox: a line\n", "")
}

// A session that is killed leaves the program behind below another process: it ends, also
// where the warden still holds its request, and wakes nobody.
func TestTheHookThatWaitsEndsWithItsSession(t *testing.T) {
	t.Parallel()
	for name, there := range map[string]bool{"held by the warden": true, "without a warden": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := coretest.TempLayout(t)
			var reqs <-chan api.Request
			if there {
				reqs = fakeWarden(t, lay, func(api.Request) (api.Response, bool) { return api.Response{}, false })
			}
			w := waits(t, lay)
			if there {
				<-reqs
			}
			w.parent.Store(1)
			if code := w.ends(parentLook); code != 0 {
				t.Errorf("status %d", code)
			}
			w.wants(0, "", "session_gone")
		})
	}
}

// One whose session was gone as it began sees no change above it: the warden, which knows
// no session above it either, refuses it.
func TestTheHookThatWaitsEndsWhereTheWardenRefusesIt(t *testing.T) {
	t.Parallel()
	lay := coretest.TempLayout(t)
	fakeWarden(t, lay, failWith(api.CodeNotAllowed))
	w := waits(t, lay)
	if code := w.ends(0); code != 0 {
		t.Errorf("status %d", code)
	}
	w.wants(0, "", api.CodeNotAllowed)
}

func TestTheHookThatWaitsEndsByItselfBeforeClaudeCodesLimit(t *testing.T) {
	t.Parallel()
	lay := coretest.TempLayout(t)
	reqs := fakeWarden(t, lay, func(api.Request) (api.Response, bool) { return api.Response{}, false })
	w := waits(t, lay)
	<-reqs
	w.clk.Advance(api.WakeTimeout - wakeMargin)
	if code := w.ends(0); code != 0 {
		t.Errorf("status %d", code)
	}
	w.wants(0, "", codeDeadline)
}

type noOutput struct{}

func (noOutput) Write([]byte) (int, error) { return 0, errors.New("closed") }

// Nothing but a line that was written ends it with the status that wakes the session.
func TestOnlyAWrittenLineWakesTheSession(t *testing.T) {
	t.Parallel()
	lay := coretest.TempLayout(t)
	fakeWarden(t, lay, lineOf("nestbox: a line"))
	in := `{"session_id":"sess-1"}`
	for name, code := range map[string]int{
		"standard error is closed": Wait(context.Background(), Options{Layout: lay, Stdin: strings.NewReader(in)}, noOutput{}, os.Getppid),
		"a panic at the end":       Wait(context.Background(), Options{Layout: lay, Stdin: strings.NewReader(in)}, panicWriter{}, os.Getppid),
		"a panic in the input":     Wait(context.Background(), Options{Layout: lay, Stdin: panicReader{}}, &bytes.Buffer{}, os.Getppid),
	} {
		if code != 1 {
			t.Errorf("%s: status %d, want 1", name, code)
		}
	}
	for _, tr := range traces(t, lay, clock.Real().Now()) {
		if tr["outcome"] != logx.Failed {
			t.Errorf("trace %v", tr)
		}
	}
}
