package inbox

import (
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
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/asking"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/handover"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/logx"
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

// listOp lists messages, and the open action events with the host as
// their target. A session sees its own folder's messages unless it
// names another folder or * for all; a terminal sees all. The messages of another
// account than the one in use are left out, so the login is read first.
func (m *Module) listOp(call *core.Call) {
	var a ListArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	call.Later()
	core.WithLogin(m.c, func() { m.list(call, a) })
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
	if a.State != "" && !slices.Contains(allStates, a.State) {
		badArgs(call, "state %q is not one of %s.", a.State, strings.Join(allStates, ", "))
		return
	}
	folder := a.Folder
	if folder == "" && m.fromSession(call) != "" {
		folder = call.Caller.Folder
	}
	if folder == "*" {
		folder = ""
	}
	var list []record
	var open []events.Event
	var addresses, titles map[string]string
	next := map[string]*extension.Next{}
	held := map[string]time.Time{}
	err = m.c.Tx(func(tx *store.Tx) error {
		var w string
		var args []any
		switch {
		case a.State != "":
			w, args = tables.InStates(a.State)
		case a.All:
			w, args = tables.InStates(allStates...)
		default:
			w, args = tables.InStates(StateFailed, StateUnread)
		}
		if folder != "" {
			w += " AND m.target_folder = ?"
			args = append(args, folder)
		}
		if a.From != "" {
			w += " AND (m.source_address = ? OR m.source_id = ? OR m.source_folder = ?)"
			args = append(args, a.From, a.From, a.From)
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
		if list, err = query(tx, w, args...); err != nil {
			return err
		}
		list = m.ofAccount(list)
		addresses, titles = core.SessionNames(m.c, tx)
		p, err := m.planner(tx)
		if err != nil {
			return err
		}
		for _, r := range list {
			next[r.ID] = p.of(r)
			if until := m.ask.Limited(r.Target.Folder); !until.IsZero() && next[r.ID] != nil && p.bySelf(r) {
				held[r.ID] = until.UTC()
			}
		}
		if a.State == "" && a.From == "" {
			// --all lists the ended action events too, as it does the
			// ended messages.
			open, err = m.c.Events().ListTx(context.Background(), tx, a.All)
		}
		return err
	})
	if err != nil {
		call.FailErr(logx.Code(err, "db_read"))
		return
	}
	rows := make([]Row, 0, len(list)+len(open))
	for _, e := range open {
		// The time filters hold for events as for messages: by when each
		// began.
		if e.Kind != events.Action || !since.IsZero() && e.Started.Before(since) || !until.IsZero() && e.Started.After(until) {
			continue
		}
		rows = append(rows, eventRow(e, m.c.Host()))
	}
	for _, r := range list {
		row := listRow(r).WithNames(addresses, titles)
		row.Next = next[r.ID]
		if until, ok := held[r.ID]; ok {
			row.Held, row.HeldUntil = heldLimit, &until
		}
		rows = append(rows, row)
	}
	if a.All {
		slices.Reverse(rows)
	}
	reply := ListReply{Messages: rows, Total: len(rows)}

	call.Reply(reply)
}

// eventRow is an open action event as the inbox lists it: for the whole
// host, its id prefixed evt-, handled with events_ack.
func eventRow(e events.Event, host string) Row {
	body := e.Text()
	msg := Message{Schema: schema, ID: fmt.Sprintf("evt-%d", e.ID), Kind: KindEvent, Source: Source{Type: SourceNestbox},
		Target: Target{Type: TargetHost, Address: host}, Body: body, CreatedAt: e.Started}
	ev, _ := json.Marshal(map[string]any{"id": fmt.Sprintf("evt-%d", e.ID), "code": e.Code, "folder": e.Folder, "state": e.State})
	msg.Event = ev
	return Row{Message: msg, Status: Status{State: string(e.State), StateChangedAt: e.Updated}, From: "nestbox",
		To: host, Text: form.OneLine(e.Code + ": " + e.Text())}
}

// heldLimit is why a message that would come in by itself waits: its folder
// started as many such turns in the hour as it may.
const heldLimit = "hourly_limit"

// limitText says, for a list in text, that a message waits for the hour's
// limit of turns that bring messages in by themselves.
func limitText(r Row) string {
	if r.Held != heldLimit || r.HeldUntil == nil {
		return ""
	}
	return fmt.Sprintf(" (the folder started %d turns by itself in the last hour; none more before %s)",
		asking.TurnsPerHour, textfmt.Time(*r.HeldUntil, time.Local))
}

// ofAccount leaves out the messages of another account than the one in use.
func (m *Module) ofAccount(list []record) []record {
	return slices.DeleteFunc(list, func(r record) bool { return !m.c.Facts().OfAccountInUse(r.Organization) })
}

// getShown reads a message; errOtherAccount for one of another account than the
// one in use.
func (m *Module) getShown(tx *store.Tx, id string) (record, error) {
	r, err := get(tx, id)
	if err == nil && !m.c.Facts().OfAccountInUse(r.Organization) {
		return record{}, errOtherAccount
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
func (m *Module) update(call *core.Call, id string, fn func(tx *store.Tx, r *record) (*api.Error, error)) (record, bool) {
	var out record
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
	case err == errNoMessage:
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

// readOp gives one message in full. The session it is for, or one of the folder
// it is for, has it from then on; of any other the look is recorded.
func (m *Module) readOp(call *core.Call) {
	var a IDArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	call.Later()
	core.WithLogin(m.c, func() { m.readKnown(call, a) })
}

// readKnown reads the message once the account in use is known.
func (m *Module) readKnown(call *core.Call, a IDArgs) {
	session, now := m.fromSession(call), m.c.Now()
	r, ok := m.update(call, a.ID, func(tx *store.Tx, r *record) (*api.Error, error) {
		switch {
		case session == "" || r.State == StateRead && r.Session == session:
		case r.State == StateUnread && forSession(*r, session, call.Caller.Folder):
			return nil, give(tx, r, session, now, "")
		default:
			r.lookedAt(session, now)
		}
		return nil, nil
	})
	if !ok {
		return
	}
	row := m.withReplies(m.named(rowOf(r)))
	_ = m.c.Tx(func(tx *store.Tx) error { row.Next = m.nextOf(tx, r); return nil })
	m.answer(call, row)
}

// withReplies adds the replies to the row's message.
func (m *Module) withReplies(row Row) Row {
	_ = m.c.Tx(func(tx *store.Tx) error {
		replies, err := query(tx, "m.reply_to = ? AND m.kind = ?", row.ID, KindReply)
		for _, rep := range m.ofAccount(replies) {
			row.Replies = append(row.Replies, ReplyRef{ID: rep.ID, From: form.FromText(rep.Message), At: rep.CreatedAt,
				Text: form.FirstWords(rep.Body, inboxTextChars)})
		}
		return err
	})
	return row
}

// named is the row with its sender's title and the addresses of the sessions
// its status names.
func (m *Module) named(row Row) Row {
	var addresses, titles map[string]string
	_ = m.c.Tx(func(tx *store.Tx) error { addresses, titles = core.SessionNames(m.c, tx); return nil })
	return row.WithNames(addresses, titles)
}

// forSession says whether the message is for the session: it is the target, or of
// the target folder.
func forSession(r record, session, folder string) bool {
	if r.Target.Type == TargetSession {
		return r.Target.Session == session
	}
	return r.Target.Folder != "" && r.Target.Folder == folder
}

// give marks a message read by the session, and keeps that until the turn in which
// the session was given it ends. A session opened by hand has no turns that nestbox
// knows.
func give(tx *store.Tx, r *record, session string, now time.Time, note string) error {
	r.given(session, now, note)
	if strings.Contains(session, "/") {
		return nil
	}
	return tables.Give(tx, r.ID, session, now)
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
	call.Later()
	core.WithLogin(m.c, func() { m.mark(call, a) })
}

func (m *Module) mark(call *core.Call, a MarkArgs) {
	if a.State != StateRead && a.State != StateUnread {
		badArgs(call, "A message is marked read or unread, not %q.", a.State)
		return
	}
	by := m.byOf(call)
	r, ok := m.update(call, a.ID, func(tx *store.Tx, r *record) (*api.Error, error) {
		if r.State == StateExpired {
			return refusedErr("Message %s expired; it can only be deleted.", r.ID), nil
		}
		if a.State == StateRead {
			if r.State != StateRead {
				r.setState(StateRead, by, m.c.Now(), "")
			}
			return nil, tables.SettleMessage(tx, r.ID) // it stays read, whatever becomes of a turn
		}
		r.setState(StateUnread, by, m.c.Now(), "")
		if isItem(r.Target) {
			r.ExpiresAt = lastDay(nil, m.c.Now()) // it is handed over anew
		}
		m.unhold(r.ID)
		return nil, handover.Forget(tx, r.ID) // what was begun with it counts no more
	})
	if !ok {
		return
	}
	m.armExpiry()
	m.marked(r)
	m.closeFullIfRoom()
	reply := MarkReply{ID: r.ID, State: r.State}

	call.Reply(reply)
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
	call.Later()
	core.WithLogin(m.c, func() { m.claim(call, a) })
}

func (m *Module) claim(call *core.Call, a IDArgs) {
	session := m.fromSession(call)
	if session == "" {
		call.Fail(refusedErr("A message is claimed by a session, with the tool inbox_claim."))
		return
	}
	now := m.c.Now()
	r, ok := m.update(call, a.ID, func(tx *store.Tx, r *record) (*api.Error, error) {
		switch {
		case isItem(r.Target):
			return noClaim(r), nil
		case r.State == StateRead && r.Session == session:
			return nil, nil
		case m.heldBy(r.ID) != "" && m.heldBy(r.ID) != session:
			return refusedErr("Message %s is just being given to another session; look at it again in a minute.", r.ID), nil
		case r.State == StateRead && r.Session != "":
			addresses, _ := core.SessionNames(m.c, tx)
			return refusedErr("Message %s was already given to %s. To handle it here all the same, once the user says so: "+
				"mark it unread, then claim it.", r.ID, Row{}.WithAddress(r.Session, addresses[r.Session]).SessionName(r.Session)), nil
		case r.State == StateExpired || r.State == StateFailed:
			return refusedErr("Message %s is %s; it cannot be claimed.", r.ID, r.State), nil
		}
		return nil, give(tx, r, session, now, "claimed")
	})
	if ok {
		m.answer(call, m.named(rowOf(r)))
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
	call.Later()
	core.WithLogin(m.c, func() { m.reassign(call, a) })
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
		call.Reply(fmt.Sprintf("Message %s was handed over to %s; delivery: %s%s.", reply.ID, a.To, reply.Delivery, form.NextText(reply.Next)))
		return
	}
	call.Reply(reply)
}

// Reassign hands a message over to a target, as by. A session's
// hand-over passes its folder's sending scope; anyCaller (a terminal) skips
// it.
func (m *Module) Reassign(id, to string, by Source, anyCaller bool) (WriteReply, error) {
	now := m.c.Now()
	var out WriteReply
	var refusal *Refusal
	var expired bool
	var was record
	err := m.c.Tx(func(tx *store.Tx) error {
		r, err := m.getShown(tx, id)
		if err != nil {
			return err
		}
		was = r
		if expired = r.State == StateExpired; expired {
			return nil
		}
		w, err := m.lookWorld(tx)
		if err != nil {
			return err
		}
		t, ok := m.resolve(w, to)
		switch {
		case !ok || t.otherHost:
			refusal = &Refusal{Reason: ReasonTargetUnknown, Message: fmt.Sprintf("This host has no folder or session %s.", to)}
			return nil
		case t.Type == TargetNone || t.Type == TargetExtension:
			refusal = &Refusal{Reason: ReasonTargetUnknown, Message: "Name the folder or session to hand the message over to."}
			return nil
		case !m.c.Facts().OfAccountInUse(t.organization):
			refusal = refuseOtherAccount(to)
			return nil
		case !anyCaller && !m.inScope(by.Folder, t.Folder):
			refusal = &Refusal{Reason: ReasonScope, Message: fmt.Sprintf("Folder %s may hand messages over only to its own "+
				"folder, the entry and its scope pairs (folder.messaging.scope).", by.Folder)}
			return nil
		}
		who := by.ID
		if who == "" {
			who = "terminal"
		}
		r.step(Step{At: now, What: stepReassigned, By: who, Note: form.ToText(r.Message) + " -> " + form.ToText(Message{Target: t.Target})})
		if isItem(r.Target) && r.ExpiresAt != nil && !r.ExpiresAt.Before(r.CreatedAt.Add(outgoingExpiry)) {
			r.ExpiresAt = nil // the week was the extension's; an end its sender gave it stays
		}
		r.Target, r.TargetRemoved = t.Target, false
		switch {
		case t.organization != "":
			r.Organization = t.organization
		case !bySession(r.Source):
			r.Organization = "" // it had the account of the session it was for
		}
		m.unhold(r.ID)
		r.setState(StateUnread, who, now, "handed over")
		if err := m.saveStatus(tx, r); err != nil {
			return err
		}
		// Where it goes, nobody was asked about it yet.
		if err := handover.Forget(tx, r.ID); err != nil {
			return err
		}
		out = WriteReply{ID: r.ID, Next: m.nextOf(tx, r)}
		out.Delivery = deliveryOf(out.Next)
		return nil
	})
	if err == errNoMessage {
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

// subscribeOp adds items to the calling session's own subscription.
func (m *Module) subscribeOp(call *core.Call) { m.ownOp(call, true) }

// unsubscribeOp removes items, or all of them.
func (m *Module) unsubscribeOp(call *core.Call) { m.ownOp(call, false) }

func (m *Module) ownOp(call *core.Call, add bool) {
	var a SubscribeArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	session := m.fromSession(call)
	if session == "" {
		call.Fail(refusedErr("A session subscribes for itself, with the tool inbox_subscribe."))
		return
	}
	subs, err := events.ParseSubscriptions(a.Items)
	if err != nil {
		badArgs(call, "items: %v", err)
		return
	}
	if add && len(a.Items) == 0 {
		badArgs(call, "Name the items to subscribe to: direct, messages, events, or tables.")
		return
	}
	var items []any
	all := subs // with its folder's and its other items
	err = m.c.Tx(func(tx *store.Tx) error {
		cur, err := tables.OwnItems(tx, session)
		if err != nil {
			return err
		}
		switch {
		case add:
			for _, it := range a.Items {
				if !slices.ContainsFunc(cur, func(c any) bool { return sameItem(c, it) }) {
					cur = append(cur, it)
				}
			}
		case len(a.Items) == 0:
			cur = nil
		default:
			cur = slices.DeleteFunc(cur, func(c any) bool {
				return slices.ContainsFunc(a.Items, func(it any) bool { return sameItem(c, it) })
			})
		}
		items = cur
		if err := tables.SetOwnItems(tx, session, cur); err != nil {
			return err
		}
		all = m.subsOf(tx, call.Caller.Folder, session)
		return nil
	})
	if err != nil {
		call.FailErr(logx.Code(err, "db_write"))
		return
	}
	if items == nil {
		items = []any{}
	}
	m.ask.Look()
	m.c.Log().Info("inbox.subscribe", "a session's own subscription changed", "session", session, "items", len(items))
	if call.Tool != "" {
		b, _ := json.Marshal(items)
		text := "Subscribed by the session itself, in addition to its folder: " + string(b) + "."
		if s := heldText(subs, all, "at the user's next turn", "when this session starts again"); add && s != "" {
			text += " With at: " + s + "." + asksAt(m.c.Settings(), subs, all, "The user is asked once they have")
		}
		call.Reply(text)
		return
	}
	call.Reply(SubscribeReply{Items: items})
}

func sameItem(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// planDelete describes deleting a message.
func (m *Module) planDelete(r change.PlanRequest) (change.Plan, error) {
	var a deleteContent
	if err := json.Unmarshal(r.Content, &a); err != nil || a.ID == "" {
		return change.Plan{}, change.Refuse("inbox_no_message", "Name the message to delete by its id.")
	}
	var rec record
	err := m.c.Tx(func(tx *store.Tx) (err error) { rec, err = m.getShown(tx, a.ID); return })
	if err == errNoMessage {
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
	return change.Plan{Target: "the inbox", What: "delete " + rec.ID, Sentence: deleteSentence(rec, words),
		NeedsConfirm: true, Targets: []confirm.Target{{File: "inbox/" + rec.ID}}}, nil
}

func deleteSentence(r record, words string) string {
	return fmt.Sprintf("Delete %s (%s, %s to %s%s) now?", r.ID, r.Shown(), form.FromText(r.Message), form.ToText(r.Message), words)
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
	var r record
	if err := m.c.Tx(func(tx *store.Tx) error {
		r, _ = get(tx, args.ID)
		if err := m.handBack(tx, r, StateDeleted); err != nil {
			return err
		}
		return tables.Remove(tx, args.ID)
	}); err != nil {
		a.Fail(err)
		return
	}
	m.c.Log().Info("inbox.delete", "a message was deleted", "id", args.ID)
	if r.ID != "" { // the message's words go with it
		a.Restate(deleteSentence(r, ""))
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
