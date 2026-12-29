package inbox

// What a session is given at a hook: at a turn of the user's what is due there, at
// nestbox's own line what that was for, and at the answer to a question what the user
// wants brought in. It is set aside for the session before it is given, and counts as
// received once the hook reports it; without that report nobody gets it again by itself.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/records"
	"nestbox/internal/inbox/asking"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/notice"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/inbox/text"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// textPart is the inbox's part of what a hook brings into a session.
func (m *Module) textPart(r hooktext.Request) hooktext.Piece {
	t := m.talks[r.Session]
	if t == nil {
		t = &talk{}
	}
	switch {
	case r.Folder == "" || r.Session == "": // a session opened by hand: nothing is brought in
		return hooktext.Piece{}
	case r.Event == eventAnswer && t.answered && t.brings:
	case r.Event == eventTurnStart && (t.own != "" || !t.away): // else nobody is there, and it is no line of nestbox's
	default:
		return hooktext.Piece{}
	}
	var due, tells bool
	err := m.c.Tx(func(tx *store.Tx) error {
		v, err := m.read(tx, nil)
		if err == nil {
			due, tells = len(v.due(r, t)) > 0, r.Event == eventTurnStart && !r.Login && v.tells(r.Session, t)
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.deliver", logx.Code(err, "db_read"), "what waits for a session could not be read")
		return hooktext.Piece{}
	}
	if tells && !due {
		records.AfterLogin(m.c, func() {}) // so that the account in use is known by the end of the turn; nothing waits for it
	}
	if !due && r.Event == eventTurnStart && t.own == "" {
		return hooktext.Piece{}
	}
	return hooktext.Piece{Login: due, Fill: func(room int) string {
		var out string
		err := m.c.Tx(func(tx *store.Tx) (err error) { out, err = m.give(tx, r, t, room); return })
		if err != nil {
			m.c.Log().WarnErr("inbox.deliver", logx.Code(err, "db_write"), "the inbox's text for a session could not be made")
			return ""
		}
		m.look()
		return out
	}}
}

func (v *view) address(session string) string {
	for a, id := range v.ids {
		if id == session {
			return a
		}
	}
	return ""
}

// line are the rows of nestbox's line that began the session's turn; none where another
// was written there since, or the turn is not nestbox's.
func (v *view) line(session string, t *talk) []tables.Row {
	return slices.DeleteFunc(slices.Clone(v.rows), func(r tables.Row) bool {
		return r.Receiver != session || r.Kind != t.own || r.Stage != string(plan.Sent) && r.Stage != "" || asking.ID(r.At) != t.id
	})
}

// joined says that the line came into a turn of the session that ran already.
func (v *view) joined(session string, t *talk) bool {
	i := slices.IndexFunc(v.in.Sessions, func(s plan.Session) bool { return v.id(s.Address) == session })
	return i >= 0 && v.in.Sessions[i].Turn.Runs() && v.in.Sessions[i].Turn.Began.Before(ms(t.at))
}

// due are the messages that the hook's text brings in or asks about.
func (v *view) due(r hooktext.Request, t *talk) []plan.Bring {
	address := v.address(r.Session)
	switch {
	case address == "":
		return nil
	case r.Event == eventAnswer:
		return v.ForAnswer(address)
	case t.own == "":
		return v.ForTurn(address)
	case len(v.line(r.Session, t)) == 0:
		return nil
	case t.own == plan.KindDelivery:
		return v.ForLine(address)
	}
	if due := v.ForAnswer(address); slices.ContainsFunc(due, func(b plan.Bring) bool { return v.Asked(b.Message) }) {
		return due
	}
	return nil
}

// give makes the text and sets aside what it brings in.
func (m *Module) give(tx *store.Tx, r hooktext.Request, t *talk, room int) (string, error) {
	v, err := m.read(tx, nil)
	if err != nil {
		return "", err
	}
	if err := m.keep(tx, v, v.Plan().Changes); err != nil {
		return "", err
	}
	due := v.due(r, t)
	if r.Event == eventTurnStart && t.own != "" { // the line is taken, whatever it was for
		for _, row := range v.line(r.Session, t) {
			if err := tables.DropRows(tx, row.Kind, r.Session, row.Message); err != nil {
				return "", err
			}
		}
	}
	if r.Event == eventTurnStart && t.own == plan.KindQuestion {
		return m.question(tx, v, r, due)
	}
	head, none := "", ""
	switch {
	case r.Event == eventAnswer:
		none = asking.Elsewhere
	case t.own == plan.KindDelivery:
		if head, none = asking.Delivered, asking.NoDelivery; v.joined(r.Session, t) {
			head = asking.Joined
		}
	}
	if len(due) == 0 {
		return none, nil
	}
	return m.compose(tx, v, r, due, head, room)
}

// question has the session ask about what an answer would bring in now.
func (m *Module) question(tx *store.Tx, v *view, r hooktext.Request, due []plan.Bring) (string, error) {
	if len(due) == 0 {
		return asking.Ignore, nil
	}
	var about []record
	for _, b := range due {
		about = append(about, v.messages[b.Message])
		if err := tables.SetRow(tx, tables.Row{Message: b.Message, Receiver: r.Session, Kind: plan.KindQuestion, Stage: string(plan.Handed), At: ms(m.c.Now())}); err != nil {
			return "", err
		}
	}
	return asking.Ask(r.Folder, len(due), sendersOf(about)), nil
}

// compose writes what is due into room characters below head.
func (m *Module) compose(tx *store.Tx, v *view, r hooktext.Request, due []plan.Bring, head string, room int) (string, error) {
	var short, full []record
	for _, b := range due {
		if b.OneLine {
			short = append(short, v.messages[b.Message])
		} else {
			full = append(full, v.messages[b.Message])
		}
	}
	var lines []string
	if head != "" {
		lines = append(lines, head)
	}
	if len(short) > 0 {
		lines = append(lines, shortLine(short))
	}
	_, titles := records.SessionNames(m.c, tx)
	var messages []text.Message
	for _, x := range full {
		var answers *Message
		if x.Kind == KindReply && x.ReplyTo != "" {
			if orig, err := get(tx, x.ReplyTo); err == nil {
				answers = &orig.Message
			}
		}
		messages = append(messages, text.Message{Body: x.Body, Present: func(max int) string {
			return m.present(x.Message, titles[x.Source.ID], r.Folder, answers, max)
		}, Alone: messaging.TooLong(x.ID, form.FromText(x.Message))})
	}
	out, took, fits := text.Fit(room, lines, messages)
	at := ms(m.c.Now())
	m.handed(r.Session, r.ID, at)
	aside := func(rs []record, oneLine bool) error {
		for _, x := range rs {
			if err := tables.SetRow(tx, tables.Row{Message: x.ID, Receiver: r.Session, Kind: plan.KindDelivery, Stage: string(plan.Handed), At: at, OneLine: oneLine}); err != nil {
				return err
			}
		}
		return nil
	}
	if len(short) > 0 && fits[len(fits)-1] {
		if err := aside(short, true); err != nil {
			return "", err
		}
	}
	if r.Event == eventAnswer { // the user said yes to these too: they come in at the next turn, and are not asked about before a while
		for _, x := range full[took:] {
			if err := tables.SetRow(tx, tables.Row{Message: x.ID, Receiver: r.Session, Kind: plan.KindQuestion, Stage: string(plan.Lost), At: at}); err != nil {
				return "", err
			}
		}
	}
	return out, aside(full[:took], false)
}

// handed notes when the text id had messages set aside, for the last few texts.
func (m *Module) handed(session, id string, at time.Time) {
	t := m.talkOf(session)
	if t.texts == nil || len(t.texts) > 8 {
		t.texts = map[string]time.Time{}
	}
	t.texts[id] = at
}

// shortLine tells of messages by their number and their senders alone.
func shortLine(rs []record) string {
	return fmt.Sprintf("nestbox inbox: %d %s for this session, from %s; the content is read with inbox_read only when the user asks for it.",
		len(rs), plural(len(rs), "unread message", "unread messages"), sendersOf(rs))
}

func sendersOf(rs []record) string {
	var names []string
	count := map[string]int{}
	for _, r := range rs {
		f := form.FromText(r.Message)
		if count[f] == 0 {
			names = append(names, f)
		}
		count[f]++
	}
	const most = 20 // the line has room for its own words
	for i, n := range names[:min(len(names), most)] {
		if c := count[n]; c > 1 {
			names[i] = fmt.Sprintf("%s x%d", n, c)
		}
	}
	if n := len(names) - most; n > 0 {
		names = append(names[:most:most], fmt.Sprintf("%d more", n))
	}
	return strings.Join(names, ", ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// heldBy is the session that a message is just being given to; "" for none.
func heldBy(tx *store.Tx, id string) (string, error) {
	rows, err := tables.Rows(tx)
	for _, r := range rows {
		if r.Message == id && r.Kind == plan.KindDelivery && r.Stage == string(plan.Handed) {
			return r.Receiver, err
		}
	}
	return "", err
}

// delivered is the hook's report that its text reached Claude Code: the session has
// what it was given, until its turn ends.
func (m *Module) delivered(call *core.Call) {
	session, now := call.Caller.Session, m.c.Now()
	var a DeliveredArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if notice.Hears(a.Event) {
		m.noticed(call, a.ID)
		return
	}
	at, known := m.talkOf(session).texts[a.ID]
	known = known && a.ID != ""
	err := m.c.Tx(func(tx *store.Tx) error {
		rows, err := tables.Rows(tx)
		if err != nil {
			return err
		}
		mine := func(row tables.Row) bool {
			return row.Receiver == session && row.Kind == plan.KindDelivery && row.Stage == string(plan.Handed)
		}
		for _, row := range rows { // after a restart: the text that was handed over last
			if !known && mine(row) && row.At.After(at) {
				at = row.At
			}
		}
		for _, row := range rows {
			if !mine(row) || !row.At.Equal(at) { // another text's has a report of its own, or none
				continue
			}
			r, err := get(tx, row.Message)
			switch {
			case errors.Is(err, errNoMessage):
				continue
			case err != nil:
				return err
			case r.State != StateUnread || row.OneLine:
				if err := tables.DropRows(tx, row.Kind, session, row.Message); err != nil {
					return err
				}
				if r.State == StateUnread {
					r.Notices = append(r.Notices, session)
					r.step(Step{At: now, What: stepNotice, By: session})
					err = m.saveStatus(tx, r)
				}
			default:
				r.step(Step{At: now, What: stepDelivered, By: session})
				r.given(session, now, "")
				if err = m.saveEnding(tx, r); err == nil {
					row.Stage = string(plan.Given)
					err = tables.SetRow(tx, row)
				}
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.deliver", logx.Code(err, "db_write"), "delivered messages could not be marked read")
	}
	call.Reply(struct{}{})
	m.look()
}
