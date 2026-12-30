package sessions

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/opened"
	"nestbox/internal/core/records"
	"nestbox/internal/logx"
	"nestbox/internal/sessions/activity"
	"nestbox/internal/store"
)

// The sessions that nestbox opens itself. They are recorded and shown as a service's,
// but their processes are none of the service's: they hold up no restart of it, end
// with their own process alone, and say nothing of it.

// book keeps their records for the module that opens them.
type book struct{ m *Module }

// Name gives the next session of a folder its number and its address, which stands
// first in its title since the app shows no folder for it.
func (b book) Name(tx *store.Tx, folder, words string) (opened.Name, error) {
	seq, err := nextSeq(tx, folder)
	if err != nil {
		return opened.Name{}, err
	}
	n := opened.Name{Seq: seq, Address: b.m.c.Host() + "/" + folder + "/" + strconv.Itoa(seq), Title: folder + "/" + strconv.Itoa(seq)}
	words = strings.Map(func(r rune) rune { // the title is an argument of a command, and is shown in terminals
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, words)
	if w := firstWords(words, titleFirstWords); w != "" {
		n.Title += " " + w
	}
	return n, nil
}

// Record records a session that was opened, before its first signal is taken.
func (b book) Record(tx *store.Tx, s opened.Session, n opened.Name, claude string, at time.Time) error {
	m := b.m
	cv := &session{id: s.ID, localID: s.ID, folder: s.Folder, seq: n.Seq, address: n.Address, title: n.Title, titled: true,
		kind: kindBackground, state: stateActive, created: at, tr: activity.Track{Activity: activity.Idle, HandClaude: claude}}
	cv.tr.Named.Ours = n.Title
	if recs, err := records.Folders(m.c, tx); err == nil && slices.ContainsFunc(recs.Known, func(k records.KnownFolder) bool { return k.Short == s.Folder && k.Retired }) {
		cv.state = stateFolderRemoved // removed while the session was being opened
	}
	if err := saveSession(tx, cv, m.c.Now()); err != nil {
		return err
	}
	if cv.state != stateActive {
		return nil
	}
	tx.AfterCommit(func() {
		m.sessions[cv.id] = cv
		m.publish(cv, "")
		m.c.Log().Info("sessions.register", "a session that nestbox opened registered", "session", cv.id, "folder", cv.folder, "address", cv.address)
	})
	return nil
}

// onSessionGone ends a session whose process is gone.
func (m *Module) onSessionGone(data any) {
	e, _ := data.(opened.Ended)
	if e.ID == "" { // it did not open
		m.judge()
		return
	}
	cv := m.sessions[e.ID]
	if cv == nil { // its last hook ended it already
		if err := m.c.Tx(func(tx *store.Tx) (err error) { cv, err = loadSession(tx, e.ID); return }); err != nil {
			m.c.Log().WarnErr("sessions.background", logx.Code(err, "db_read"), "a session that ended could not be read", "session", e.ID)
			return
		}
	}
	delete(m.ending, e.ID)
	switch {
	case cv == nil || cv.state != stateActive && cv.state != stateEnded:
	case e.Archived:
		m.archive(cv)
		m.c.Publish(facts.SetReadOthers(cv.id, false))
	case cv.state == stateActive:
		m.endBackground(cv)
	}
	m.judge()
}

func (m *Module) endBackground(cv *session) {
	cv.tr = activity.Gone(cv.tr, m.c.Now())
	cv.state = stateEnded
	m.save(cv)
	delete(m.sessions, cv.id)
	m.publish(cv, "")
	m.c.Publish(facts.SetReadOthers(cv.id, false))
	m.c.Log().Info("sessions.background", "a session that nestbox opened ended", "session", cv.id, "address", cv.address)
}

// endUnknown ends, at a start, the sessions of this kind that no process is known of:
// what is recorded of the processes can be older than what is recorded here.
func (m *Module) endUnknown() {
	for _, cv := range m.sessions {
		if cv.kind == kindBackground && !core.Opened(m.c).Has(cv.id) {
			m.endBackground(cv)
		}
	}
}
