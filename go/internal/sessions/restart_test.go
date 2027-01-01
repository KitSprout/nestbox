package sessions_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/proc"
)

// Lines a real service and a resumed session write when the backend
// refuses to resume a session of an earlier service run.
const (
	lineRefused    = "[ERROR] CCRClient: Epoch mismatch (409, reason=session_not_active), shutting down"
	lineExitStatus = "[DEBUG] [bridge:session] sessionId=[REDACTED] workId=%s exited status=failed duration=2s"
	lineExitError  = "[ERROR] Bridge session failed: Process exited with error"
)

// serviceRun reports web's service running as pid, started now.
func (w *world) serviceRun(pid int) {
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: pid, Start: w.Clock.Now()})
	w.Settle()
}

// sessionProcUnder puts a session process under the service pid.
func (w *world) sessionProcUnder(service, pid int, id string) {
	w.proc.Add(proc.Info{PID: pid, PPID: service, Start: w.Clock.Now(), Exe: "/usr/local/bin/claude",
		Args: []string{"claude", "--session-id", id}})
}

// resumeRefused writes what the service and the session's own process
// write when the service resumes the session id and the backend refuses
// it; the process lives too briefly for a scan to see it.
func (w *world) resumeRefused(id string) {
	w.appendLog(filepath.Join(w.Layout.ServiceLogs("folder", "web"), "debug-"+id+".log"), lineRefused)
	w.serviceLog(strings.Replace(lineExitStatus, "%s", id, 1), lineExitError)
}

func (w *world) states() map[string]string {
	got := map[string]string{}
	for _, e := range w.list(true) {
		got[e.ID] = e.State
	}
	return got
}

// stopAll ends web's service and its session process, as a stop of the
// whole system service does.
func (w *world) stopAll(pid int) {
	w.proc.Remove(pid)
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped})
	w.Settle()
}

// After the system service was stopped and started again (an uninstall that kept
// the data, then an install), the new service resumes the session of
// the earlier run some seconds after it started; the backend refuses it
// and its process exits at once, unseen by any scan. That session is
// archived, the new one registers, and no event says a session could
// not start.
func TestASessionTheBackendRefusesToResumeAfterAFullStopIsArchivedAndRaisesNoEvent(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_old", coretest.Start)
	w.Signal("web", "cse_old", "SessionStart", nil)
	w.Advance(5 * time.Second)
	w.stopAll(700)
	w.Advance(10 * time.Minute)
	w.Restart()
	w.serviceRun(600)
	w.Advance(12 * time.Second)

	w.resumeRefused("cse_old")
	w.Advance(time.Second)
	w.sessionProcUnder(600, 701, "cse_new")
	w.Signal("web", "cse_new", "SessionStart", nil)
	w.Advance(30 * time.Second)

	if evs := w.EventsOf("session_open_failed"); len(evs) != 0 {
		t.Errorf("events %+v: a refused resume is no failed open", evs)
	}
	if got := w.states(); got["cse_old"] != "archived" || got["cse_new"] != "active" {
		t.Fatalf("states %v: want cse_old archived and cse_new active", got)
	}
	if n := len(w.list(false)); n != 1 {
		t.Fatalf("%d active sessions, want only the new one", n)
	}
}

// The same with the warden running throughout: the service restarts on its
// own and resumes the earlier session, which the backend refuses.
func TestASessionTheBackendRefusesToResumeAfterAServiceRestartIsArchivedAndRaisesNoEvent(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_old", coretest.Start)
	w.Signal("web", "cse_old", "SessionStart", nil)
	w.Advance(5 * time.Second)
	w.stopAll(700)
	w.Advance(time.Minute)
	w.serviceRun(600)
	w.Advance(12 * time.Second)

	w.resumeRefused("cse_old")
	w.Advance(30 * time.Second)

	if got := w.states(); got["cse_old"] != "archived" {
		t.Fatalf("states %v: want cse_old archived", got)
	}
	if evs := w.EventsOf("session_open_failed"); len(evs) != 0 {
		t.Fatalf("events %+v: a refused resume is no failed open", evs)
	}
}

// A warden restart alone, with the service and its session running on,
// leaves the session active and raises nothing.
func TestAWardenRestartAloneKeepsARunningSessionActive(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_a", coretest.Start)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Advance(5 * time.Second)
	w.Restart()
	w.serviceUp()
	w.Advance(30 * time.Second)
	if got := w.states(); got["cse_a"] != "active" {
		t.Fatalf("states %v: want cse_a active", got)
	}
	if evs := w.Events(false); len(evs) != 0 {
		t.Fatalf("events %+v", evs)
	}
}

// A resumed session of an earlier run whose process fails for another
// reason is that session's death, counted at the crash limit, never a
// new session that could not start.
func TestARegisteredSessionsResumeThatFailsForAnotherReasonIsItsDeathNotAFailedOpen(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.sessionProc(700, "cse_old", coretest.Start)
	w.Signal("web", "cse_old", "SessionStart", nil)
	w.Advance(5 * time.Second)
	w.stopAll(700)
	w.Advance(time.Minute)
	w.serviceRun(600)
	w.Advance(12 * time.Second)
	w.appendLog(filepath.Join(w.Layout.ServiceLogs("folder", "web"), "debug-cse_old.log"), "[ERROR] something else broke")
	w.serviceLog(strings.Replace(lineExitStatus, "%s", "cse_old", 1), lineExitError)
	w.Advance(30 * time.Second)
	if got := w.states(); got["cse_old"] != "active" {
		t.Fatalf("states %v: want cse_old still active", got)
	}
	if evs := w.EventsOf("session_open_failed"); len(evs) != 0 {
		t.Fatalf("events %+v: one death of a registered session raises nothing", evs)
	}
}

