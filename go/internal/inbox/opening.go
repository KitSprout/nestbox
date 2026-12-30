package inbox

// A session for a message that an item of a delivery list gives a new one. The plan says
// which are due; here one is asked for, without a prompt. Once it is there it is woken with
// nestbox's line of a delivery, and the hook of that turn gives the messages as any other's
// does. What it is for is recorded with the opening itself, so a restart in between opens
// none twice.

import (
	"context"
	"errors"
	"nestbox/internal/inbox/able"
	"slices"
	"strings"
	"time"

	"nestbox/internal/claudeway/asking"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/opened"
	"nestbox/internal/core/question"
	"nestbox/internal/core/records"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/sessions"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// opening is what is kept in memory of the sessions that are asked for.
type opening struct {
	asked bool // one is, and not recorded yet: until then no other is
	// again is when one is tried again in a folder in which none could be opened for now.
	again map[string]time.Time
}

// errNotDue calls an opening off: what it was for is no longer so.
var errNotDue = logx.Code(errors.New("the messages do not wait for a new session any more"), opened.NotDue)

// notNow are the reasons for which no session can be opened that pass by themselves: the
// messages go on waiting.
var notNow = []string{"not_now", "claude_unavailable", "folder_disabled", "folder_not_listed"}

// openNew asks for the first of the new sessions that are due, once the login was read.
func (m *Module) openNew() {
	m.opening.asked = true
	records.AfterLogin(m.c, func() {
		p := m.plan(nil)
		if len(p.Openings) == 0 {
			m.opening.asked = false
			m.act(p)
			return
		}
		m.openFor(p.Openings[0])
	})
}

func (m *Module) openFor(o plan.Opening) {
	words, recorded := "", false
	_ = m.c.Tx(func(tx *store.Tx) error {
		r, err := stored.Get(tx, o.Messages[0])
		words = r.Body
		return err
	})
	if o.OneLine { // the title says no more than the text does
		words = ""
	}
	core.OpenSession(m.c, opened.Request{Folder: o.Folder, Words: words,
		Named: func(tx *store.Tx, n opened.Name, began time.Time) error {
			v, err := m.read(tx, nil)
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(v.Plan().Openings, func(x plan.Opening) bool { return x.Folder == o.Folder && slices.Equal(x.Messages, o.Messages) }) {
				return errNotDue
			}
			for _, id := range o.Messages {
				if err := tables.SetRow(tx, tables.Row{Message: id, Receiver: parties.WithoutHost(n.Address), Kind: plan.KindDelivery,
					Stage: string(plan.Sent), At: ms(began), New: true}); err != nil {
					return err
				}
			}
			if err := tables.SetTried(tx, plan.KindNew, "", ms(began), o.Messages...); err != nil {
				return err
			}
			if err := tables.SetTold(tx, sessions.Blank, parties.WithoutHost(n.Address), ms(began)); err != nil {
				return err
			}
			tx.AfterCommit(func() {
				recorded = true
				m.c.Log().Info("inbox.open", "a new session is opened for messages", "folder", o.Folder, "address", n.Address, "messages", len(o.Messages))
				m.askedFor()
			})
			return nil
		}}, func(_ opened.Session, err error) {
		if err == nil || recorded { // onNotOpened stores what became of one that was recorded
			return
		}
		switch code := logx.CodeOf(err); {
		case errors.Is(err, errNotDue):
		case slices.Contains(notNow, code):
			retry, _ := m.host.Waits()
			m.opening.again[o.Folder] = m.c.Now().Add(retry)
		default:
			if e := m.c.Tx(func(tx *store.Tx) error { return m.notOpened(tx, o.Messages, ms(m.c.Now())) }); e != nil {
				m.c.Log().WarnErr("inbox.open", logx.Code(e, "db_write"), "that no session could be opened for messages could not be recorded; it is tried again")
				m.opening.again[o.Folder] = m.c.Now().Add(asking.Retry)
			}
		}
		m.askedFor()
	})
}

// askedFor ends the asking for a session, and has a plan made for what comes next.
func (m *Module) askedFor() {
	m.opening.asked = false
	m.c.At(m.c.Now(), core.Act, "inbox.open", m.look)
}

// notOpened has messages wait unclaimed, since the session for them could not be opened.
func (m *Module) notOpened(tx *store.Tx, messages []string, at time.Time) error {
	return m.each(tx, messages, func(r *stored.Record) bool {
		if r.State != StateUnread || r.Unclaimed != nil {
			return false
		}
		r.Session, r.Unclaimed = "", &form.Unclaimed{Reason: string(plan.OpenFailed), Since: at}
		return true
	})
}

// onSessionGone stores that a session could not be opened, whoever of the wardens asked
// for it; of one that was there the sessions' own records tell.
func (m *Module) onSessionGone(data any) {
	e, _ := data.(opened.Ended)
	if e.ID != "" {
		return
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		rows, err := tables.Rows(tx)
		if err != nil {
			return err
		}
		var messages []string
		for _, r := range rows {
			if r.New && r.Stage == string(plan.Sent) && r.Receiver == parties.WithoutHost(e.Address) {
				messages = append(messages, r.Message)
			}
		}
		if len(messages) == 0 {
			return nil
		}
		if err := tables.DropRows(tx, plan.KindDelivery, parties.WithoutHost(e.Address), messages...); err != nil {
			return err
		}
		return m.notOpened(tx, messages, ms(m.c.Now()))
	})
	if err != nil { // the next plan finds it by the time
		m.c.Log().WarnErr("inbox.open", logx.Code(err, "db_write"), "that a session could not be opened could not be recorded", "address", e.Address)
	}
	m.look()
}

