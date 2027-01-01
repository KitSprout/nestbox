package sessions

import (
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// Which sessions were open until their service stopped: one that ended before is not
// opened again by nestbox, whatever waits for it. A session's own end is told by its hook
// while the service is still ending, or once it ran again, or by the next warden. So one
// that ends counts as open until the stop until the service is seen to run on.

// endsWith is how long before its service's end a session ends that ends with it: the
// time that a stop is given.
const endsWith = ipc.StopGrace

// noteAtStop marks, at the end of a run at the time, the ended sessions of the folder that
// were open until then, and takes the mark from the others: a run under their account came
// after the one they were open in. Those of another account keep it.
func (m *Module) noteAtStop(folder string, at time.Time) {
	under := m.c.Facts().StartedUnder(ipc.Folder(folder))
	if under == "" {
		under = m.c.Facts().Account()
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		ended, err := loadSessions(tx, stateEnded)
		for _, cv := range ended {
			if cv.folder != folder || cv.kind != kindService || cv.gone() {
				continue
			}
			open := endsWithRun(cv, at)
			if open == cv.tr.AtStop || !open && cv.organization != "" && under != "" && cv.organization != under {
				continue
			}
			if cv.tr.AtStop = open; err == nil {
				err = saveSession(tx, cv, m.c.Now())
			}
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("sessions.stop", logx.Code(err, "session_save_failed"), "which sessions were open until their service stopped could not be recorded",
			"folder", folder)
	}
}

// endsWithRun says whether the session ended with the run of its service that ended at the
// time.
func endsWithRun(cv *session, at time.Time) bool { return !cv.endedAt.Before(at.Add(-endsWith)) }

// stopFollows takes the mark from the sessions of the folder that ended now, unless their
// service has ended too within the time of a stop.
func (m *Module) stopFollows(folder string) {
	m.c.At(m.c.Now().Add(endsWith), core.Observe, "sessions_at_stop", func() {
		run, told := m.c.Servers().State(folder)
		if !told || run.State != ipc.StateRunning || run.Start.IsZero() {
			return
		}
		err := m.c.Tx(func(tx *store.Tx) error {
			ended, err := loadSessions(tx, stateEnded)
			for _, cv := range ended {
				if err != nil {
					break
				}
				if cv.folder == folder && cv.tr.AtStop && cv.endedAt.After(run.Start) && !endsWithRun(cv, m.c.Now().Add(time.Second)) {
					cv.tr.AtStop = false
					err = saveSession(tx, cv, m.c.Now())
				}
			}
			return err
		})
		if err != nil {
			m.c.Log().WarnErr("sessions.stop", logx.Code(err, "session_save_failed"), "that a session ended before its service could not be recorded",
				"folder", folder)
		}
	})
}

// serviceEnds is the time at which a run of the folder's service ended by the change; zero
// for a change that ends none.
func serviceEnds(fc facts.Change, now time.Time) time.Time {
	was, _ := fc.Old.(ipc.ServiceProc)
	is, _ := fc.New.(ipc.ServiceProc)
	if was.State != ipc.StateRunning || is.State == ipc.StateRunning && is.PID == was.PID {
		return time.Time{}
	}
	return now
}
