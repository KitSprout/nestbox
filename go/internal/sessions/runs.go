package sessions

import (
	"time"

	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
	"nestbox/internal/proc"
)

// The sessions of an earlier service run. Claude Code resumes such a
// session for coredecl.ResumeWindow after its run ended; one that has neither
// signalled nor run under a later service by then is ended. When the run
// ended is noted once on the session (RunEndedAt), so a warden restart
// does not move it:
//
//   - the warden sees the folder's service stop, or a new service replace it:
//     that moment (the keeper's time of the service's state when it gives
//     one);
//   - the warden finds the service not running at its first look after a
//     start: that look, or the keeper's time of that state;
//   - the warden finds a service running that started after the
//     session's newest signal, with the session not running under
//     it: that service's start.
//
// The last two are the first facts that the run is over when nobody saw it
// end (the warden, the keeper and the service stopped together, or the
// host restarted); the run may have ended earlier, so the session
// is never ended before the window has passed.

// lastActive is the newest time the session is known to have been in
// its run: its newest signal, else its registration.
func lastActive(cv *session) time.Time {
	if !cv.tr.LastSignalAt.IsZero() {
		return cv.tr.LastSignalAt
	}
	return cv.created
}

// before reports whether the session was last active before a service
// that started at start, beyond the grain of process start times.
func before(cv *session, start time.Time) bool {
	t := lastActive(cv)
	return t.Before(start) && !proc.SameStart(t, start)
}

// runEnded notes that the run of the folder's active service sessions
// for which of holds (all with nil) ended at at, where no end is noted yet.
func (m *Module) runEnded(folder string, at time.Time, of func(*session) bool) {
	for _, cv := range m.sessions {
		if cv.folder != folder || cv.kind != kindService || !cv.tr.RunEndedAt.IsZero() || (of != nil && !of(cv)) {
			continue
		}
		cv.tr.RunEndedAt = at
		m.save(cv)
	}
}

// serviceChanged notes the end of a run from a change of the folder's service
// fact: a service that is not running ended the run of every session;
// a running service that replaced another ended the run of those last active
// before it started.
func (m *Module) serviceChanged(fc facts.Change, now time.Time) {
	s, _ := fc.New.(ipc.ServiceProc)
	if s.State != ipc.StateRunning {
		at := s.Since
		if at.IsZero() || at.After(now) {
			at = now
		}
		m.runEnded(fc.Service.Name, at, nil)
		return
	}
	old, _ := fc.Old.(ipc.ServiceProc)
	if old.State != ipc.StateRunning || old.PID == s.PID {
		return
	}
	at := s.Start
	if at.IsZero() || at.After(now) {
		at = now
	}
	m.runEnded(fc.Service.Name, at, func(cv *session) bool { return before(cv, at) })
}

// currentService is the folder's running service's start when its process is
// pid.
func (m *Module) currentService(folder string, pid int) (time.Time, bool) {
	s, ok := m.c.Servers().State(folder)
	if !ok || s.State != ipc.StateRunning || s.PID != pid {
		return time.Time{}, false
	}
	return s.Start, true
}

// scanRuns takes what a process scan says of runs: a session running
// under the folder's current service is in its run; one not running there,
// last active before that service started, belongs to an earlier run that
// ended by that start.
func (m *Module) scanRuns(services map[int]string, running map[string]bool) {
	for pid, folder := range services {
		start, ok := m.currentService(folder, pid)
		if !ok {
			continue
		}
		for id, cv := range m.sessions {
			if cv.folder != folder || cv.kind != kindService {
				continue
			}
			if running[id] {
				if !cv.tr.RunEndedAt.IsZero() {
					cv.tr.RunEndedAt = time.Time{}
					m.save(cv)
				}
				continue
			}
			if !start.IsZero() && cv.tr.RunEndedAt.IsZero() && before(cv, start) {
				cv.tr.RunEndedAt = start
				m.save(cv)
			}
		}
	}
}

// signalledAfterRun clears the noted run end of a session that
// signals after it, or that was no longer active: it is in a new run. A
// signal of the old run that arrives late (from the spool) leaves it.
func signalledAfterRun(cv *session, at time.Time) {
	if !cv.tr.RunEndedAt.IsZero() && (cv.state != stateActive || at.After(cv.tr.RunEndedAt)) {
		cv.tr.RunEndedAt = time.Time{}
	}
}

// pastWindow ends an active session whose run ended coredecl.ResumeWindow ago
// or more; it reports whether it did, else when it will (zero for never).
// The end time is the run's end, when its process last ran.
func (m *Module) pastWindow(cv *session, now time.Time) (bool, time.Time) {
	if cv.tr.RunEndedAt.IsZero() || cv.kind != kindService {
		return false, time.Time{}
	}
	due := cv.tr.RunEndedAt.Add(coredecl.ResumeWindow)
	if now.Before(due) {
		return false, due
	}
	cv.state, cv.endedAt = stateEnded, cv.tr.RunEndedAt
	run, ran := m.c.Services().Record(ipc.Folder(cv.folder))
	cv.tr.AtStop = !ran || !run.Started.After(cv.tr.RunEndedAt)
	m.save(cv)
	delete(m.sessions, cv.id)
	m.c.Publish(facts.SetSession(cv.id, nil))
	m.c.Publish(facts.SetReadOthers(cv.id, false))
	m.c.Log().Info("sessions.resume_window", "a session of an earlier service run was not resumed in time and ended",
		"session", cv.id, "folder", cv.folder, "run_ended", cv.tr.RunEndedAt.UTC().Format(time.RFC3339))
	return true, time.Time{}
}
