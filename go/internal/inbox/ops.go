package inbox

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/handover"
	"nestbox/internal/inbox/outgoing"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/reading"
	"nestbox/internal/inbox/sessions"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

func badArgs(call *core.Call, format string, a ...any) {
	call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: fmt.Sprintf(format, a...)})
}

func notFound(call *core.Call, id string) {
	call.Fail(&api.Error{Code: api.CodeNotFound, Exit: api.ExitError,
		Message: fmt.Sprintf("No message %s; run 'nestbox inbox --all' to list messages.", id)})
}

// fromSession is the session of a tool's call; "" for a terminal
// or another caller. One opened by hand has no address, so its folder's stands
// for it: what it writes comes from the folder, and an answer goes there.
func (m *Module) fromSession(call *core.Call) string {
	switch {
	case call.Caller.Class != decl.ToolProcess:
		return ""
	case call.Caller.Hand:
		return m.c.Host() + "/" + call.Caller.Folder
	}
	return call.Caller.Session
}

var allStates = []string{StateUnread, StateRead, StateExpired, StateFailed}

// shownStates are the words of the column STATE, each with the state that it is of.
var shownStates = map[string]string{StateUnread: StateUnread, form.ShownUnclaimed: StateUnread, StateRead: StateRead, form.ShownAnswered: StateRead,
	StateExpired: StateExpired, StateFailed: StateFailed}

// listOp lists messages. A session sees its own folder's messages and those of no folder
// unless it names another folder or * for all; a terminal sees all. The messages of another
// account than the one in use are left out, so the login is read first.
func (m *Module) listOp(call *core.Call) {
	var a ListArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	records.WithLogin(m.c, call, func() { m.list(call, a) })
}

func (m *Module) list(call *core.Call, a ListArgs) {
	now := m.c.Now()
	var since, until time.Time
	var err error
	if a.Since != "" {
		if since, err = textfmt.ReadTime(a.Since, now, nil); err != nil {
			badArgs(call, "since: %v", err)
			return
		}
	}
	if a.Until != "" {
		if until, err = textfmt.ReadTime(a.Until, now, nil); err != nil {
			badArgs(call, "until: %v", err)
			return
		}
	}
	if a.Unclaimed && a.State == "" {
		a.State = form.ShownUnclaimed
	}
	if shownStates[a.State] == "" && a.State != "" || a.Unclaimed && a.State != form.ShownUnclaimed {
		if a.Unclaimed {
			badArgs(call, "unclaimed and the state %s do not go together.", a.State)
			return
		}
		badArgs(call, "state %q is not one of unread, unclaimed, read, answered, expired, failed.", a.State)
		return
	}
	folder, own := a.Folder, false
	if folder == "" && m.fromSession(call) != "" {
		folder, own = call.Caller.Folder, true
	}
	if folder == "*" {
		folder = ""
	}
	var list []stored.Record
	var decided map[string]plan.Decision
	var v *view
	var addresses, titles map[string]string
	err = m.c.Tx(func(tx *store.Tx) error {
		var w string
		var args []any
		switch {
		case a.State != "":
			w, args = tables.InStates(shownStates[a.State])
		case a.All:
			w, args = tables.InStates(allStates...)
		default:
			w, args = tables.InStates(StateFailed, StateUnread)
		}
		w += tables.Listed
		switch {
		case own:
			w += " AND (m.target_folder = ? OR m.target_folder = '' AND m.target_type = ?)"
			args = append(args, folder, TargetNone)
		case folder != "":
			w += " AND m.target_folder = ?"
			args = append(args, folder)
		}
		if a.From != "" {
			hosts := records.Hosts(m.c, tx)
			w += " AND (m.source_id = ? OR m.source_folder = ?"
			args = append(args, a.From, records.FolderOf(hosts, a.From))
			for _, address := range records.Addresses(hosts, a.From) {
				w += " OR m.source_address = ?"
				args = append(args, address)
			}
			w += ")"
		}
		if !since.IsZero() {
			w += " AND m.created_at >= ?"
			args = append(args, tables.MS(since))
		}
		if !until.IsZero() {
			w += " AND m.created_at <= ?"
			args = append(args, tables.MS(until))
		}
		var err error
		if list, err = stored.Query(tx, w, args...); err != nil {
			return err
		}
		list = m.ofAccount(list)
		addresses, titles = records.SessionNames(m.c, tx)
		decided, v, err = m.decisions(tx)
		return err
	})
	if err != nil {
		call.FailErr(logx.Code(err, "db_read"))
		return
	}
	rows := make([]Row, 0, len(list))
	session, others, looked := m.fromSession(call), false, []string{}
	for _, r := range list {
		d, ok := decided[r.ID]
		row := stored.ListRow(v.Shown(r, d)).WithNames(addresses, titles)
		if a.State != "" && row.State != a.State {
			continue
		}
		row.Next, row.Why = reading.NextOf(d, ok), v.Rests(r)
		rows = append(rows, row)
		if session != "" && r.State == StateUnread && !isItem(r.Target) && !v.Belongs(r, d, session) && v.GivenTo(r.ID) == "" {
			others = true
			if by := m.lookedBefore(row, session); by != "" {
				looked = append(looked, row.ID+" by "+by)
			}
		}
	}
	offer := ""
	if others {
		offer = form.Offer(call.Caller.Hand, looked)
	}
	if a.All {
		slices.Reverse(rows)
	}
	m.looks(call)
	call.Reply(ListReply{Messages: rows, Total: len(rows), Offer: offer})
}

