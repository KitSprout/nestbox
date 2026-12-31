package sessions

import (
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/sessions/activity"
	"nestbox/internal/sessions/files"
	"nestbox/internal/sessions/scan"
	"nestbox/internal/store"
)

// Sessions that the backend has no more. Nothing resumes one, so it has ended for good as soon
// as its process has, which its own debug log tells (files.GoneAt). A process that ended without
// that line tells nothing: Claude Code opens such a session again at its next message.

// lateHook is how much later than the line in its log a hook can be stamped that ran as the
// session's process ended.
const lateHook = 10 * time.Second

// gone says that a session has ended for good since the backend has it no more.
func (cv *session) gone() bool { return cv.state == stateEnded && cv.tr.BackendGone }

// lateSignal says that a signal is of the process with which a session that is gone ended. A
// session's start is none, whatever the clock says.
func lateSignal(cv *session, event string, at time.Time) bool {
	return cv.gone() && event != "SessionStart" && !at.After(cv.endedAt.Add(lateHook))
}

// judgeGone takes that the log of a session without a process said at the time at that the
// backend has it no more: an active one ends, one that has ended already does not come back.
// Not where it signalled since. It reports whether that is judged: not before the spool was
// read, in which a later signal can lie, nor where it could not be recorded.
func (m *Module) judgeGone(cv *session, at time.Time) (judged bool) {
	now, read := m.c.Now(), at
	if at.After(now) { // the clock was set back since
		read = m.started
	}
	if cv.kind != kindService || cv.tr.LastSignalAt.After(at.Add(lateHook)) {
		return true
	}
	if !m.noSignalOf(cv.id, read) {
		delete(m.arcChecked, cv.id) // the next look reads its log again
		return false
	}
	was := *cv
	if cv.state == stateActive {
		if cv.tr.Activity != activity.Idle {
			cv.tr = activity.Gone(cv.tr, now)
		}
		cv.state, cv.endedAt = stateEnded, at
		if at.After(now) {
			cv.endedAt = now
		}
	}
	cv.tr.BackendGone, cv.tr.AtStop = true, false
	if err := m.c.Tx(func(tx *store.Tx) error { return saveSession(tx, cv, now) }); err != nil {
		*cv = was
		delete(m.arcChecked, cv.id)
		m.c.Log().WarnErr("sessions.gone", logx.Code(err, "session_save_failed"), "a session that the backend has no more could not be recorded",
			"session", cv.id)
		return false
	}
	delete(m.sessions, cv.id)
	delete(m.arcChecked, cv.id)
	delete(m.dead, cv.id)
	delete(m.askGone, cv.id)
	m.publish(cv, "")
	m.c.Publish(facts.SetReadOthers(cv.id, false))
	m.c.Notify(core.NotifySessionArchived, cv.id)
	m.c.Log().Info("sessions.gone", "a session that the backend has no more ended", "session", cv.id, "address", cv.address)
	return true
}

// judgeEndedGone is the same for a session that had ended, which its service tried to take up
// again. It is tried for goneKeep.
func (m *Module) judgeEndedGone(id string, at time.Time) {
	var cv *session
	if err := m.c.Tx(func(tx *store.Tx) (err error) { cv, err = loadSession(tx, id); return }); err != nil {
		m.c.Log().WarnErr("sessions.gone", logx.Code(err, "db_read"), "a session that ended could not be read", "session", id)
		return
	}
	now := m.c.Now()
	if cv == nil || cv.state != stateEnded || cv.gone() || now.Sub(at) > goneKeep || m.judgeGone(cv, at) {
		return
	}
	m.c.At(now.Add(processScanInterval), core.Observe, "sessions_gone", func() { m.judgeEndedGone(id, at) })
}

// askWithoutService has the logs of the folder's sessions read though its service does not run,
// so that no look at the processes reads them.
func (m *Module) askWithoutService(folder string) {
	for id, cv := range m.sessions {
		if cv.folder != folder || cv.kind != kindService {
			continue
		}
		m.askGone[id] = cv.tr.LastSignalAt.Add(-scan.ExitNear)
		if s, ok := m.seen[id]; ok {
			m.askGone[id] = s.Start
		}
	}
}

// goneWithoutService judges a session that askWithoutService names. It reports whether the
// session ended, else when to ask again (zero for not).
func (m *Module) goneWithoutService(cv *session, now time.Time) (bool, time.Time) {
	since, asked := m.askGone[cv.id]
	if !asked {
		return false, time.Time{}
	}
	delete(m.askGone, cv.id)
	if s, ok := m.c.Servers().State(cv.folder); ok && s.State == ipc.StateRunning {
		return false, time.Time{} // the look at its processes reads it
	}
	at := files.GoneAt(scan.DebugLogs(m.c.Layout(), cv.folder, cv.id), since)
	if at.IsZero() {
		return false, time.Time{}
	}
	if !m.judgeGone(cv, at) {
		m.askGone[cv.id] = since
		return false, now.Add(processScanInterval)
	}
	return cv.gone(), time.Time{}
}
