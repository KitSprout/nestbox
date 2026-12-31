package sessions_test

import (
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/core/records"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

const noSession = "[ERROR] CCRClient: 3 consecutive 404s — session gone, exiting"

func (w *world) logOf(id string) string {
	return filepath.Join(w.Layout.ServiceLogs("folder", "web"), "debug-"+id+".log")
}

func (w *world) recorded(id string) (out records.SessionRecord) {
	w.t.Helper()
	if err := w.v.c.Tx(func(tx *store.Tx) error {
		all, err := records.Sessions(w.v.c, tx)
		for _, s := range all {
			if s.ID == id {
				out = s
			}
		}
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	return out
}

// wantGone checks that the session has ended for good at the time, wantStays that it is listed
// as one that its next message has open again.
func (w *world) wantGone(when, id string, at time.Time) {
	w.t.Helper()
	r := w.recorded(id)
	if r.State != "ended" || r.Active || !r.Gone || r.OpenAtStop || !r.Ended.Equal(at) || w.inStatus(id) {
		w.t.Errorf("%s: %s is %s, gone %v, open at the stop %v, ended %v, in the status %v; want it gone since %v", when, id, r.State, r.Gone,
			r.OpenAtStop, r.Ended, w.inStatus(id), at)
	}
}

func (w *world) wantStays(when, id string) {
	w.t.Helper()
	if r := w.recorded(id); r.State != "active" || r.Gone || !w.inStatus(id) {
		w.t.Errorf("%s: %s is %s, gone %v, in the status %v; want it active", when, id, r.State, r.Gone, w.inStatus(id))
	}
}

// begins registers a session with a process, which a look at the processes sees.
func (w *world) begins(pid int, id string) {
	w.sessionProc(pid, id, w.Clock.Now())
	w.Signal("web", id, "SessionStart", nil)
	w.Advance(5 * time.Second)
}

func TestASessionThatTheBackendHasNoMoreEndsAtOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.353", nil)
	w.begins(700, "cse_gone")
	w.begins(701, "cse_crashed")
	w.Signal("web", "cse_gone", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.Advance(20 * time.Second)
	w.appendLog(w.logOf("cse_gone"), "[WARN] CCRClient: delivery batch returned 404", noSession)
	at := w.Clock.Now()
	w.serviceLog("[DEBUG] [bridge:session] sessionId=x workId=cse_gone exited status=failed duration=25s",
		"[ERROR] Bridge session failed: Process exited with error")
	w.Advance(10 * time.Second)
	w.wantStays("its process still runs", "cse_gone")
	w.proc.Remove(700)
	w.proc.Remove(701)
	w.Advance(10 * time.Second)
	w.wantGone("its process ended", "cse_gone", at)
	w.wantStays("without the line", "cse_crashed")
	if last := w.recorded("cse_gone").Turns.Newest(); last.Left.IsZero() {
		t.Errorf("its turn goes on: %+v", last)
	}
	if n := len(w.EventsOf("session_open_failed")); n != 0 {
		t.Errorf("%d events of a session that could not open", n)
	}
	if w.busy("web") {
		t.Error("its folder stays busy")
	}

	w.Restart()
	w.Advance(time.Minute)
	w.wantGone("after a restart of the warden", "cse_gone", at)
	w.serviceStops()
	w.wantGone("after its service stopped", "cse_gone", at)
}

func TestASessionThatIsGoneAndSignalsAgainIsActiveAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.353", nil)
	w.begins(700, "cse_a")
	w.appendLog(w.logOf("cse_a"), noSession)
	at := w.Clock.Now()
	w.proc.Remove(700)
	w.Advance(10 * time.Second)
	w.wantGone("its process ended", "cse_a", at)

	// A hook that ran as the process ended is heard late.
	writeSpool(t, w.Layout, "s-1", "PostToolUse", at.Add(-time.Second), "cse_a", map[string]string{"tool_name": "Bash"})
	w.Advance(time.Minute)
	if n := len(spoolFiles(t, w.Layout)); n != 0 {
		t.Fatalf("%d signals still in the spool", n)
	}
	w.wantGone("a signal of before", "cse_a", at)

	w.sessionProc(702, "cse_a", w.Clock.Now())
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "resume"})
	w.wantStays("it signals", "cse_a")
	w.Advance(5 * time.Second)
	w.proc.Remove(702) // which crashed: the line is of the process before
	w.Advance(10 * time.Second)
	w.wantStays("a later process crashed", "cse_a")
	w.Restart()
	w.Advance(10 * time.Second)
	w.wantStays("and the warden started again", "cse_a")
}