// lookedBefore names the other sessions that looked at a message, and when.
func (m *Module) lookedBefore(row Row, session string) string {
	var out []string
	for _, l := range row.Looked {
		if l.Session != session {
			out = append(out, core.Address(m.c, row.SessionName(l.Session))+" ("+textfmt.Time(l.At, time.Local)+")")
		}
	}
	return strings.Join(out, ", ")
}

// ofAccount leaves out the messages of another account than the one in use.
func (m *Module) ofAccount(list []stored.Record) []stored.Record {
	return slices.DeleteFunc(list, func(r stored.Record) bool { return !m.c.Facts().OfAccountInUse(r.Organization) })
}

// getShown reads a message; errOtherAccount for one of another account than the
// one in use.
func (m *Module) getShown(tx *store.Tx, id string) (stored.Record, error) {
	r, err := stored.Get(tx, id)
	if err == nil && !m.c.Facts().OfAccountInUse(r.Organization) {
		return stored.Record{}, errOtherAccount
	}
	return r, err
}

var errOtherAccount = errors.New("the message belongs to another account")

// otherAccount says why a message that is there is not shown.
func otherAccount(id string) string {
	return fmt.Sprintf("Message %s belongs to another account; it is there again once that account is in use.", id)
}

// update reads a message, lets fn change it and saves it, in one
// transaction; fn answers the call's refusal.
func (m *Module) update(call *core.Call, id string, fn func(tx *store.Tx, r *stored.Record) (*api.Error, error)) (stored.Record, bool) {
	var out stored.Record
	var refused *api.Error
	err := m.c.Tx(func(tx *store.Tx) error {
		r, err := m.getShown(tx, id)
		if err != nil {
			return err
		}
		before := r.State
		if refused, err = fn(tx, &r); refused != nil || err != nil {
			return err
		}
		out = r
		if r.State == before {
			return m.saveStatus(tx, r) // it ended earlier, or goes on as it was
		}
		return m.saveEnding(tx, r)
	})
	switch {
	case err == stored.ErrNoMessage:
		notFound(call, id)
		return out, false
	case err == errOtherAccount:
		call.Fail(&api.Error{Code: api.CodeNotFound, Exit: api.ExitError, Message: otherAccount(id)})
		return out, false
	case err != nil:
		call.FailErr(logx.Code(err, "db_write"))
		return out, false
	case refused != nil:
		call.Fail(refused)
		return out, false
	}
	return out, true
}

func refusedErr(format string, a ...any) *api.Error {
	return &api.Error{Code: "inbox_refused", Exit: api.ExitError, Message: fmt.Sprintf(format, a...)}
}

// readOp gives one message in full. The session it belongs to has it from then on; of
// any other the look is recorded, one of the same folder included.
func (m *Module) readOp(call *core.Call) {
	var a IDArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	records.WithLogin(m.c, call, func() { m.readKnown(call, a) })
}

