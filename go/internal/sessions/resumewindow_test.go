package sessions_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

// resumeWindow is how long after its service run ended Claude Code still
// resumes a session of that run.
const resumeWindow = 4 * time.Hour

// jumpTo moves the clock to at in one step, as a warden whose timers all
// fire at once: a walk of hours at the process scan's rhythm would take the
// test too long.
func (w *world) jumpTo(at time.Time) {
	w.Clock.AdvanceTo(at)
	w.Settle()
}

// inStatus reports whether web's status lists the session.
func (w *world) inStatus(id string) bool {
	b, _ := json.Marshal(w.c.Status().Folders["web"]["sessions"].Value)
	return strings.Contains(string(b), `"`+id+`"`)
}

func (w *world) recordOf(id string) (found bool, state string, ended *time.Time) {
	for _, e := range w.list(true) {
		if e.ID == id {
			return true, e.State, e.EndedAt
		}
	}
	return false, "", nil
}

// oldRun registers cse_old under web's first service and ends that service
// while the warden watches; it returns when the run ended.
func (w *world) oldRun() time.Time {
	w.sessionProc(700, "cse_old", coretest.Start)
	w.Signal("web", "cse_old", "SessionStart", nil)
	w.Advance(5 * time.Second)
	w.stopAll(700)
	return w.Clock.Now()
}

// detachKeeper makes what the keeper reports from now on reach no warden,
// as while no warden runs; the next warden start hears the keeper's states
// in its hello.
func (w *world) detachKeeper() { w.Keeper.Attach(nil) }

// The session of the earlier run that neither signals nor runs again
// ends once the window has passed since its run ended, and not before; the
// end raises no event and takes it out of the status. A warden restart in
// between does not restart the window. Should the service resume it after
// all, its signal makes it active again.
func TestAnEarlierRunsSessionWithNoSignalEndsOnlyOnceTheWindowHasPassedSinceTheRunEnded(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	end := w.oldRun()
	w.Advance(time.Minute)
	w.serviceRun(600)
	w.jumpTo(end.Add(3 * time.Hour))
	w.Restart()
	w.Advance(time.Minute)
	events := len(w.Events(true))

	w.jumpTo(end.Add(resumeWindow - time.Minute))
	if _, s, _ := w.recordOf("cse_old"); s != "active" {
		t.Fatalf("state %q before the window passed, want active", s)
	}
	if !w.inStatus("cse_old") {
		t.Fatal("the status no longer lists it before the window passed")
	}

	w.jumpTo(end.Add(resumeWindow))
	found, s, ended := w.recordOf("cse_old")
	if !found || s != "ended" {
		t.Fatalf("state %q once the window passed, want ended (found %v)", s, found)
	}
	if ended == nil || !ended.Equal(end) {
		t.Errorf("end time %v, want the run's end %v", ended, end)
	}
	if w.inStatus("cse_old") {
		t.Error("the status still lists the ended session")
	}
	if n := len(w.Events(true)); n != events {
		t.Errorf("%d events after the end, %d before: the end raises none", n, events)
	}

	w.sessionProcUnder(600, 701, "cse_old")
	w.Signal("web", "cse_old", "SessionStart", map[string]string{"source": "resume"})
	w.Advance(time.Minute)
	if _, s, ended := w.recordOf("cse_old"); s != "active" || ended != nil {
		t.Fatalf("state %q, end %v after a signal, want active with no end", s, ended)
	}
	if !w.inStatus("cse_old") {
		t.Fatal("the status does not list it again")
	}
}

// Untouched by the window: a session of the earlier run that signalled
// in the new run, one the new service runs though it never signals, and one
// of the current run whose process ended while its service runs on.
func TestSessionsThatSignalledOrRanInTheNewRunAndThoseOfTheCurrentRunStay(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(702, "cse_signals", coretest.Start)
	w.Signal("web", "cse_signals", "SessionStart", nil)
	w.sessionProc(703, "cse_runs", coretest.Start)
	w.Signal("web", "cse_runs", "SessionStart", nil)
	w.proc.Remove(702)
	w.proc.Remove(703)
	end := w.oldRun()
	w.Advance(time.Minute)
	w.serviceRun(600)
	w.sessionProcUnder(600, 710, "cse_current")
	w.Signal("web", "cse_current", "SessionStart", nil)
	w.Advance(10 * time.Second)
	w.proc.Remove(710)
	w.jumpTo(w.Clock.Now().Add(time.Hour))
	w.sessionProcUnder(600, 711, "cse_signals")
	w.Signal("web", "cse_signals", "SessionStart", map[string]string{"source": "resume"})
	w.sessionProcUnder(600, 712, "cse_runs")
	w.Advance(10 * time.Second)
	w.proc.Remove(711)
	w.Advance(10 * time.Second)

	w.jumpTo(end.Add(3 * resumeWindow))
	got := w.states()
	if got["cse_old"] != "ended" {
		t.Errorf("cse_old %q, want ended: it neither signalled nor ran", got["cse_old"])
	}
	for _, id := range []string{"cse_signals", "cse_runs", "cse_current"} {
		if got[id] != "active" {
			t.Errorf("%s %q, want active", id, got[id])
		}
	}
}

