package sessions

// Sessions that cannot open, read from the service's debug log, and
// archiving, read from a session's own files.

import (
	"context"
	"maps"
	"nestbox/internal/claudetext"
	"nestbox/internal/sessions/activity"
	"nestbox/internal/sessions/files"
	"nestbox/internal/sessions/scan"
	"sort"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/events"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

var codeOpenFailed = events.Define("session_open_failed", events.Action, events.PerFolder(), events.Brief("{state}"),
	events.Says("", "A new session could not start ({cause}).", ""),
	events.Says(formTrust, "A new session could not start (workspace not trusted).", "Run 'claude' in the folder once to accept it."),
	events.Says(files.ReasonFull, "Service full, a new session could not open.", "Close idle sessions, such as {idle:address}."),
	events.Says(formFullNoneIdle, "Service full, a new session could not open.", "Close idle sessions in the Claude app."),
	events.Doc("A new session could not open or failed after starting (service full, cannot start); the text gives the cause, the session's own last error where its debug log has one, else the service's line; the log line is in the event's line field and the debug log in its log field; for a full service the to-do names the longest-idle sessions. The exit of a session the backend archived, such as an earlier one it refused to resume, is not one. nestbox closes no session itself; the event closes once a new session of the folder opens, and none is raised when one opened after the failure."))

// sessionCrashLimit: a registered session that dies this often
// within crashWindow counts as one that cannot start; fewer deaths are
// restarted on its next message and are not reported.
//
//nestbox:fixed session_crash_limit
const (
	sessionCrashLimit = 3
	crashWindow       = time.Hour
)

// goneKeep is how long a registered session's end is kept to explain
// an exit line read later.
const goneKeep = 5 * time.Minute

// idleListed is how many of the longest-idle sessions the event names.
//
//nestbox:fixed open_failed_listed
const idleListed = 3

type goneSession struct {
	id   string
	at   time.Time
	over bool // its files say that it was archived, or that the backend has it no more: its exit is no failure
}

// noteGone keeps a registered session's process end for a while.
func (m *Module) noteGone(folder, id string, at time.Time, over bool) {
	m.gone[folder] = append(m.gone[folder], goneSession{id: id, at: at, over: over})
}

// takeOpens raises session_open_failed for the lines that say a session
// could not open. A process exit near a registered session's end is
// that session's death and counts only at the crash limit; an exit no
// end explains yet waits one look for it.
func (m *Module) takeOpens(opens map[string][]files.OpenLine) {
	now := m.c.Now()
	for folder, lines := range opens {
		m.held[folder] = append(m.held[folder], lines...)
	}
	for folder, lines := range m.held {
		var keep []files.OpenLine
		for _, l := range lines {
			if !l.Exited {
				m.openFailed(folder, l)
				continue
			}
			if l.Session != "" {
				m.exitOf(folder, l)
				continue
			}
			switch g, ok := m.diedNear(folder, l.At); {
			case ok && g.over:
				m.c.Log().Info("sessions.open", "the process of a session that is archived or gone exited", "folder", folder, "session", g.id)
			case ok:
				id := g.id
				if m.died(folder, id, l.At) {
					m.openFailed(folder, l)
				} else {
					m.c.Log().Info("sessions.open", "a registered session's process exited; it restarts on its next message",
						"folder", folder, "session", id)
				}
			case now.Sub(l.At) < scan.ExitNear && !l.At.IsZero():
				keep = append(keep, l)
			default:
				m.openFailed(folder, l)
			}
		}
		if len(keep) == 0 {
			delete(m.held, folder)
		} else {
			m.held[folder] = keep
		}
		var gone []goneSession
		for _, g := range m.gone[folder] {
			if now.Sub(g.at) <= goneKeep {
				gone = append(gone, g)
			}
		}
		m.gone[folder] = gone
	}
}

// exitOf judges a process exit the service named the session of. The
// backend refusing a session of an earlier run that the service resumed
// archives it; the exit of a session nestbox registered is that
// session's death; only the exit of one never registered is a new
// session that could not start.
func (m *Module) exitOf(folder string, l files.OpenLine) {
	cv := m.sessions[l.Session]
	switch {
	case l.Refused:
		m.c.Log().Info("sessions.open", "an archived session's process exited", "folder", folder,
			"session", l.Session)
		if cv != nil {
			m.archive(cv)
		}
	case !l.Gone.IsZero() && (cv != nil || m.recorded(l.Session)):
		m.c.Log().Info("sessions.open", "the process of a session that the backend has no more exited", "folder", folder,
			"session", l.Session)
		switch {
		case cv == nil:
			m.judgeEndedGone(l.Session, l.Gone)
		case !m.noProcess(cv.id).IsZero():
			m.judgeGone(cv, l.Gone)
		}
	case cv != nil || m.recorded(l.Session):
		if m.died(folder, l.Session, l.At) {
			m.openFailed(folder, l)
		} else {
			m.c.Log().Info("sessions.open", "a registered session's process exited; it restarts on its next message",
				"folder", folder, "session", l.Session)
		}
	default:
		m.openFailed(folder, l)
	}
}

// recorded tells whether nestbox has a record of the session, in any
// state.
func (m *Module) recorded(id string) bool {
	var found bool
	err := m.c.Tx(func(tx *store.Tx) error {
		cv, err := loadSession(tx, id)
		found = cv != nil
		return err
	})
	return err == nil && found
}

// diedNear finds the registered session whose end lies nearest the
// exit, within scan.ExitNear.
func (m *Module) diedNear(folder string, at time.Time) (goneSession, bool) {
	best, found := scan.ExitNear+1, goneSession{}
	for _, g := range m.gone[folder] {
		d := g.at.Sub(at)
		if d < 0 {
			d = -d
		}
		if d <= scan.ExitNear && d < best {
			best, found = d, g
		}
	}
	return found, found.id != ""
}

// died counts a registered session's death and tells whether it
// reached the crash limit within the window.
func (m *Module) died(folder, id string, at time.Time) bool {
	key := folder + "\x00" + id
	var recent []time.Time
	for _, t := range m.deaths[key] {
		if at.Sub(t) < crashWindow {
			recent = append(recent, t)
		}
	}
	recent = append(recent, at)
	if len(recent) >= sessionCrashLimit {
		delete(m.deaths, key)
		return true
	}
	m.deaths[key] = recent
	return false
}

// openFailed emits the event: one open per folder and reason. A failure
// after which a session of the folder opened raises nothing: the
// event's own closing rule is already met.
func (m *Module) openFailed(folder string, l files.OpenLine) {
	if at, ok := m.openedAt[folder]; ok && !l.At.IsZero() && !at.Before(l.At) {
		m.c.Log().Info("sessions.open", "a session could not open, but a newer one has opened since",
			"folder", folder, "reason", l.Reason, "line", l.Detail)
		return
	}
	idle := m.longestIdle(folder)
	fields := map[string]string{"reason": l.Reason, "line": l.Detail, fieldIdle: strings.Join(idle, ", "),
		"state": "cannot start a session", "log": l.DebugLog}
	// The cause is the session's own last error, else the service's
	// line.
	cause := l.Cause
	if cause == "" {
		cause = l.Detail
	}
	cause = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(cause), claudetext.ErrorLead), ".")
	if cause == "" {
		cause = claudetext.ProcessExited
	}
	form := ""
	switch {
	case l.Reason == files.ReasonFull:
		fields["state"] = "service full"
		form = formFull(idle)
	case claudetext.SaysUntrusted(cause):
		form = formTrust
	}
	fields["cause"] = cause
	m.c.Emit(codeOpenFailed, events.Occurrence{Folder: folder, Key: l.Reason, Form: form, Fields: fields})
}

