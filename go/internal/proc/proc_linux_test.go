package proc

import (
	"errors"
	"os"
	"testing"
	"time"

	"nestbox/internal/clock"
)

// hostClock is a host whose clock can be set, and the time since its boot.
type hostClock struct {
	now time.Time
	up  time.Duration
	err error
}

func (h *hostClock) read() (time.Time, time.Duration, error) { return h.now, h.up, h.err }

func (h *hostClock) pass(d time.Duration) { h.now, h.up = h.now.Add(d), h.up+d }

// Each start is what the clock said then, however often it was set forward or back
// before the process started and since: a program that runs for days sees the new ones
// right and keeps the ones it knows.
func TestAStartIsWhatTheClockSaidThenHoweverItIsSet(t *testing.T) {
	t.Parallel()
	h := &hostClock{now: time.Date(2027, 3, 2, 8, 0, 0, 0, time.UTC), up: time.Hour}
	s := starts{seen: map[int]seenStart{}}
	want := map[int]time.Time{}
	ticks := map[int]int64{}
	for pid, set := range []time.Duration{0, 3 * time.Second, 27 * time.Hour, -time.Hour, time.Millisecond} {
		h.now = h.now.Add(set)
		want[pid], ticks[pid] = h.now, int64(h.up/(time.Second/clockTicks))
		h.pass(200 * time.Millisecond) // it is first seen a little later
		s.of(pid, ticks[pid], h.read)
		h.pass(24 * time.Hour)
		for p := range want {
			if got := s.of(p, ticks[p], h.read); !SameStart(got, want[p]) {
				t.Errorf("after the clock was set by %s: process %d started at %s, want %s", set, p, got, want[p])
			}
		}
	}
	// Another process with the number of an earlier one has a start of its own.
	born := h.now
	if got := s.of(0, int64(h.up/(time.Second/clockTicks)), h.read); !SameStart(got, born) {
		t.Errorf("the next process of the number started at %s, want %s", got, born)
	}
}

// A clock that cannot be read gives no start, and none is kept of it.
func TestAStartThatCannotBeReadIsNotKept(t *testing.T) {
	t.Parallel()
	h := &hostClock{now: time.Date(2027, 3, 2, 8, 0, 0, 0, time.UTC), up: time.Hour, err: errors.New("no clock")}
	s := starts{seen: map[int]seenStart{}}
	if got := s.of(7, 100, h.read); !got.IsZero() || len(s.pids()) != 0 {
		t.Errorf("start %s, kept %v", got, s.pids())
	}
	h.err = nil
	if got := s.of(7, 100, h.read); !got.Equal(h.now.Add(time.Second - time.Hour)) {
		t.Errorf("start %s", got)
	}
}

// The start of a real process is that of this moment, by the calendar alone, and is
// forgotten once the process is gone.
func TestTheStartOfAProcessIsKeptWhileItRuns(t *testing.T) {
	before := clock.Real().Now()
	cmd := startSleeper(t, "", nil)
	i, err := System().Get(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if d := i.Start.Sub(before.Round(0)); d < -100*time.Millisecond || d > time.Minute || i.Start != i.Start.Round(0) {
		t.Errorf("started %s after the look before it", d)
	}
	kept := func(pid int) bool {
		started.mu.Lock()
		defer started.mu.Unlock()
		_, ok := started.seen[pid]
		return ok
	}
	if !kept(cmd.Process.Pid) {
		t.Fatal("its start is not kept")
	}
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
	if _, err := System().List(); err != nil {
		t.Fatal(err)
	}
	if kept(cmd.Process.Pid) || !kept(os.Getpid()) {
		t.Errorf("kept: the one that is gone %v, this one %v", kept(cmd.Process.Pid), kept(os.Getpid()))
	}
}
