package sessions

import (
	"time"

	"nestbox/internal/core/facts"
	"nestbox/internal/sessions/activity"
)

// Sessions that the backend has no more. Nothing resumes one, so it has ended for good as soon
// as its process has, which its own debug log tells (files.GoneAt). A process that ended without
// that line tells nothing: Claude Code opens such a session again at its next message.

// lateHook is how much later than the end of its process a hook can be stamped that ran as it
// ended.
const lateHook = time.Second

// gone says that a session has ended for good since the backend has it no more.
func (cv *session) gone() bool { return cv.state == stateEnded && cv.tr.BackendGone }

// lateSignal says that a signal is of the process with which a session that is gone ended. A
// session's start is none, whatever the clock says.
func lateSignal(cv *session, event string, at time.Time) bool {
	return cv.gone() && event != "SessionStart" && !at.After(cv.endedAt.Add(lateHook))
}

// judgeGone ends a session without a process whose log said at the time at that the backend has
// it no more, unless it signalled since. It reports whether that is judged: not before the
// spool was read, in which a later signal can lie.
func (m *Module) judgeGone(cv *session, at time.Time) (judged bool) {
	now, read := m.c.Now(), at
	if at.After(now) { // the clock was set back since
		at, read = now, m.started
	}
	switch {
	case cv.kind != kindService || cv.tr.LastSignalAt.After(at.Add(lateHook)):
		return true
	case !m.noSignalOf(cv.id, read):
		delete(m.arcChecked, cv.id) // the next look reads its log again
		return false
	}
	if cv.tr.Activity != activity.Idle {
		cv.tr = activity.Gone(cv.tr, now)
	}
	cv.state, cv.endedAt = stateEnded, at
	cv.tr.BackendGone, cv.tr.AtStop = true, false
	m.save(cv)
	delete(m.sessions, cv.id)
	delete(m.arcChecked, cv.id)
	delete(m.dead, cv.id)
	m.publish(cv, "")
	m.c.Publish(facts.SetReadOthers(cv.id, false))
	m.c.Log().Info("sessions.gone", "a session that the backend has no more ended", "session", cv.id, "address", cv.address)
	return true
}