// readKnown reads the message once the account in use is known.
func (m *Module) readKnown(call *core.Call, a IDArgs) {
	session, now := m.fromSession(call), m.c.Now()
	r, ok := m.update(call, a.ID, func(tx *store.Tx, r *stored.Record) (*api.Error, error) {
		held, err := heldBy(tx, r.ID)
		if err != nil {
			return nil, err
		}
		decided, v, err := m.decisions(tx)
		switch {
		case err != nil:
			return nil, err
		case session == "" || r.State == StateRead && r.Session == session:
		case r.State == StateUnread && (held == "" || held == session) && v.Belongs(*r, decided[r.ID], session):
			return nil, m.takes(tx, r, session, now, "")
		default:
			r.LookedAt(session, now)
		}
		return nil, nil
	})
	if !ok {
		return
	}
	m.looks(call)
	var next *extform.Next
	why, given := "", ""
	_ = m.c.Tx(func(tx *store.Tx) error {
		decided, v, err := m.decisions(tx)
		if err == nil {
			d, ok := decided[r.ID]
			r, next, why = v.Shown(r, d), reading.NextOf(d, ok), v.Why(r, d, ok)
			given = v.GivenTo(r.ID)
		}
		return err
	})
	row := m.withReplies(m.named(stored.ListRow(r)))
	row.Next, row.Why = next, why
	if session != "" && r.State == StateUnread && !isItem(r.Target) && given == "" { // else it has the message now
		var looked []string
		if by := m.lookedBefore(row, session); by != "" {
			looked = []string{by}
		}
		row.Offer = form.Offer(call.Caller.Hand, looked)
	}
	m.answer(call, row)
	m.look()
}

// withReplies adds the replies to the row's message.
func (m *Module) withReplies(row Row) Row {
	_ = m.c.Tx(func(tx *store.Tx) error {
		replies, err := stored.Query(tx, "m.reply_to = ? AND m.kind = ?", row.ID, KindReply)
		for _, rep := range m.ofAccount(replies) {
			row.Replies = append(row.Replies, ReplyRef{ID: rep.ID, From: form.FromText(rep.Message), At: rep.CreatedAt,
				Text: form.FirstWords(rep.Body, stored.TextChars)})
		}
		return err
	})
	return row
}

// named is the row with its sender's title and the addresses of the sessions
// its status names.
func (m *Module) named(row Row) Row {
	var addresses, titles map[string]string
	_ = m.c.Tx(func(tx *store.Tx) error { addresses, titles = records.SessionNames(m.c, tx); return nil })
	return row.WithNames(addresses, titles)
}

// give marks a message read by the session, and keeps that until the turn in which
// the session was given it ends. A session opened by hand has no turns that nestbox
// knows.
func give(tx *store.Tx, r *stored.Record, session string, now time.Time, note string) error {
	r.Given(session, now, note)
	if strings.Contains(session, "/") {
		return nil
	}
	return tables.Give(tx, r.ID, session, now)
}

// takes is give for a session that asks for the message itself. One that nestbox opened has
// something by then.
func (m *Module) takes(tx *store.Tx, r *stored.Record, session string, now time.Time, note string) error {
	addresses, _ := records.SessionNames(m.c, tx)
	if err := tables.DropTold(tx, sessions.Blank, parties.WithoutHost(addresses[session])); err != nil {
		return err
	}
	return give(tx, r, session, now, note)
}

func (m *Module) answer(call *core.Call, row Row) {

	call.Reply(row)
}

// markOp marks a message read or unread.
func (m *Module) markOp(call *core.Call) {
	var a MarkArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	records.WithLogin(m.c, call, func() { m.mark(call, a) })
}

func (m *Module) mark(call *core.Call, a MarkArgs) {
	if a.State != StateRead && a.State != StateUnread {
		badArgs(call, "A message is marked read or unread, not %q.", a.State)
		return
	}
	by := m.byOf(call)
	r, ok := m.update(call, a.ID, func(tx *store.Tx, r *stored.Record) (*api.Error, error) {
		if r.State == StateExpired {
			return refusedErr("Message %s expired; it can only be deleted.", r.ID), nil
		}
		if a.State == StateRead {
			if r.State != StateRead {
				r.SetState(StateRead, by, m.c.Now(), "")
			}
			return nil, tables.SettleMessage(tx, r.ID) // it stays read, whatever becomes of a turn
		}
		if over, err := outgoing.Over(context.Background(), tx, m.c.Events(), *r); err != nil || over {
			return refusedErr("Message %s tells an extension of an event that has ended since, so it is not handed over again.", r.ID), err
		}
		if opening, err := opensFor(tx, r.ID); err != nil || opening && r.State == StateUnread {
			return nil, err // it waits for a session that is being opened, and needs no second one
		}
		r.SetState(StateUnread, by, m.c.Now(), "")
		if isItem(r.Target) {
			r.ExpiresAt = outgoing.LastDay(nil, m.c.Now()) // it is handed over anew
		}
		return nil, m.begunAnew(tx, r.ID, call.Caller.Class == decl.Terminal) // what was begun with it counts no more
	})
	if !ok {
		return
	}
	m.marked(r)
	m.closeFullIfRoom()
	reply := MarkReply{ID: r.ID, State: r.State}

	call.Reply(reply)
}

