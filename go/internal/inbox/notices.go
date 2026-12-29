package inbox

// The notices: what nestbox itself shows the user, in a turn that they began, of the
// messages that nobody has and of the open events. The hook asks for it below the first
// text of the turn and at its end; Claude is given nothing of it. What a notice tells of
// is the plan's, how it looks and when it is shown in a turn the package notice's.

import (
	"slices"

	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/notice"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// looks notes that a session, by its tool or by a command that it runs, was given a list
// of the inbox or a message.
func (m *Module) looks(call *core.Call) {
	session := call.Caller.RunSession
	if call.Caller.Class == decl.ToolProcess && !call.Caller.Hand {
		session = call.Caller.Session
	}
	if t := m.talks[session]; t != nil {
		t.notices.Looked = true
	}
}

// tells says that the turn, which the user began, will end with a notice as things stand.
func (v *view) tells(session string, t *talk) bool {
	return t.notices.User && slices.ContainsFunc(notice.Names, func(name string) bool { return len(v.ForNotice(name, v.address(session)).What) > 0 })
}

// noticeOp gives the hook what the user is shown now.
func (m *Module) noticeOp(call *core.Call) {
	var a notice.Args
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	var due []string
	session := call.Caller.Session
	t := m.talks[session]
	if t != nil {
		due = t.notices.Due(m.c, a.Event)
	}
	if len(due) == 0 {
		call.Reply(notice.Reply{})
		return
	}
	text := ""
	err := m.c.Tx(func(tx *store.Tx) error {
		v, err := m.read(tx, nil)
		if err == nil {
			address := v.address(session)
			text = t.notices.Text(a.Event, a.ID, due, notice.Source{Settings: v.notices, Events: v.events,
				For:     func(name string) plan.Telling { return v.ForNotice(name, address) },
				Message: func(id string) form.Message { return v.messages[id].Message }})
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.notice", logx.Code(err, "db_read"), "what nobody has could not be read, so nothing is shown of it")
	}
	call.Reply(notice.Reply{Text: text})
}

// noticed is the hook's report that a notice was written for Claude Code: only then it
// counts as told. After a restart of the warden in between it is told again.
func (m *Module) noticed(call *core.Call, id string) {
	session := call.Caller.Session
	if t := m.talks[session]; t != nil {
		what := t.notices.Written(id)
		if err := m.c.Tx(func(tx *store.Tx) error { return tables.SetNoticed(tx, session, ms(m.c.Now()), what...) }); err != nil {
			m.c.Log().WarnErr("inbox.notice", logx.Code(err, "db_write"), "what the user was shown could not be recorded; it is shown again")
		}
	}
	call.Reply(struct{}{})
}
