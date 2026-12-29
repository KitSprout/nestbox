package sessions

// The module's part of the sessions history, which history.History keeps:
// what the module declares and what it shows the history of its live and
// ended sessions.

import (
	"time"

	"nestbox/internal/core/coredecl"
	"nestbox/internal/sessions/activity"
	"nestbox/internal/sessions/history"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// historyConfig is what the history is given: the module's state names, limits
// and settings, and the functions it asks of the module. They run in the
// warden's loop, as the history's own handlers and timers do.
func (m *Module) historyConfig() history.Config {
	return history.Config{
		Active: stateActive, Unknown: activity.Unknown, Rows: coredecl.ListRows, MaxRows: coredecl.ListMaxRows,
		On:        func() bool { return keyHistory.Get(m.c.Settings()) },
		Interval:  func() time.Duration { return keyHistoryInterval.Get(m.c.Settings()) },
		Retention: func() settings.Cap[time.Duration] { return keyHistoryRetention.Get(m.c.Settings()) },
		Look:      func(now time.Time) history.Looker { return &historyLook{m: m, now: now, confs: windowConfs{}} },
		Others:    m.otherAccounts,
		BadArgs:   badArgs,
	}
}

// historyLook is one look of the history at the module's sessions; the windows
// of the folders it reads are read once.
type historyLook struct {
	m     *Module
	now   time.Time
	confs windowConfs
}

// markOf is what a session's row would be compared by now.
func markOf(cv *session, activity string) history.Mark {
	mk := history.Mark{Turns: cv.tr.Turns, State: cv.state, Activity: activity, Title: cv.title}
	if r := cv.tr.Context; r != nil {
		mk.HasUsed, mk.Used, mk.Model = true, r.Used, r.Model
	}
	return mk
}

// rowOf is a session's row at now; the window is the one in effect now.
func (m *Module) rowOf(cv *session, mk history.Mark, now time.Time, confs windowConfs) history.Row {
	r := history.Row{At: now, Session: cv.id, Address: cv.address, Folder: cv.folder, Mark: mk}
	if c := cv.tr.Context; c != nil {
		u := contextUse(m.confOf(confs, cv.folder), c.Model, c.Used, c.At)
		r.Window, r.WindowSource, r.ResponseAt = u.WindowTokens, u.WindowSource, c.At
		if cv.state == stateActive {
			r.CacheTTL = c.TTL
		}
	}
	return r
}

// candidate is a session as the look shows it.
func (l *historyLook) candidate(cv *session, activity string) history.Candidate {
	mk := markOf(cv, activity)
	return history.Candidate{ID: cv.id, Mark: mk, Row: func() history.Row { return l.m.rowOf(cv, mk, l.now, l.confs) }}
}

// Live are the live service sessions.
func (l *historyLook) Live() []history.Candidate {
	var out []history.Candidate
	for _, cv := range l.m.sessions {
		if cv.kind != kindService {
			continue
		}
		out = append(out, l.candidate(cv, l.m.activity(cv)))
	}
	return out
}

// Left are the service sessions that are no longer active and need a last
// row: those of the tracked ids whose last row is of an active session, and
// those that ended since the last look without a row.
func (l *historyLook) Left(tx *store.Tx, tracked []string, since time.Time) ([]history.Candidate, []string, error) {
	m := l.m
	var out []history.Candidate
	var forget []string
	seen := map[string]bool{}
	for _, id := range tracked {
		if m.sessions[id] != nil {
			continue
		}
		cv, err := loadSession(tx, id)
		if err != nil {
			return nil, forget, err
		}
		seen[id] = true
		if cv == nil || cv.state == stateActive {
			// Not recorded any more, or active but not live (a session the
			// warden has not taken up): nothing to write.
			if cv == nil {
				forget = append(forget, id)
			}
			continue
		}
		out = append(out, l.candidate(cv, ""))
	}
	rows, err := tx.Query(`SELECT `+sessionColumns+` FROM sessions WHERE kind = ? AND state <> ? AND ended >= ?`,
		kindService, stateActive, since.UnixMilli())
	if err != nil {
		return nil, forget, err
	}
	defer rows.Close()
	for rows.Next() {
		cv, err := scanSession(rows)
		if err != nil {
			return nil, forget, err
		}
		if !seen[cv.id] && m.sessions[cv.id] == nil {
			out = append(out, l.candidate(cv, ""))
		}
	}
	return out, forget, rows.Err()
}