// stop ends new sessions that were given nothing.
func (m *Module) stop(addresses []string) {
	for _, s := range core.Opened(m.c).All() {
		address := parties.WithoutHost(s.Address)
		if !slices.Contains(addresses, address) {
			continue
		}
		if err := m.c.Tx(func(tx *store.Tx) error { return tables.DropTold(tx, sessions.Blank, address) }); err != nil {
			m.c.Log().WarnErr("inbox.open", logx.Code(err, "db_write"), "a session that was given nothing could not be ended; it is tried again", "address", address)
			continue
		}
		m.c.Log().Info("inbox.open", "a session that was opened for messages and was given none is ended", "address", address)
		m.c.Notify(core.NotifySessionBlank, s.ID)
	}
}

// begin gives a session that was opened for messages the line that begins its first turn. That
// it was given is stored first; where the line does not go it is taken back and tried again.
func (m *Module) begin(l plan.Line) {
	session := ""
	var before tables.Row // as it was before this line
	given := func(woke bool, at time.Time) error {
		return m.c.Tx(func(tx *store.Tx) error {
			rows, err := tables.Rows(tx)
			for _, r := range rows {
				if err == nil && r.New && r.Stage == string(plan.Sent) && r.At.Equal(l.Began) && slices.Contains(l.What, r.Message) {
					if session == "" {
						session, before = r.Receiver, r
					}
					r.Woke, r.Next = woke, at
					err = tables.SetRow(tx, r)
				}
			}
			return err
		})
	}
	if err := given(l.Woke, ms(m.c.Now())); err != nil || session == "" {
		return // the next plan has it again
	}
	text := question.DeliveryLine(len(l.What), asking.ID(l.Began))
	ended := func(err error) {
		if err == nil {
			m.c.Log().Info("inbox.line", "a new session was given the line that begins its turn", "session", session, "messages", len(l.What), "woken", l.Woke)
			if before.Woke { // the wake before was lost
				folder, _, _ := strings.Cut(l.Session, "/")
				m.sees(session, folder, able.Wake, false)
			}
			m.look()
			return
		}
		m.c.Log().Info("inbox.line", "a new session could not be given its line; it is tried again", "session", session, "reason", err.Error())
		if err := given(before.Woke, before.Next); err != nil {
			m.c.Log().WarnErr("inbox.line", logx.Code(err, "db_write"), "a line that was not given could not be taken back", "session", session)
		}
		m.c.At(m.c.Now().Add(firstAgain), core.Act, "inbox.plan", m.look)
	}
	if l.Woke {
		var err error
		if !m.waiters.Wake(session, question.ForWake(text)) {
			err = errNoHook
		}
		ended(err)
		return
	}
	core.Go(m.c, "inbox.line", coredecl.DeliveryAckWait, l.Socket, func(ctx context.Context, socket string) (struct{}, error) {
		return struct{}{}, m.host.Write(ctx, socket, text, false)
	}, func(_ struct{}, err error) { ended(err) })
}

// firstAgain is how soon a new session's line that could not be given is tried again.
const firstAgain = 2 * time.Second