// A process exit no registered session explains raises its event only
// when no session of the folder opened since: one that opened after the
// exit already meets the event's own closing rule.
func TestAnExitFollowedByANewSessionRaisesNoEventAndOneWithoutStillDoes(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.serviceLog(lineExitError)
	w.Advance(time.Second)
	w.sessionProc(701, "cse_new", w.Clock.Now())
	w.Signal("web", "cse_new", "SessionStart", nil)
	w.Advance(30 * time.Second)
	if evs := w.EventsOf("session_open_failed"); len(evs) != 0 {
		t.Fatalf("events %+v: a newer session had opened", evs)
	}
	w.serviceLog(lineExitError)
	w.Advance(30 * time.Second)
	if evs := w.EventsOf("session_open_failed"); len(evs) != 1 || evs[0].State != events.Open {
		t.Fatalf("events %+v: want one open event for the exit no session followed", evs)
	}
}

// A new session whose process failed before it sent any signal raises
// the event with the cause its own debug log gives, and the to-do names the
// command that shows that log.
func TestAFailedNewSessionsEventGivesTheCauseFromItsOwnDebugLog(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	debug := filepath.Join(w.Layout.ServiceLogs("folder", "web"), "debug-cse_new.log")
	w.appendLog(debug, "[DEBUG] starting", "[ERROR] Error: Workspace not trusted.")
	w.serviceLog(strings.Replace(lineExitStatus, "%s", "cse_new", 1), lineExitError)
	w.Advance(30 * time.Second)
	evs := w.EventsOf("session_open_failed")
	if len(evs) != 1 {
		t.Fatalf("events %+v: want one", evs)
	}
	// The cause has a known remedy, which is the to-do.
	if e := evs[0]; e.Text() != "A new session could not start (workspace not trusted): run 'claude' in the folder once to accept it." {
		t.Errorf("text: %q", e.Text())
	}
}

// A cause the session's debug log gives without a known remedy is the
// text; nothing more is pointed to. Without one, the service's own line is
// the cause, and the debug log stays in the event's fields.
func TestAFailedNewSessionWithoutACauseOfItsOwnGivesTheServicesLine(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	debug := filepath.Join(w.Layout.ServiceLogs("folder", "web"), "debug-cse_new.log")
	w.appendLog(debug, "[DEBUG] starting", "[ERROR] Error: The model is overloaded.")
	w.serviceLog(strings.Replace(lineExitStatus, "%s", "cse_new", 1), lineExitError)
	w.Advance(30 * time.Second)
	evs := w.EventsOf("session_open_failed")
	if len(evs) != 1 || evs[0].Text() != "A new session could not start (The model is overloaded)." {
		t.Fatalf("events %+v", evs)
	}
	w2 := newWorld(t, "2.1.350", nil)
	debug2 := filepath.Join(w2.Layout.ServiceLogs("folder", "web"), "debug-cse_new.log")
	w2.appendLog(debug2, "[DEBUG] starting")
	w2.serviceLog(strings.Replace(lineExitStatus, "%s", "cse_new", 1), lineExitError)
	w2.Advance(30 * time.Second)
	evs = w2.EventsOf("session_open_failed")
	if want := "A new session could not start (Bridge session failed: Process exited with error)."; len(evs) != 1 || evs[0].Text() != want ||
		evs[0].Fields["log"] != debug2 {
		t.Fatalf("events %+v, want the text %q and the debug log in its fields", evs, want)
	}
}

// Without a session named for the exit, the service's own line is the
// cause.
func TestAFailedOpenWithNoSessionNamedGivesTheServicesLineAsItsCause(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.serviceLog("[ERROR] Bridge session failed: working folder not found")
	w.Advance(30 * time.Second)
	evs := w.EventsOf("session_open_failed")
	if len(evs) != 1 {
		t.Fatalf("events %+v: want one", evs)
	}
	if e := evs[0]; e.Text() != "A new session could not start (Bridge session failed: working folder not found)." {
		t.Fatalf("text %q", e.Text())
	}
}

// The data an earlier build left: a session still active whose debug
// log shows the backend refused its resume after its last signal, and an
// open event that a refused resume raised. At the next start the
// session is archived; the event closes when a new session of the
// folder opens, as its rule says.
func TestAtTheNextStartASessionWhoseRefusalIsInItsDebugLogIsArchived(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.350", nil)
	w.Signal("web", "cse_old", "SessionStart", nil)
	w.Advance(time.Hour)
	w.appendLog(filepath.Join(w.Layout.ServiceLogs("folder", "web"), "debug-cse_old.log"), lineRefused)
	// An exit no session explains stands for the one the earlier
	// build raised for the refused resume.
	w.serviceLog(lineExitError)
	w.Advance(30 * time.Second)
	if evs := w.EventsOf("session_open_failed"); len(evs) != 1 || evs[0].State != events.Open {
		t.Fatalf("events %+v: want one open event to start from", evs)
	}
	w.Restart()
	w.serviceUp()
	w.Advance(10 * time.Second)
	if got := w.states(); got["cse_old"] != "archived" {
		t.Fatalf("states %v: want cse_old archived at the start", got)
	}
	w.sessionProc(701, "cse_new", w.Clock.Now())
	w.Signal("web", "cse_new", "SessionStart", nil)
	if evs := w.EventsOf("session_open_failed"); len(evs) != 1 || evs[0].State == events.Open {
		t.Fatalf("events %+v: want the event closed by the new session", evs)
	}
}
