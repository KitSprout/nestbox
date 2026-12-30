package inbox

// What a session is given: at a turn of the user's what is due there, at one of nestbox's
// own what that was for, and at the answer to a question what the user
// wants brought in. It is set aside for the session before it is given, and counts as
// received once that is reported; without that report nobody gets it again by itself.

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/reach"
	"nestbox/internal/core/records"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/look"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/notice"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/sessions"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/inbox/text"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// Give is what the session is given at a moment.
func (m *Module) Give(r reach.Moment) reach.Gift {
	t := m.talks[r.Session]
	if t == nil {
		t = &talk{}
	}
	switch {
	case r.After && t.answered && t.brings:
	case !r.After && (t.own != "" || !t.away): // else nobody is there, and it is no line of nestbox's
	default:
		return reach.Gift{}
	}
	var due, tells bool
	err := m.c.Tx(func(tx *store.Tx) error {
		v, err := m.read(tx, nil)
		if err == nil {
			due, tells = len(dueFor(v, r, t)) > 0, !r.After && !r.Login && canTell(v, r.Session, t)
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.deliver", logx.Code(err, "db_read"), "what waits for a session could not be read")
		return reach.Gift{}
	}
	if tells && !due {
		records.AfterLogin(m.c, func() {}) // so that the account in use is known by the end of the turn; nothing waits for it
	}
	if !due && !r.After && t.own == "" {
		return reach.Gift{}
	}
	return reach.Gift{Login: due, Fill: func(room int) string {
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

// lineOf are the rows of nestbox's line that began the session's turn; none where another
// was written there since, or the turn is not nestbox's.
func lineOf(v *view, session string, t *talk) []tables.Row {
	return slices.DeleteFunc(slices.Clone(v.Rows), func(r tables.Row) bool {
		return r.Receiver != session || r.Kind != t.own || r.Stage != string(plan.Sent) && r.Stage != "" || reach.ID(r.At) != t.id
	})
}

// joined says that the line came into a turn of the session that ran already.
func joined(v *view, session string, t *talk) bool {
	i := slices.IndexFunc(v.In.Sessions, func(s plan.Session) bool { return v.ID(s.Address) == session })
	return i >= 0 && v.In.Sessions[i].Turn.Runs() && v.In.Sessions[i].Turn.Began.Before(ms(t.at))
}

// dueFor are the messages that the hook's text brings in or asks about.
func dueFor(v *view, r reach.Moment, t *talk) []plan.Bring {
	address := v.Address(r.Session)
	switch {
	case address == "":
		return nil
	case r.After:
		return v.ForAnswer(address, t.named...)
	case t.own == "":
		return v.ForTurn(address)
	case len(lineOf(v, r.Session, t)) == 0:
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
func (m *Module) give(tx *store.Tx, r reach.Moment, t *talk, room int) (string, error) {
	v, err := m.read(tx, nil)
	if err != nil {
		return "", err
	}
	if err := m.keep(tx, v, v.Plan().Changes); err != nil {
		return "", err
	}
	due := dueFor(v, r, t)
	if !r.After && t.own != "" { // the line is taken, whatever it was for
		for _, row := range lineOf(v, r.Session, t) {
			if err := tables.DropRows(tx, row.Kind, r.Session, row.Message); err != nil {
				return "", err
			}
		}
	}
	if !r.After && t.own == plan.KindNotice {
		var own []plan.Own
		if len(lineOf(v, r.Session, t)) > 0 {
			own = v.ForOwn(v.Address(r.Session))
		}
		if len(own) > 0 {
			if err := tables.ForgetTold(tx, r.Session); err != nil {
				return "", err
			}
		}
		return v.Source().TellOwn(tx, own)
	}
	if !r.After && t.own == plan.KindQuestion {
		return m.question(tx, v, r, due)
	}
	head, none := "", ""
	say := func(c reach.Case) string { return core.WayOf(m.c, r.Folder).Text(reach.Words{Case: c}) }
	switch {
	case r.After:
		none = say(reach.Elsewhere)
	case t.own == plan.KindDelivery:
		switch head, none = say(reach.Delivered), say(reach.NoDelivery); {
		case slices.ContainsFunc(lineOf(v, r.Session, t), func(row tables.Row) bool { return row.New }):
			head = say(reach.OpenedFor)
		case joined(v, r.Session, t):
			head = say(reach.Joined)
		}
	}
	if len(due) == 0 {
		return none, nil
	}
	return m.compose(tx, v, r, due, head, room)
}

// question has the session ask about what an answer would bring in now.
func (m *Module) question(tx *store.Tx, v *view, r reach.Moment, due []plan.Bring) (string, error) {
	way := core.WayOf(m.c, r.Folder)
	if len(due) == 0 {
		return way.Text(reach.Words{Case: reach.NoQuestion}), nil
	}
	var about []stored.Record
	for _, b := range due {
		about = append(about, v.Messages[b.Message])
		if err := tables.SetRow(tx, tables.Row{Message: b.Message, Receiver: r.Session, Kind: plan.KindQuestion, Stage: string(plan.Handed), At: ms(m.c.Now())}); err != nil {
			return "", err
		}
	}
	onlyTold := !slices.ContainsFunc(due, func(b plan.Bring) bool { return !b.OneLine })
	return way.Text(reach.Words{Case: reach.Asking, Messages: len(due), Senders: text.Called(called(about), notice.SendersMost), OnlyTold: onlyTold}), nil
}

// compose writes what is due into room characters below head.
func (m *Module) compose(tx *store.Tx, v *view, r reach.Moment, due []plan.Bring, head string, room int) (string, error) {
	var short, full []stored.Record
	for _, b := range due {
		if b.OneLine {
			short = append(short, v.Messages[b.Message])
		} else {
			full = append(full, v.Messages[b.Message])
		}
	}
	var lines []string
	if head != "" {
		lines = append(lines, head)
	}
	if len(short) > 0 {
		lines = append(lines, text.Short(from(m.c, short)))
	}
	_, titles := records.SessionNames(m.c, tx)
	var messages []text.Message
	for _, x := range full {
		var answers *Message
		if x.Kind == KindReply && x.ReplyTo != "" {
			if orig, err := stored.Get(tx, x.ReplyTo); err == nil {
				answers = &orig.Message
			}
		}
		messages = append(messages, text.Message{Body: x.Body, Present: func(max int) string {
			return m.present(x.Message, titles[x.Source.ID], r.Folder, answers, max)
		}, Alone: messaging.TooLong(x.ID, core.Address(m.c, form.FromText(x.Message)))})
	}
	out, took, fits := text.Fit(room, lines, messages)
	at := ms(m.c.Now())
	m.handed(r.Session, r.ID, at)
	aside := func(rs []stored.Record, oneLine bool) error {
		if len(rs) > 0 {
			if err := tables.DropTold(tx, sessions.Blank, v.Address(r.Session)); err != nil {
				return err
			}
		}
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
	if r.After { // the user said yes to these too: they come in at the next turn, and are not asked about before a while
		for _, x := range full[took:] {
			if err := tables.SetRow(tx, tables.Row{Message: x.ID, Receiver: r.Session, Kind: plan.KindQuestion, Stage: string(plan.Lost), At: at}); err != nil {
				return "", err
			}
		}
	}
	if t := m.talks[r.Session]; t != nil && t.own == plan.KindDelivery && !r.After {
		if err := m.goesOn(tx, v, r.Session, full[:took], full[took:]); err != nil {
			return "", err
		}
	}
	if took > 0 { // one line tells nothing of what they wrote
		tx.AfterCommit(func() { m.c.Notify(core.NotifyOthersGiven, r.Session) })
	}
	return out, aside(full[:took], false)
}

// goesOn takes the try back of the messages for which there was no room beside others that
// are given for the first time: the line that brings them next is another one.
func (m *Module) goesOn(tx *store.Tx, v *view, session string, given, left []stored.Record) error {
	first := slices.ContainsFunc(given, func(r stored.Record) bool {
		return !slices.ContainsFunc(v.In.Tried, func(t plan.Tried) bool {
			return t.Kind == plan.KindDelivery && t.What == r.ID && t.Session == v.Address(session) && t.Times > 1
		})
	})
	if !first {
		return nil
	}
	var ids []string
	for _, r := range left {
		ids = append(ids, r.ID)
	}
	return tables.Untry(tx, plan.KindDelivery, session, ids...)
}

// handed notes when the text id had messages set aside, for the last few texts.
func (m *Module) handed(session, id string, at time.Time) {
	t := m.talkOf(session)
	if t.texts == nil || len(t.texts) > 8 {
		t.texts = map[string]time.Time{}
	}
	t.texts[id] = at
}

// from are the senders of messages, as a session is told them.
func from(c core.Core, rs []stored.Record) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = core.Address(c, form.FromText(r.Message))
	}
	return out
}

// called are the senders of messages as a person reads them in one line: by title or name,
// or the address where they have no other.
func called(rs []stored.Record) []string {
	unknown := map[string]bool{} // sessions without an address
	out := make([]string, len(rs))
	for i, r := range rs {
		if r.Source.Type == SourceSession && r.Source.Address == "" {
			unknown[r.Source.ID] = true
			continue
		}
		name := look.Cut(form.Outside(form.ShortSender(r.Message)), shownWidth)
		out[i] = strings.ReplaceAll(name, `"`, "'") // it stands in a question that is quoted
	}
	for i, r := range rs {
		switch {
		case out[i] != "":
		case unknown[r.Source.ID] && len(unknown) > 1:
			out[i] = strconv.Itoa(len(unknown)) + " sessions"
		case unknown[r.Source.ID]:
			out[i] = "a session"
		default:
			out[i] = "a sender without a name"
		}
	}
	return out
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

// opensFor says whether a session is being opened for the message.
func opensFor(tx *store.Tx, id string) (bool, error) {
	rows, err := tables.Rows(tx)
	return slices.ContainsFunc(rows, func(r tables.Row) bool { return r.Message == id && r.New && r.Stage == string(plan.Sent) }), err
}

// Arrived: the text of that id is in the session, which has what it was given until its turn
// ends.
func (m *Module) Arrived(session, id string) {
	now := m.c.Now()
	at, known := m.talkOf(session).texts[id]
	known = known && id != ""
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
			r, err := stored.Get(tx, row.Message)
			switch {
			case errors.Is(err, stored.ErrNoMessage):
				continue
			case err != nil:
				return err
			case r.State != StateUnread || row.OneLine:
				if err := tables.DropRows(tx, row.Kind, session, row.Message); err != nil {
					return err
				}
				if r.State == StateUnread {
					m.talkOf(session).bare = append(m.talkOf(session).bare, row.Message)
					r.Notices = append(r.Notices, session)
					r.Step(Step{At: now, What: stepNotice, By: session})
					err = m.saveStatus(tx, r)
				}
			default:
				r.Step(Step{At: now, What: stepDelivered, By: session})
				r.Given(session, now, "")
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
}
