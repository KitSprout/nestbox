package inbox

// The notices: what nestbox itself shows the user, in a turn that they began, of the
// messages that nobody has and of the open events. Its place is below the first
// text of the turn or at its end; the session is given nothing of it. What a notice tells of
// is the plan's, how it looks and when it is shown in a turn the package notice's.

import (
	"errors"
	"slices"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/reach"
	"nestbox/internal/core/records"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/notice"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// looks notes that a session, by its tool or by a command that it runs, was given a list
// of the inbox or a message.
func (m *Module) looks(call *core.Call) {
	if t := m.talks[call.Caller.Within()]; t != nil {
		t.notices.Looked = true
	}
}

// onEventsListed notes the same of the events.
func (m *Module) onEventsListed(session any) {
	id, _ := session.(string)
	if t := m.talks[id]; t != nil {
		t.notices.LookedAtEvents = true
	}
}

// follow takes up the notices of the session's newest turn, where another began: as the
// sessions' records have it, which hold the present signal. The user began it where it
// began with their prompt.
func (m *Module) follow(session, folder string) {
	t := m.talkOf(session)
	t.late = false
	var began time.Time
	if err := m.c.Tx(func(tx *store.Tx) error {
		list, err := records.Talks(m.c, tx, folder)
		for _, x := range list {
			if x.ID == session {
				began = x.Turns.Newest().Began
			}
		}
		return err
	}); err != nil && !errors.Is(err, records.ErrNoReader) {
		m.c.Log().WarnErr("inbox.notice", logx.Code(err, "db_read"), "the turn of a session could not be read")
	}
	if !began.Equal(t.began) {
		t.began, t.notices = began, notice.Turn{User: !t.away && began.Equal(ms(t.at))}
	}
}

// canTell says that the turn, which the user began, can end with a notice, whichever account
// is in use: that is what the login is read for.
func canTell(v *view, session string, t *talk) bool {
	if n := v.In.Notices; !t.notices.User || !n.Inbox.On() && !n.Events.On() {
		return false
	}
	p := plan.WhicheverAccount(v.In)
	return slices.ContainsFunc(notice.Names, func(name string) bool { return len(p.ForNotice(name, v.Address(session)).What) > 0 })
}

// Show is what the user is shown now: the messages that came in, and the notices.
func (m *Module) Show(p reach.Place) (out reach.Shown) {
	var due []string
	t := m.talks[p.Session]
	if t != nil {
		if t.late && !p.End {
			m.follow(p.Session, p.Folder)
		}
		if t.late { // the end that was heard late is this one
			defer m.follow(p.Session, p.Folder)
		}
		if p.End || p.Below {
			due = t.notices.Due(m.c, !p.End, p.EndOnly)
		}
	}
	if p.End || p.Above {
		out.Messages, out.More = m.show(p.Session, p.ID, p.End)
	}
	if len(due) == 0 {
		return out
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		v, err := m.read(tx, nil)
		if err == nil {
			address := v.Address(p.Session)
			s := v.Source()
			s.For, s.Opened = func(name string) plan.Telling { return v.ForNotice(name, address) }, p.EndOnly
			out.Notice = t.notices.Text(!p.End, p.ID, due, s)
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.notice", logx.Code(err, "db_read"), "what nobody has could not be read, so nothing is shown of it")
	}
	return out
}

// Seen: what was given for the id is before the user. Only then a notice counts as told: after
// a restart of the warden in between it is told again.
func (m *Module) Seen(session, id string) {
	m.wereShown(session, id)
	if t := m.talks[session]; t != nil {
		told := t.notices.Reported(id)
		if err := m.c.Tx(func(tx *store.Tx) error {
			return tables.SetNoticed(tx, items.NextTurn, session, told.At, told.What...)
		}); err != nil {
			m.c.Log().WarnErr("inbox.notice", logx.Code(err, "db_write"), "what the user was shown could not be recorded; it is shown again")
		}
	}
}
