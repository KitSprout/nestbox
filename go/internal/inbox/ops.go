package inbox

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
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
	"nestbox/internal/inbox/handover"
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
// or another caller.
func fromSession(call *core.Call) string {
	if call.Caller.Class == decl.ToolProcess {
		return call.Caller.Session
	}
	return ""
}

// when reads a time, or a duration back from now.
func when(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if d, err := time.ParseDuration(s); err == nil {
		return now.Add(-d), nil
	}
	if n, err := strconv.Atoi(strings.TrimSuffix(s, "d")); err == nil && strings.HasSuffix(s, "d") {
		return now.Add(-time.Duration(n) * 24 * time.Hour), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("%q is not a time (RFC 3339 or a date) or a duration (2h, 3d)", s)
}

var allStates = []string{StateUnread, StateRead, StateInProgress, StateDone, StateSkipped, StateExpired, StateFailed}

// listOp lists messages, and the open action events with the host as
// their target. A session sees its own folder's messages unless it
// names another folder or * for all; a terminal sees all.
func (m *Module) listOp(call *core.Call) {
	var a ListArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if call.Tool != "" && a.Limit != nil && *a.Limit < 1 {
		badArgs(call, "limit: must be at least 1")
		return
	}
	now := m.c.Now()
	var since, until time.Time
	var err error
	if a.Since != "" {
		if since, err = when(a.Since, now); err != nil {
			badArgs(call, "since: %v", err)
			return
		}
	}
	if a.Until != "" {
		if until, err = when(a.Until, now); err != nil {
			badArgs(call, "until: %v", err)
			return
		}
	}
	if a.State != "" && !slices.Contains(allStates, a.State) {
		badArgs(call, "state %q is not one of %s.", a.State, strings.Join(allStates, ", "))
		return
	}
	folder := a.Folder
	if folder == "" && fromSession(call) != "" {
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
			w, args = inStates(a.State)
		case a.All:
			w, args = inStates(allStates...)
		default:
			w, args = inStates(append([]string{StateFailed}, unhandled...)...)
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
			args = append(args, ms(since))
		}
		if !until.IsZero() {
			w += " AND m.created_at <= ?"
			args = append(args, ms(until))
		}
		var err error
		if list, err = query(tx, w, args...); err != nil {
			return err
		}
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
		row := listRow(r).withNames(addresses, titles)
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
	if call.Tool != "" {
		limit := 0
		if a.All {
			limit = listCut
			if a.Limit != nil {
				limit = *a.Limit
			}
		}
		if limit > 0 && len(rows) > limit {
			reply.Messages, reply.Truncated = rows[:limit], true
		}
		call.Reply(listText(reply))
		return
	}
	call.Reply(reply)
}

// eventRow is an open action event as the inbox lists it: for the whole
// host, its id prefixed evt-, handled with event_ack.
func eventRow(e events.Event, host string) Row {
	body := e.Text()
	msg := Message{Schema: schema, ID: fmt.Sprintf("evt-%d", e.ID), Kind: KindEvent, Source: Source{Type: SourceNestbox},
		Target: Target{Type: TargetHost, Address: host}, Body: body, CreatedAt: e.Started}
	ev, _ := json.Marshal(map[string]any{"id": fmt.Sprintf("evt-%d", e.ID), "code": e.Code, "folder": e.Folder, "state": e.State})
	msg.Event = ev
	return Row{Message: msg, Status: Status{State: string(e.State), StateChangedAt: e.Updated}, From: "nestbox",
		To: host, Text: oneLine(e.Code + ": " + e.Text())}
}

// listText is the list as text, for a tool's call: the rows as the
// command lists them, a message's body cut, which inbox_read gives whole.
func listText(r ListReply) string {
	if len(r.Messages) == 0 {
		return "No messages.\n"
	}
	var b strings.Builder
	for _, row := range r.Messages {
		claimed := ""
		if row.ClaimedBy != "" {
			claimed = ", claimed by " + row.sessionName(row.ClaimedBy)
		}
		fmt.Fprintf(&b, "%s [%s] from %s to %s at %s%s: %s\n", row.ID, row.State, row.sender(), row.To,
			textfmt.Time(row.CreatedAt, time.Local), claimed+nextText(row.Next)+limitText(row), row.Text)
	}
	if r.Truncated {
		fmt.Fprintf(&b, "... %d more (a larger limit shows more)\n", r.Total-len(r.Messages))
	}
	return b.String()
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

// nextText is the step planned for a message, for a list in text.
func nextText(n *extension.Next) string {
	switch {
	case n == nil:
		return ""
	case n.What == extension.NextTurn:
		return ", next: comes in at the user's next turn"
	case n.What == extension.NextSession:
		return ", next: comes in at a new session"
	case n.What == extension.NextAfter:
		return ", next: held back until " + textfmt.Time(*n.At, time.Local)
	case n.What == extension.NextExpires:
		return ", next: held back, and expires at " + textfmt.Time(*n.At, time.Local)
	case n.At != nil:
		return ", next: handed to its extension again at " + textfmt.Time(*n.At, time.Local)
	}
	return ", next: handed to its extension"
}

// fullText is one message as text, for a tool's call.
func fullText(row Row) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s, %s, state %s\nfrom %s to %s, received %s\n", row.ID, row.Kind, row.State, row.sender(), row.To,
		textfmt.Time(row.CreatedAt, time.Local))
	if len(row.Labels) > 0 {
		fmt.Fprintf(&b, "labels: %s\n", strings.Join(row.Labels, ", "))
	}
	if row.ReplyTo != "" {
		fmt.Fprintf(&b, "in reply to %s\n", row.ReplyTo)
	}
	if row.ClaimedBy != "" {
		fmt.Fprintf(&b, "claimed by %s\n", row.sessionName(row.ClaimedBy))
	}
	b.WriteString("\n" + row.Body + "\n")
	for _, rep := range row.Replies {
		fmt.Fprintf(&b, "\nreply %s from %s at %s: %s\n", rep.ID, rep.From, textfmt.Time(rep.At, time.Local), rep.Text)
	}
	return b.String()
}