// Wordings of session_open_failed beside the one that gives the cause: a
// cause with a known remedy, and a full service with no idle session to
// name.
const (
	formTrust        = "untrusted"
	formFullNoneIdle = "at_capacity_none_idle"
)

// fieldIdle is the field of session_open_failed that names the longest-idle sessions.
const fieldIdle = "idle"

// formFull is the wording for a full service, whose text names the sessions that idle has.
func formFull(idle []string) string {
	if len(idle) == 0 {
		return formFullNoneIdle
	}
	return files.ReasonFull
}

// renameIdle has the open events name the sessions that are shown now that another
// account is in use, and none that is not.
func (m *Module) renameIdle() {
	open, err := m.c.Events().Open(context.Background())
	if err != nil {
		m.c.Log().WarnErr("sessions.open", logx.Code(err, "db_read"), "the open events could not be read for another account")
		return
	}
	for _, e := range open {
		if e.Code != codeOpenFailed.Name() || e.Fields["reason"] != files.ReasonFull {
			continue
		}
		idle := m.longestIdle(e.Folder)
		if names := strings.Join(idle, ", "); names != e.Fields[fieldIdle] {
			fields := maps.Clone(e.Fields)
			fields[fieldIdle] = names
			m.c.Emit(codeOpenFailed, events.Occurrence{Folder: e.Folder, Key: e.Key, Form: formFull(idle), Fields: fields})
		}
	}
}

// longestIdle names the idle sessions of the folder's service that are shown, longest idle
// first. One that was opened beside the service takes no place in it.
func (m *Module) longestIdle(folder string) []string {
	var cs []*session
	for _, cv := range m.sessions {
		if cv.folder == folder && cv.kind == kindService && cv.tr.Activity == activity.Idle && m.shown(cv) {
			cs = append(cs, cv)
		}
	}
	sort.Slice(cs, func(i, j int) bool {
		if !cs[i].tr.LastSignalAt.Equal(cs[j].tr.LastSignalAt) {
			return cs[i].tr.LastSignalAt.Before(cs[j].tr.LastSignalAt)
		}
		return cs[i].seq < cs[j].seq
	})
	var out []string
	for i := 0; i < len(cs) && i < idleListed; i++ {
		name := cs[i].address
		if cs[i].title != "" {
			name += " (" + cs[i].title + ")"
		}
		out = append(out, name)
	}
	return out
}

// opened closes the folder's open events once a new session opened,
// and keeps when, for a failure line read later.
func (m *Module) opened(folder string) {
	if now := m.c.Now(); now.After(m.openedAt[folder]) {
		m.openedAt[folder] = now
	}
	m.c.Resolve(codeOpenFailed, folder, files.ReasonFull)
	m.c.Resolve(codeOpenFailed, folder, files.ReasonCannotStart)
}

// archive marks a session whose files say it was archived.
func (m *Module) archive(cv *session) {
	cv.state = stateArchived
	err := m.c.Tx(func(tx *store.Tx) error { return saveSession(tx, cv, m.c.Now()) })
	if err != nil {
		m.c.Log().WarnErr("sessions.archive", logx.Code(err, "session_save_failed"), "an archived session could not be recorded",
			"session", cv.id)
		return
	}
	delete(m.sessions, cv.id)
	delete(m.arcChecked, cv.id)
	m.publish(cv, "")
	m.c.Notify(core.NotifySessionArchived, cv.id)
	m.c.Log().Info("sessions.archive", "a session was archived", "session", cv.id, "address", cv.address)
}
