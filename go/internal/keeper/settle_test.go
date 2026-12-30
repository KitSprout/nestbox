package keeper

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
)

// blocked has path not be written until the function it returns is called: what stands there
// is moved away, and a folder with a file in it stands in its place.
func blocked(t *testing.T, path string) (free func()) {
	t.Helper()
	was := path + ".was"
	if err := os.Rename(path, was); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "full"), 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(was, path); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
}

// names says whether the file at path has the process of p.
func names(path string, p ipc.ServiceProc) bool {
	for _, l := range statefile.ReadProcesses(path) {
		if l.PID == p.PID {
			return true
		}
	}
	return false
}

// A service that starts while the keeper cannot write one of its two files, or either, is in
// both a moment after they can be written, without anything else happening. A keeper that is
// killed then leaves nothing that the next one does not know.
func TestAServiceStartedWhileNothingCanBeWrittenIsWrittenDownLater(t *testing.T) {
	t.Parallel()
	state := func(l layout.Layout) string { return l.KeeperFile() }
	starts := func(l layout.Layout) string { return l.KeeperStarted() }
	for name, files := range map[string][]func(layout.Layout) string{
		"the state": {state}, "the starts": {starts}, "both": {state, starts},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLayout(t)
			h := startHarness(t, l)
			h.hello()
			h.startAll("1", shSpec("a", sleepy))
			var free []func()
			for _, f := range files {
				free = append(free, blocked(t, f(l)))
			}
			h.setState("2", []ipc.LaunchSpec{shSpec("a", sleepy), shSpec("b", sleepy)}, nil)
			b := h.waitState("b", ipc.StateRunning)
			for range 3 { // tried in vain
				h.clk.BlockUntil(1)
				h.clk.Advance(settleRetry)
			}
			h.clk.BlockUntil(1)
			if n := len(h.findRecords("keeper.state", attrs("err", "state_write_failed"))); n > 4 {
				t.Errorf("%d records of the state that is not written", n)
			}
			for _, f := range free {
				f()
			}
			h.clk.Advance(settleRetry)
			for _, path := range []string{l.KeeperFile(), l.KeeperStarted()} {
				eventually(t, filepath.Base(path)+" has the service", func() bool { return names(path, b) })
			}
			h.stillWaiting(0, "nothing is owed any more")
		})
	}
}

// The same with the end of it: the keeper killed, the next one ends the service.
func TestAServiceStartedWhileNothingCouldBeWrittenIsEndedByTheNextKeeper(t *testing.T) {
	t.Parallel()
	l, sp := newLayout(t), shSpec("a", sleepy)
	killed, clk := quietKeeper(l)
	free := []func(){blocked(t, l.KeeperFile()), blocked(t, l.KeeperStarted())}
	killed.applyDesired(statefile.Desired{Specs: []ipc.LaunchSpec{sp}})
	var ev ipc.ServiceProc
	for ev.State != ipc.StateRunning {
		ev = <-killed.events
		killed.onServiceState(ev)
	}
	t.Cleanup(func() { _ = sysProcs.KillGroup(ev.PGID, syscall.SIGKILL) })
	killed.groups.end(func(int) {}) // it starts none any more
	for _, f := range free {
		f()
	}
	clk.Advance(settleRetry)
	select {
	case <-killed.settle.c():
		killed.settle.fire()
	default:
		t.Error("nothing is tried again")
	}
	h := startHarness(t, l)
	h.hello()
	if proc.Alive(sysProcs, ev.PID, ev.Start) {
		t.Errorf("the service goes on; log:\n%s", h.logText())
	}
}

// The keeper that is asked to stop tries it again too, while a service that takes long to
// end still runs.
func TestAStoppingKeeperStillWritesDownWhatRuns(t *testing.T) {
	t.Parallel()
	l := newLayout(t)
	h := startHarness(t, l)
	h.hello()
	free := []func(){blocked(t, l.KeeperFile()), blocked(t, l.KeeperStarted())}
	stubborn, deaf := stubbornSpec(l, "a")
	a := h.startAll("1", stubborn)[0]
	eventually(t, "the trap", deaf)
	h.cancel()
	h.waitRecord("keeper.stop", nil)
	for _, f := range free {
		f()
	}
	eventually(t, "the stop's own wait beside that of the next try", func() bool { return h.clk.Waiters() >= 2 })
	h.clk.Advance(settleRetry)
	for _, path := range []string{l.KeeperFile(), l.KeeperStarted()} {
		eventually(t, filepath.Base(path)+" has the service", func() bool { return names(path, a) })
	}
	h.stop()
	h.wasKilled()
}

// The state taken over from an earlier version's file is written into the keeper's own once
// that can be.
func TestAStateTakenOverIsWrittenOnceThatCanBe(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("the superuser writes everywhere")
	}
	l := newLayout(t)
	if err := putFile(l.KeeperState(), olderState); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(l.KeeperFile())
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	k, clk := quietKeeper(l)
	st, err := k.openState(nil)
	if err != nil || len(st.Desired.Specs) == 0 {
		t.Fatalf("%+v, %v", st, err)
	}
	k.st = st
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	clk.Advance(settleRetry)
	select {
	case <-k.settle.c():
		k.settle.fire()
	default:
		t.Fatal("nothing is tried again")
	}
	if own := readState(t, l); len(own.Desired.Specs) != len(st.Desired.Specs) {
		t.Errorf("written: %+v", own)
	}
}