// update reads a message, lets fn change it and saves it, in one
// transaction; fn answers the call's refusal.
func (m *Module) update(call *core.Call, id string, fn func(r *record) *api.Error) (record, bool) {
	var out record
	var refused *api.Error
	err := m.c.Tx(func(tx *store.Tx) error {
		r, err := get(tx, id)
		if err != nil {
			return err
		}
		before := r.State
		if refused = fn(&r); refused != nil {
			return nil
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

// readOp gives one message in full; a session's read marks an unread
// message read by it.
func (m *Module) readOp(call *core.Call) {
	var a IDArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	session := fromSession(call)
	folder := call.Caller.Folder
	r, ok := m.update(call, a.ID, func(r *record) *api.Error {
		switch {
		case session == "":
		case (r.State == StateUnread || r.State == StateRead) && forSession(*r, session, folder) && m.closesWhenHad(r.Message, folder):
			hadWhole(r, session, m.c.Now())
		case r.State == StateUnread && forSession(*r, session, folder):
			markRead(r, session, m.c.Now())
		case !slices.Contains(r.ReadBy, session):
			// A look at a message meant for others is recorded but does not
			// take it from its receiver's subscription.
			r.ReadBy = append(r.ReadBy, session)
		}
		return nil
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
		for _, rep := range replies {
			row.Replies = append(row.Replies, ReplyRef{ID: rep.ID, From: fromText(rep.Message), At: rep.CreatedAt,
				Text: firstWords(rep.Body, inboxTextChars)})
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
	return row.withNames(addresses, titles)
}

// forSession says whether the message is for the session: it is
// the target, or of the target folder.
func forSession(r record, session, folder string) bool {
	if r.Target.Type == TargetSession {
		return r.Target.Session == session
	}
	return r.Target.Folder != "" && r.Target.Folder == folder
}

func (m *Module) answer(call *core.Call, row Row) {
	if call.Tool != "" {
		call.Reply(fullText(row))
		return
	}
	call.Reply(row)
}

// markOp marks a message done, skipped or unread.
func (m *Module) markOp(call *core.Call) {
	var a MarkArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if !slices.Contains([]string{StateDone, StateSkipped, StateUnread}, a.State) {
		badArgs(call, "A message is marked done, skipped or unread, not %q.", a.State)
		return
	}
	by := byOf(call)
	r, ok := m.update(call, a.ID, func(r *record) *api.Error {
		if r.State == StateExpired {
			return refusedErr("Message %s expired; it can only be deleted.", r.ID)
		}
		r.setState(a.State, by, m.c.Now(), "")
		if a.State == StateUnread && isItem(r.Target) {
			r.ExpiresAt = lastDay(nil, m.c.Now()) // it is handed over anew
		}
		return nil
	})
	if !ok {
		return
	}
	if isItem(r.Target) {
		m.armExpiry()
	}
	m.marked(r)
	m.closeFullIfRoom()
	reply := MarkReply{ID: r.ID, State: r.State}
	if call.Tool != "" {
		call.Reply(fmt.Sprintf("Message %s is %s.", r.ID, r.State))
		return
	}
	call.Reply(reply)
}

// byOf names who acted: a session, or the terminal.
func byOf(call *core.Call) string {
	if c := fromSession(call); c != "" {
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
	session := fromSession(call)
	if session == "" {
		call.Fail(refusedErr("A message is claimed by a session, with the tool inbox_claim."))
		return
	}
	now := m.c.Now()
	r, ok := m.update(call, a.ID, func(r *record) *api.Error {
		switch {
		case isItem(r.Target):
			return noClaim(r)
		case r.State == StateInProgress && r.ClaimedBy == session:
			return nil
		case r.State == StateInProgress:
			claimer := Row{Status: Status{ClaimedBy: r.ClaimedBy}}
			return refusedErr("Message %s is claimed by %s.", r.ID, m.named(claimer).sessionName(r.ClaimedBy))
		case r.ended():
			return refusedErr("Message %s is %s; mark it unread first to handle it again.", r.ID, r.State)
		}
		if !slices.Contains(r.ReadBy, session) {
			r.ReadBy = append(r.ReadBy, session)
		}
		r.setState(StateInProgress, session, now, "")
		r.ClaimedBy, r.ClaimedAt = session, now
		return nil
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
	reply, err := m.Reassign(a.ID, a.To, Source{Type: SourceSession, ID: fromSession(call), Folder: call.Caller.Folder},
		fromSession(call) == "")
	if err != nil {
		if rf, ok := err.(*Refusal); ok {
			call.Fail(rf.APIError())
			return
		}
		call.FailErr(err)
		return
	}
	if call.Tool != "" {
		call.Reply(fmt.Sprintf("Message %s was handed over to %s; delivery: %s%s.", reply.ID, a.To, reply.Delivery, nextText(reply.Next)))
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
		r, err := get(tx, id)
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
		case !anyCaller && !m.inScope(by.Folder, t.Folder):
			refusal = &Refusal{Reason: ReasonScope, Message: fmt.Sprintf("Folder %s may hand messages over only to its own "+
				"folder, the entry and its scope pairs (folder.messaging.scope).", by.Folder)}
			return nil
		}
		who := by.ID
		if who == "" {
			who = "terminal"
		}
		r.step(Step{At: now, What: stepReassigned, By: who, Note: toText(r.Message) + " -> " + toText(Message{Target: t.Target})})
		if isItem(r.Target) && r.ExpiresAt != nil && !r.ExpiresAt.Before(r.CreatedAt.Add(outgoingExpiry)) {
			r.ExpiresAt = nil // the week was the extension's; an end its sender gave it stays
		}
		r.Target, r.TargetRemoved = t.Target, false
		r.setState(StateUnread, who, now, "handed over")
		r.UnreadSince = now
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
	if err != nil {
		return out, logx.Code(err, "db_write")
	}
	if expired {
		return out, refusedErr("Message %s expired; it can only be deleted.", id)
	}
	if refusal != nil {
		return out, refusal
	}
	was.State = StateSkipped // for the extension it was for, it is gone
	m.marked(was)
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
	session := fromSession(call)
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
		cur, err := ownItems(tx, session)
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
		if err := setOwnItems(tx, session, cur); err != nil {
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

// deleteOp proposes deleting a message: a confirmed change.
func (m *Module) deleteOp(call *core.Call) {
	var a IDArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	content, _ := json.Marshal(a)
	p, err := m.c.Changes().Propose(change.Proposal{Kind: KindDelete, Content: content, Caller: call.Caller, TTY: call.TTY})
	if err != nil {
		call.FailErr(err)
		return
	}
	call.Reply(p)
}

// planDelete describes deleting a message.
func (m *Module) planDelete(r change.PlanRequest) (change.Plan, error) {
	var a IDArgs
	if err := json.Unmarshal(r.Content, &a); err != nil || a.ID == "" {
		return change.Plan{}, change.Refuse("inbox_no_message", "Name the message to delete by its id.")
	}
	var rec record
	err := m.c.Tx(func(tx *store.Tx) (err error) { rec, err = get(tx, a.ID); return })
	if err == errNoMessage {
		return change.Plan{}, change.Refuse("inbox_no_message", fmt.Sprintf("The inbox has no message %s.", a.ID))
	}
	if err != nil {
		return change.Plan{}, err
	}
	return change.Plan{Target: "the inbox", Change: "delete " + rec.ID,
		Sentence: fmt.Sprintf("Delete %s (%s, %s to %s: %q) now?", rec.ID, rec.State,
			fromText(rec.Message), toText(rec.Message), firstWords(rec.Body, firstWordsMax)),
		Timing: "now", NeedsConfirm: true, Lock: "inbox:" + rec.ID}, nil
}

// deletedOutcome is the result line of a confirmed deletion.
func deletedOutcome(r confirm.Record) string {
	var a IDArgs
	if json.Unmarshal([]byte(r.Content), &a) != nil || a.ID == "" {
		return ""
	}
	return a.ID + " is deleted."
}

// applyDelete deletes the message once confirmed.
func (m *Module) applyDelete(a *change.Applying) {
	var args IDArgs
	_ = json.Unmarshal([]byte(a.Change.Content), &args)
	var r record
	if err := m.c.Tx(func(tx *store.Tx) error {
		r, _ = get(tx, args.ID)
		if err := m.handBack(tx, r, StateDeleted); err != nil {
			return err
		}
		return remove(tx, args.ID)
	}); err != nil {
		a.Fail(err)
		return
	}
	m.c.Log().Info("inbox.delete", "a message was deleted", "id", args.ID)
	r.State = StateSkipped // it is gone, whatever it was
	m.marked(r)
	m.closeFullIfRoom()
	a.Done()
}

// renderRead prints one message: the list's columns as Label: value lines,
// what else it carries, its text, and its history when that holds more than
// the write.
func renderRead(reply json.RawMessage, out decl.Out) error {
	var r Row
	if err := json.Unmarshal(reply, &r); err != nil {
		return err
	}
	rows := [][2]string{{"ID", r.ID}, {"State", r.State}, {"From", r.sender()}, {"To", r.To},
		{"Received", textfmt.Time(r.CreatedAt, time.Local)}}
	optional := func(label, v string) {
		if v != "" {
			rows = append(rows, [2]string{label, v})
		}
	}
	optional("Next", strings.TrimPrefix(nextText(r.Next), ", next: "))
	optional("Labels", strings.Join(r.Labels, ", "))
	optional("Reply to", r.ReplyTo)
	if r.ClaimedBy != "" {
		optional("Claimed by", r.sessionName(r.ClaimedBy))
	}
	readers := make([]string, len(r.ReadBy))
	for i, id := range r.ReadBy {
		readers[i] = r.sessionName(id)
	}
	optional("Read by", strings.Join(readers, ", "))
	if r.ExpiresAt != nil {
		optional("Valid until", textfmt.Time(*r.ExpiresAt, time.Local))
	}
	if r.TargetRemoved {
		optional("Target", "removed")
	}
	optional("Via", r.Via)
	if p := r.Person; p != nil {
		for _, f := range []struct {
			label string
			v     *string
		}{{"Account", p.AccountID}, {"Mail", p.Mail}, {"Device", p.Device}, {"Host", p.Host}, {"Sent at", p.SentAt}} {
			if f.v != nil {
				optional(f.label, *f.v)
			}
		}
	}
	if x := r.Remote; x != nil {
		v := x.State + " (" + textfmt.Time(x.At, time.Local) + ")"
		if x.Note != "" {
			v += ": " + x.Note
		}
		optional("At the person", v)
	}
	out.Fields(rows)
	out.Blank()
	out.Verbatim(r.Body)
	if len(r.Replies) > 0 {
		out.Blank()
		out.Heading("Replies:")
		for _, rep := range r.Replies {
			out.Line(2, 4, rep.ID+"  "+textfmt.Time(rep.At, time.Local)+"  "+rep.From+"  "+rep.Text)
		}
	}
	// The history is shown when it holds more than the write, which the
	// lines above already say.
	if len(r.Steps) > 1 || len(r.Steps) == 1 && r.Steps[0].What != stepWritten {
		out.Blank()
		out.Heading("History:")
		for _, s := range r.Steps {
			line := textfmt.Time(s.At, time.Local) + "  " + s.What
			for _, p := range []string{s.State, r.stepBy(s), s.Note} {
				if p != "" {
					line += " " + p
				}
			}
			out.Line(2, 4, line)
		}
	}
	return nil
}

func renderMark(reply json.RawMessage, out decl.Out) error {
	var r MarkReply
	if err := json.Unmarshal(reply, &r); err != nil {
		return err
	}
	out.Line(0, 2, fmt.Sprintf("%s is %s.", r.ID, r.State))
	return nil
}