// The warden was away as it happened, or an earlier version left the session listed.
func TestASessionListedAtAStartWhoseLogSaysThatItIsGoneIsPutRight(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.353", nil)
	w.begins(700, "cse_gone")
	w.begins(701, "cse_resumed")
	w.begins(702, "cse_crashed")
	w.Signal("web", "cse_gone", "UserPromptSubmit", map[string]string{"prompt": "hello"})
	w.Advance(time.Minute)
	for _, pid := range []int{700, 701, 702} {
		w.proc.Remove(pid)
	}
	w.Advance(10 * time.Second)
	// The lines come after the look that found no process: as for the one that knew no such line.
	at := w.Clock.Now()
	w.appendLog(w.logOf("cse_gone"), noSession)
	w.appendLog(w.logOf("cse_resumed"), noSession)
	w.jumpTo(at.Add(48 * time.Hour))
	for _, id := range []string{"cse_gone", "cse_resumed", "cse_crashed"} {
		w.wantStays("before the start", id)
	}
	// One signalled since, which lies in the spool.
	writeSpool(t, w.Layout, "s-1", "SessionStart", w.Clock.Now(), "cse_resumed", map[string]string{"source": "resume"})
	w.Restart()
	w.Advance(15 * time.Second)
	w.wantGone("at the start", "cse_gone", at)
	w.wantStays("it signalled since", "cse_resumed")
	w.wantStays("without the line", "cse_crashed")
}

// Its service was started anew since: the end is that of the process, not of the run, and the
// window in which Claude Code takes a session up again is not waited for.
func TestASessionOfAnEarlierRunThatIsGoneDoesNotWaitForTheWindow(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.353", nil)
	w.begins(700, "cse_a")
	at := w.Clock.Now()
	w.appendLog(w.logOf("cse_a"), noSession)
	w.proc.Remove(700)
	w.serviceStops() // before a look
	w.Advance(time.Minute)
	w.serviceRun(600)
	w.Advance(10 * time.Second)
	w.wantGone("under the new service", "cse_a", at)
}

// The log of the service names the session whose process ended between two looks.
func TestAnExitLineOfASessionThatIsGoneEndsIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.353", nil)
	w.begins(700, "cse_a")
	w.proc.Remove(700)
	w.Advance(10 * time.Second)
	w.wantStays("crashed", "cse_a")
	// It is resumed without a hook, and ends before a look.
	w.appendLog(w.logOf("cse_a"), noSession)
	at := w.Clock.Now()
	w.serviceLog("[DEBUG] [bridge:session] sessionId=x workId=cse_a exited status=failed duration=2s",
		"[ERROR] Bridge session failed: Process exited with error")
	w.Advance(10 * time.Second)
	w.wantGone("its exit line", "cse_a", at)
	if n := len(w.EventsOf("session_open_failed")); n != 0 {
		t.Errorf("%d events of a session that could not open", n)
	}
}

// The clock is set back after the line: its time is still to come.
func TestASessionThatIsGoneWithTheClockSetBackHasNotEndedInTheFuture(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.353", nil)
	w.begins(700, "cse_a")
	w.appendLogAt(w.logOf("cse_a"), w.Clock.Now().Add(time.Hour), noSession)
	w.proc.Remove(700)
	w.Advance(10 * time.Second)
	if r := w.recorded("cse_a"); !r.Gone || r.Ended.After(w.Clock.Now()) {
		t.Errorf("gone %v, ended %v at %v", r.Gone, r.Ended, w.Clock.Now())
	}
}