// begunAnew ends what was begun with a message that waits anew. How often it was tried is
// forgotten only where the user says so at a terminal: a session that has one and the same
// message wait again and again, or two that hand it to and fro, do not go on without end.
func (*Module) begunAnew(tx *store.Tx, id string, user bool) error {
	if err := handover.Forget(tx, id); err != nil || !user {
		return err
	}
	return tables.ForgetTried(tx, id)
}

// byOf names who acted: a session, or the terminal.
func (m *Module) byOf(call *core.Call) string {
	if c := m.fromSession(call); c != "" {
		return c
	}
	return "terminal"
}

// claimOp claims a message for the calling session.
func (m *Module) claimOp(call *core.Call) {
	var a IDArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	records.WithLogin(m.c, call, func() { m.claim(call, a) })
}

func (m *Module) claim(call *core.Call, a IDArgs) {
	session := m.fromSession(call)
	if session == "" {
		call.Fail(refusedErr("A message is claimed by a session, with the tool inbox_claim."))
		return
	}
	now := m.c.Now()
	r, ok := m.update(call, a.ID, func(tx *store.Tx, r *stored.Record) (*api.Error, error) {
		held, err := heldBy(tx, r.ID)
		switch {
		case err != nil:
			return nil, err
		case isItem(r.Target):
			return noClaim(r), nil
		case r.State == StateRead && r.Session == session:
			return nil, nil
		case held != "" && held != session:
			return refusedErr("Message %s is just being given to another session; look at it again in a minute.", r.ID), nil
		case r.State == StateRead && r.Session != "":
			addresses, _ := records.SessionNames(m.c, tx)
			return refusedErr("Message %s was already given to %s. To handle it here all the same, once the user says so: "+
				"mark it unread, then claim it.", r.ID, core.Address(m.c, Row{}.WithAddress(r.Session, addresses[r.Session]).SessionName(r.Session))), nil
		case r.State == StateExpired || r.State == StateFailed:
			return refusedErr("Message %s is %s; it cannot be claimed.", r.ID, r.State), nil
		}
		return nil, m.takes(tx, r, session, now, "claimed")
	})
	if ok {
		m.answer(call, m.named(stored.RowOf(r)))
		m.look()
	}
}

// reassignOp hands a message over to another target, within the caller's
// sending scope; it becomes unread there.
func (m *Module) reassignOp(call *core.Call) {
	var a ReassignArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	next := func() { records.WithLogin(m.c, call, func() { m.reassign(call, a) }) }
	if _, ok := manifest.TargetOf(a.To); ok { // what the extensions are is read again
		call.Later()
		core.Extensions(m.c).Fresh("", next)
		return
	}
	next()
}

func (m *Module) reassign(call *core.Call, a ReassignArgs) {
	reply, err := m.Reassign(a.ID, a.To, Source{ID: m.fromSession(call), Folder: call.Caller.Folder},
		m.fromSession(call) == "")
	if err != nil {
		if rf, ok := err.(*Refusal); ok {
			call.Fail(rf.APIError())
			return
		}
		call.FailErr(err)
		return
	}
	if call.Tool != "" {
		call.Reply(fmt.Sprintf("Message %s was handed over to %s: %s.", reply.ID, a.To, reply.Next.Says(time.Local)))
		return
	}
	call.Reply(reply)
}

