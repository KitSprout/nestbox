package sessions_test

import (
	"testing"
	"time"

	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

func (w *world) atStop(session string) bool {
	w.t.Helper()
	is := false
	if err := w.c.Tx(func(tx *store.Tx) error {
		all, err := records.Sessions(w.c, tx)
		for _, s := range all {
			is = is || s.ID == session && s.OpenAtStop
		}
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	return is
}

func (w *world) starts(id string) {
	w.Signal("web", id, "SessionStart", map[string]string{"source": "startup"})
}

func (w *world) endsNow(id string) {
	w.Signal("web", id, "SessionEnd", map[string]string{"reason": "other"})
}

// endedAt is an end that its hook could not tell and left in the spool.
func (w *world) endedAt(id string, at time.Time) {
	writeSpool(w.t, w.Layout, "s-"+id, "SessionEnd", at, id, map[string]any{"reason": "other"})
}

// startsAgain is the service with a process that starts now.
func (w *world) startsAgain() {
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: servicePID + 1, Start: w.Clock.Now()})
	w.Settle()
}

func (w *world) serviceStops() {
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
	w.Settle()
}

func TestWhichSessionsWereOpenUntilTheirServiceStopped(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.352", nil)
	want := func(when string, a, b, c bool) {
		t.Helper()
		if got := [3]bool{w.atStop("cse_a"), w.atStop("cse_b"), w.atStop("cse_c")}; got != [3]bool{a, b, c} {
			t.Errorf("%s: %v", when, got)
		}
	}
	for _, id := range []string{"cse_a", "cse_b", "cse_c"} {
		w.starts(id)
	}
	want("open", true, true, true)
	w.endsNow("cse_a") // by itself, while the service runs on
	w.Advance(5 * time.Minute)
	want("one has ended", false, true, true)
	w.endsNow("cse_b")
	w.Advance(5 * time.Second)
	w.serviceStops()
	want("the service stopped", false, true, true) // c's end was not heard yet
	w.endsNow("cse_c")
	want("and its last session was heard", false, true, true)
	w.Restart()
	w.c = w.v.c
	want("after a restart of the warden", false, true, true)

	// The next run of the same account has c alone.
	w.serviceUp()
	w.Settle()
	w.starts("cse_c")
	w.Advance(5 * time.Minute)
	want("while it runs", false, true, true)
	w.serviceStops()
	want("after its stop", false, false, true)
}

// Under another account the service ran since: what was open under the one before counts.
func TestASessionOpenAtTheLastStopUnderItsAccountCountsAfterAnothersRun(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.352", nil)
	w.c.Publish(facts.SetAccount("aa"))
	w.Settle()
	w.starts("cse_a")
	if err := w.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`UPDATE sessions SET organization = 'aa' WHERE id = 'cse_a'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w.endsNow("cse_a")
	w.serviceStops()
	w.c.Publish(facts.SetAccount("bb"))
	w.Advance(time.Second)
	w.startsAgain()
	w.Advance(5 * time.Hour)
	w.serviceStops()
	w.c.Publish(facts.SetAccount("aa"))
	w.Settle()
	if !w.atStop("cse_a") {
		t.Error("a run of another account's took it away")
	}
}

// A session whose end was never heard counts as open until its service stopped, whether it
// is not resumed in time or its folder is disabled; a run since then says otherwise.
func TestASessionWhoseEndWasNotHeardWasOpenUntilTheStop(t *testing.T) {
	t.Parallel()
	for what, c := range map[string]struct {
		then func(w *world)
		want bool
	}{
		"not resumed in time": {func(w *world) {
			w.serviceStops()
			w.Advance(5 * time.Hour)
		}, true},
		"not resumed by the run since": {func(w *world) {
			w.serviceStops()
			w.Advance(time.Minute)
			w.startsAgain()
			w.Advance(5 * time.Hour)
		}, false},
		"disabled": {func(w *world) {
			w.SetEnabled("web", false)
			w.Settle()
			w.serviceStops()
		}, true},
	} {
		w := newWorld(t, "2.1.352", nil)
		w.starts("cse_a")
		c.then(w)
		if n := len(w.c.Facts().Sessions("web")); n != 0 {
			t.Fatalf("%s: %d sessions are still open", what, n)
		}
		if got := w.atStop("cse_a"); got != c.want {
			t.Errorf("%s: %v", what, got)
		}
	}
}

// The end of a session is heard once its service, or the whole of nestbox, runs again.
func TestAnEndHeardLateIsThatOfTheStop(t *testing.T) {
	t.Parallel()
	for what, c := range map[string]struct {
		stops func(w *world, end func())
		want  bool
	}{
		"by the next warden, before the keeper told of a service": {func(w *world, end func()) {
			w.RestartKeeper()
			w.c = w.v.c
			end()
		}, true},
		"heard as nestbox stops": {func(w *world, end func()) {
			end()
			w.RestartKeeper()
			w.c = w.v.c
		}, true},
		"once the service runs again": {func(w *world, end func()) {
			at := w.Clock.Now()
			w.serviceStops()
			w.Advance(2 * time.Second)
			w.startsAgain()
			w.Advance(time.Second)
			w.endedAt("cse_a", at)
		}, true},
		"of one that ended long before the stop": {func(w *world, end func()) {
			at := w.Clock.Now()
			w.Advance(10 * time.Minute)
			w.serviceStops()
			w.endedAt("cse_a", at)
		}, false},
	} {
		w := newWorld(t, "2.1.352", nil)
		w.starts("cse_a")
		w.Advance(time.Minute)
		c.stops(w, func() { w.endsNow("cse_a") })
		w.Advance(5 * time.Minute)
		if got := w.atStop("cse_a"); got != c.want {
			t.Errorf("%s: %v", what, got)
		}
	}
}