// The signals came before the clock was set back too, so they lie ahead like the line.
func TestSignalsOfBeforeTheClockWasSetBackDoNotKeepASessionThatIsGone(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.353", nil)
	w.begins(700, "cse_a")
	ahead := w.Clock.Now().Add(30 * time.Minute)
	writeSpool(t, w.Layout, "s-1", "PostToolUse", ahead, "cse_a", map[string]string{"tool_name": "Bash"})
	w.Advance(time.Minute)
	w.appendLogAt(w.logOf("cse_a"), ahead.Add(time.Second), noSession)
	w.proc.Remove(700)
	w.Advance(15 * time.Second)
	if r := w.recorded("cse_a"); !r.Gone || r.Ended.After(w.Clock.Now()) {
		t.Errorf("gone %v, ended %v at %v", r.Gone, r.Ended, w.Clock.Now())
	}
}

// A tool ends while the process does, after the line, and its hook is heard then or later.
func TestAHookOfTheProcessThatEndsDoesNotKeepASessionThatIsGone(t *testing.T) {
	t.Parallel()
	for name, late := range map[string]bool{"heard at once": false, "heard once the session has ended": true} {
		w := newWorld(t, "2.1.353", nil)
		w.begins(700, "cse_a")
		w.appendLog(w.logOf("cse_a"), noSession)
		w.Advance(2 * time.Second)
		hook := w.Clock.Now()
		if !late {
			w.Signal("web", "cse_a", "PostToolUse", map[string]string{"tool_name": "Bash"})
		}
		w.proc.Remove(700)
		w.Advance(10 * time.Second)
		if late {
			writeSpool(t, w.Layout, "s-1", "PostToolUse", hook, "cse_a", map[string]string{"tool_name": "Bash"})
			w.Advance(time.Minute)
		}
		if r := w.recorded("cse_a"); !r.Gone || r.State != "ended" {
			t.Errorf("%s: %s, gone %v", name, r.State, r.Gone)
		}
	}
}

// Its service stops before a look at the processes, and stays off.
func TestASessionThatIsGoneEndsThoughItsServiceStoppedBeforeALook(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.353", nil)
	w.begins(700, "cse_gone")
	w.begins(701, "cse_other")
	at := w.Clock.Now()
	w.appendLog(w.logOf("cse_gone"), noSession)
	w.proc.Remove(700)
	w.proc.Remove(701)
	w.serviceStops()
	w.Advance(10 * time.Second)
	w.wantGone("with its service off", "cse_gone", at)
	w.wantStays("without the line", "cse_other")
}

// The warden was away as both ended.
func TestASessionThatIsGoneEndsAtAStartWithItsServiceOff(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.353", nil)
	w.begins(700, "cse_gone")
	at := w.Clock.Now()
	w.detachKeeper()
	w.appendLog(w.logOf("cse_gone"), noSession)
	w.proc.Remove(700)
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
	w.Restart()
	w.Advance(15 * time.Second)
	w.wantGone("at the start", "cse_gone", at)
}

// It had ended with its service, and the next one learns from the backend that it is no more.
func TestAnEndedSessionWhoseResumeFindsItGoneDoesNotComeBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.353", nil)
	w.begins(700, "cse_a")
	w.endsNow("cse_a")
	at := w.Clock.Now()
	w.proc.Remove(700)
	w.serviceStops()
	w.Advance(time.Minute)
	if r := w.recorded("cse_a"); r.Gone || !r.OpenAtStop {
		t.Fatalf("after the stop: %+v", r)
	}
	w.serviceRun(600)
	w.Advance(10 * time.Second)
	w.appendLog(w.logOf("cse_a"), noSession)
	w.serviceLog("[DEBUG] [bridge:session] sessionId=x workId=cse_a exited status=failed duration=2s",
		"[ERROR] Bridge session failed: Process exited with error")
	w.Advance(10 * time.Second)
	w.wantGone("its resume was refused", "cse_a", at)
}

// Another session's log says nothing of this one, and a session that was archived stays so.
func TestAnArchivedSessionWhoseLogHasTheLineTooIsArchived(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.353", nil)
	w.begins(700, "cse_a")
	w.begins(701, "cse_b")
	w.appendLog(w.logOf("cse_a"), "[DEBUG] [print.ts] end_session received, reason=archived", noSession)
	w.proc.Remove(700)
	w.proc.Remove(701)
	w.Advance(10 * time.Second)
	if s := w.stateOf("cse_a"); s != "archived" {
		t.Errorf("state %q, want archived", s)
	}
	w.wantStays("another session's line", "cse_b")
}