// Reassign hands a message over to a target, as by. A session's
// hand-over passes its folder's sending scope; anyCaller (a terminal) skips
// it.
func (m *Module) Reassign(id, to string, by Source, anyCaller bool) (WriteReply, error) {
	var out WriteReply
	var refusal *Refusal
	var expired bool
	var was stored.Record
	err := m.c.Tx(func(tx *store.Tx) error {
		r, err := m.getShown(tx, id)
		if err != nil {
			return err
		}
		was = r
		if expired = r.State == StateExpired; expired {
			return nil
		}
		w, err := parties.Look(m.c, tx)
		if err != nil {
			return err
		}
		t, ok := parties.Resolve(m.c, w, to)
		if !ok || t.OtherHost {
			p, named, why := m.resolvePerson(tx, w, &Draft{To: to})
			if refusal = why; why != nil {
				return nil
			}
			switch name, extension := extform.Named(strings.TrimSpace(to)); {
			case named:
				t, ok = p, true
			case extension:
				refusal = noExtension(name)
				return nil
			}
		}
		if ok && isItem(t.Target) {
			if refusal, err = m.mayHandTo(tx, w.Hosts, r, t.Target, by, anyCaller); refusal != nil || err != nil {
				return err
			}
			anyCaller = true // the extension's row is what counts, and no scope
		}
		switch {
		case !ok || t.OtherHost:
			refusal = &Refusal{Reason: ReasonTargetUnknown, Message: fmt.Sprintf("This host has no folder or session %s.", to)}
			return nil
		case t.Type == TargetNone:
			refusal = &Refusal{Reason: ReasonTargetUnknown, Message: "Name the folder or session to hand the message over to."}
			return nil
		case !m.c.Facts().OfAccountInUse(t.Organization):
			refusal = refuseOtherAccount(to)
			return nil
		case !anyCaller && !parties.InScope(m.c, by.Folder, t.Folder):
			refusal = &Refusal{Reason: ReasonScope, Message: parties.ScopeText(by.Folder, "hand messages over") + "."}
			return nil
		}
		out, err = m.handOver(tx, r, t, cmp.Or(by.ID, "terminal"), "", by.ID == "")
		return err
	})
	if err == stored.ErrNoMessage {
		return out, &api.Error{Code: api.CodeNotFound, Exit: api.ExitError, Message: fmt.Sprintf("The inbox has no message %s.", id)}
	}
	if err == errOtherAccount {
		return out, &api.Error{Code: api.CodeNotFound, Exit: api.ExitError, Message: otherAccount(id)}
	}
	if err != nil {
		return out, logx.Code(err, "db_write")
	}
	if expired {
		return out, refusedErr("Message %s expired; it can only be deleted.", id)
	}
	if refusal != nil {
		return out, refusal
	}
	m.marked(was) // for the extension it was for, it is gone
	return out, nil
}

// handOver has a message be for t from now on, where it waits as if it had just arrived. who
// says so, by a request of an extension's where that has an id; user, at a terminal.
func (m *Module) handOver(tx *store.Tx, r stored.Record, t parties.Resolved, who, request string, user bool) (out WriteReply, err error) {
	now := m.c.Now()
	r.Step(Step{At: now, What: stepReassigned, By: who, Note: form.HandedOver(form.ToText(r.Message), form.ToText(Message{Target: t.Target})), Request: request})
	if isItem(r.Target) && r.ExpiresAt != nil && !r.ExpiresAt.Before(r.CreatedAt.Add(outgoing.Expiry)) {
		r.ExpiresAt = nil // the week was the extension's; an end its sender gave it stays
	}
	r.Target, r.TargetRemoved, r.Remote = t.Target, false, remoteOf(t.Target, now)
	if isItem(r.Target) {
		r.ExpiresAt = outgoing.LastDay(r.ExpiresAt, now)
	}
	switch {
	case t.Organization != "":
		r.Organization = t.Organization
	case !parties.BySession(r.Source):
		r.Organization = "" // it had the account of the session it was for
	}
	r.SetState(StateUnread, who, now, "handed over")
	if err := m.saveStatus(tx, r); err != nil {
		return out, err
	}
	// Where it goes, nobody was asked about it yet.
	if err := m.begunAnew(tx, r.ID, user); err != nil {
		return out, err
	}
	decided, _, err := m.decisions(tx)
	d, ok := decided[r.ID]
	return answerOf(r.ID, d, ok), err
}