// Nothing recorded the run's end: the warden, the keeper and the service
// all stopped together (an uninstall that kept the data, or a reboot). The
// new service's start is the first fact that the earlier run is over, so the
// window counts from there.
func TestAnEarlierRunWhoseEndNobodySawCountsFromTheNewServicesStart(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_old", coretest.Start)
	w.Signal("web", "cse_old", "SessionStart", nil)
	w.jumpTo(w.Clock.Now().Add(time.Hour))
	w.detachKeeper()
	w.proc.Remove(700)
	w.jumpTo(w.Clock.Now().Add(2 * time.Hour))
	start := w.Clock.Now()
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: 600, Start: start})
	w.Advance(time.Minute)
	w.Restart()
	w.Advance(time.Minute)

	w.jumpTo(start.Add(resumeWindow - time.Minute))
	if _, s, _ := w.recordOf("cse_old"); s != "active" {
		t.Fatalf("state %q before the window passed from the new start, want active", s)
	}
	w.Restart()
	w.jumpTo(start.Add(resumeWindow))
	if _, s, _ := w.recordOf("cse_old"); s != "ended" {
		t.Fatalf("state %q once the window passed from the new start, want ended", s)
	}
}

// With the service still down when the warden starts again, the earlier run
// is known to be over from that first look.
func TestAnEarlierRunWhoseServiceIsStillDownCountsFromTheWardensFirstLook(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_old", coretest.Start)
	w.Signal("web", "cse_old", "SessionStart", nil)
	w.jumpTo(w.Clock.Now().Add(time.Hour))
	w.detachKeeper()
	w.proc.Remove(700)
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
	w.jumpTo(w.Clock.Now().Add(2 * time.Hour))
	w.Restart()
	look := w.Clock.Now()

	w.jumpTo(look.Add(resumeWindow - time.Minute))
	if _, s, _ := w.recordOf("cse_old"); s != "active" {
		t.Fatalf("state %q before the window passed from the first look, want active", s)
	}
	w.jumpTo(look.Add(resumeWindow))
	if _, s, _ := w.recordOf("cse_old"); s != "ended" {
		t.Fatalf("state %q once the window passed from the first look, want ended", s)
	}
}

// A session whose process was killed stays idle and active, since a message of the user's has
// it open again; the other modules are told that it has no process until then. The same holds
// for one that a restart of its service did not open.
func TestTheOtherModulesLearnThatASessionHasNoProcess(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	none := func(when string, want bool) {
		t.Helper()
		err := w.v.c.Tx(func(tx *store.Tx) error {
			all, err := records.Sessions(w.v.c, tx)
			for _, s := range all {
				if s.ID == "cse_a" && (!s.Active || s.NoProcess.IsZero() == want) {
					t.Errorf("%s: active %v, without a process since %v", when, s.Active, s.NoProcess)
				}
			}
			if len(all) != 1 {
				t.Errorf("%s: %d sessions", when, len(all))
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "SessionStart", nil)
	none("at its first signal", false)
	w.Advance(10 * time.Second)
	none("while it runs", false)
	w.proc.Remove(700)
	w.Advance(10 * time.Second)
	none("killed", true)
	w.Restart()
	w.Advance(10 * time.Second)
	none("after a restart of the warden", true)
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
	w.Settle()
	w.serviceRun(600)
	none("its service started again", true)
	w.Advance(time.Minute)
	none("which did not open it", true)
	w.sessionProcUnder(600, 701, "cse_a")
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "resume"})
	none("open again", false)
	w.Advance(time.Minute)
	none("which it stays", false)
}