// mayHandTo says why the message is not handed over to the extension or its target t, by the
// checks of a message that is sent there; what an entry takes goes by who wrote it.
func (m *Module) mayHandTo(tx *store.Tx, hosts []string, r stored.Record, t Target, by Source, user bool) (*Refusal, error) {
	name, itself := extform.Named(t.Address)
	if !itself {
		name = t.Via
	}
	var orig *stored.Record
	if o, err := stored.Get(tx, r.ReplyTo); err == nil {
		orig = &o
	} else if err != stored.ErrNoMessage {
		return nil, err
	}
	if user {
		by.ID = ""
	} else if by.Type = SourceSession; strings.Contains(by.ID, "/") {
		by.Type = SourceFolder
	}
	d := Draft{Kind: outgoing.KindOf(r, orig, name), Source: r.Source, Labels: r.Labels, ReplyTo: r.ReplyTo, By: &by}
	if orig == nil && d.Kind == KindReply { // whose answer it is nobody can say any more
		d.Kind = KindMessage
	}
	switch taken, why := m.toItem(tx, hosts, &d, t); {
	case d.Kind == KindState:
		return &Refusal{Reason: ReasonNotAllowed, Message: fmt.Sprintf("Message %s tells an extension of a message of its own; it is handed to no other.", r.ID)}, nil
	case d.Kind == manifest.TakesEvent:
		return &Refusal{Reason: ReasonNotAllowed, Message: fmt.Sprintf("Message %s tells an extension of an event; it is handed to no other.", r.ID)}, nil
	case why != nil:
		return why, nil
	case !taken:
		return &Refusal{Reason: ReasonNotAllowed, Message: fmt.Sprintf("Extension %s takes no such reply; the message stays where it is.", name)}, nil
	}
	return m.tooLarge(r.Body, t), nil
}

// planDelete describes deleting a message.
func (m *Module) planDelete(r change.PlanRequest) (change.Plan, error) {
	var a deleteContent
	if err := json.Unmarshal(r.Content, &a); err != nil || a.ID == "" {
		return change.Plan{}, change.Refuse("inbox_no_message", "Name the message to delete by its id.")
	}
	var rec stored.Record
	err := m.c.Tx(func(tx *store.Tx) (err error) { rec, err = m.getShown(tx, a.ID); return })
	if err == stored.ErrNoMessage {
		return change.Plan{}, change.Refuse("inbox_no_message", fmt.Sprintf("The inbox has no message %s.", a.ID))
	}
	if err == errOtherAccount {
		return change.Plan{}, change.Refuse("inbox_no_message", otherAccount(a.ID))
	}
	if err != nil {
		return change.Plan{}, err
	}
	// Its first words help who typed the command; a session is given the content of a
	// message by reading it alone.
	words := ""
	if r.Caller.Class == decl.Terminal {
		words = fmt.Sprintf(": %q", form.FirstWords(rec.Body, firstWordsMax))
	}
	return change.Plan{Target: "the inbox", What: "delete " + rec.ID, Sentence: m.deleteSentence(rec, words),
		NeedsConfirm: true, Targets: []confirm.Target{{File: "inbox/" + rec.ID}}}, nil
}

func (m *Module) deleteSentence(r stored.Record, words string) string {
	return fmt.Sprintf("Delete %s (%s, %s to %s%s) now?", r.ID, r.Shown(), core.Address(m.c, form.FromText(r.Message)), core.Address(m.c, form.ToText(r.Message)), words)
}

// deletedOutcome is the result line of a confirmed deletion.
func deletedOutcome(r confirm.Record) string {
	var a deleteContent
	if json.Unmarshal([]byte(r.Content), &a) != nil || a.ID == "" {
		return ""
	}
	return a.ID + " is deleted."
}

// applyDelete deletes the message once confirmed.
func (m *Module) applyDelete(a *change.Applying) {
	var args deleteContent
	_ = json.Unmarshal([]byte(a.Change.Content), &args)
	var r stored.Record
	if err := m.c.Tx(func(tx *store.Tx) error {
		r, _ = stored.Get(tx, args.ID)
		if err := outgoing.Deleted(tx, m.c.Now(), core.Extensions(m.c), r); err != nil {
			return err
		}
		return tables.Remove(tx, args.ID)
	}); err != nil {
		a.Fail(err)
		return
	}
	m.c.Log().Info("inbox.delete", "a message was deleted", "id", args.ID)
	if r.ID != "" { // the message's words go with it
		a.Restate(m.deleteSentence(r, ""))
	}
	m.marked(r)
	m.closeFullIfRoom()
	a.Done()
}

// markForm is the answer of nestbox inbox mark --json.
type markForm struct {
	Message string `json:"message" doc:"what is true now, in one line"`
	ID      string `json:"id" doc:"the message"`
	State   string `json:"state" doc:"its state now: read or unread"`
}

func answerMark(reply json.RawMessage, _ bool) (any, error) {
	var r MarkReply
	err := json.Unmarshal(reply, &r)
	return markForm{r.line(), r.ID, r.State}, err
}

func (r MarkReply) line() string { return r.ID + " is " + r.State + "." }

func renderMark(reply json.RawMessage, out decl.Out) error {
	var r MarkReply
	if err := json.Unmarshal(reply, &r); err != nil {
		return err
	}
	out.Line(0, 2, r.line())
	return nil
}
