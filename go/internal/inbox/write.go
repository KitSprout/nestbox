package inbox

// The write path. Every message enters the inbox here, checked in order:
// its source, its target, the sending scope, the rate and the size, then
// de-duplication and the capacity. A refusal records message_rejected, hands
// the content to the module that keeps refused content, and answers the
// sender with the reason; a duplicate is no refusal and answers with the
// message already held.

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// noteOtherHost begins the history note of a message kept for another
// host.
const noteOtherHost = "another host: "

// Draft is a message to write: what the sender gives. To is the target as
// given (a folder's short name, <host>/<name>, the host's name, a
// session's id or address, or "" for none).
type Draft struct {
	Kind        string
	Source      Source
	To          string
	Body        string
	Labels      []string
	ExpiresAt   time.Time // zero: valid until handled
	ReplyTo     string
	SourceMsgID string
	Event       json.RawMessage
}

// Refusal is a write the inbox refused: the reason code, the sentence the
// sender is answered with, and what was kept of the content.
type Refusal struct {
	Reason  string
	Message string
	Kept    core.KeptRef
}

func (r *Refusal) Error() string { return r.Message }

// APIError is the refusal as the answer of an operation.
func (r *Refusal) APIError() *api.Error {
	return &api.Error{Code: "message_" + r.Reason, Message: r.Message, Exit: api.ExitError}
}

// SourceOf is the source of a call: a session of a listed folder or of
// the entry, by the class the warden gave its caller. Anything else cannot
// write to the inbox.
func (m *Module) SourceOf(call *core.Call) (Source, error) {
	c := call.Caller
	if c.Class != decl.ToolProcess || c.Session == "" {
		return Source{}, &api.Error{Code: "message_" + ReasonSource, Exit: api.ExitError,
			Message: "Only a session of a listed folder or of the entry writes to the inbox."}
	}
	s := Source{Type: SourceSession, ID: c.Session, Folder: c.Folder}
	if cv, ok := m.c.Facts().Session(c.Session); ok {
		s.Address = cv.Address
	}
	return s, nil
}

// Write passes a message through the write path. Replies and nestbox's own
// messages skip the sending scope.
func (m *Module) Write(d Draft) (WriteReply, error) { return m.write(d, d.Kind == KindReply) }

// WriteScopedReply writes a reply that still meets the sending scope: one
// from a session that is not the message's handler.
func (m *Module) WriteScopedReply(d Draft) (WriteReply, error) {
	d.Kind = KindReply
	return m.write(d, false)
}

// WriteReply writes a reply to an earlier message: kind reply, linked to it,
// not limited by the sending scope.
func (m *Module) WriteReply(d Draft) (WriteReply, error) {
	d.Kind = KindReply
	return m.write(d, true)
}

func (m *Module) write(d Draft, skipScope bool) (WriteReply, error) {
	now := m.c.Now()
	if d.Kind == "" {
		d.Kind = KindMessage
	}
	var out WriteReply
	var refusal *Refusal
	err := m.c.Tx(func(tx *store.Tx) error {
		w, err := m.lookWorld(tx)
		if err != nil {
			return err
		}
		r, why, err := m.check(tx, w, &d, skipScope, now)
		if err != nil {
			return err
		}
		if why != nil {
			refusal = why
			return nil
		}
		if r == nil { // a duplicate
			id, _, err := bySourceMsg(tx, d.Source, d.SourceMsgID)
			out = WriteReply{ID: id, Duplicate: true, Delivery: DeliveryWaits}
			if rec, gerr := get(tx, id); gerr == nil && m.subscribed(tx, rec) {
				out.Delivery = DeliverySubscribed
			}
			return err
		}
		if err := insert(tx, *r); err != nil {
			return err
		}
		out = WriteReply{ID: r.ID, Delivery: DeliveryWaits, NotSupported: r.State == StateSkipped}
		if !out.NotSupported && m.subscribed(tx, *r) {
			out.Delivery = DeliverySubscribed
		}
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.write", logx.Code(err, "db_write"), "a message could not be written")
		return WriteReply{}, logx.Code(err, "db_write")
	}
	if refusal != nil {
		m.refuse(d, refusal, now)
		return WriteReply{}, refusal
	}
	if !out.Duplicate {
		m.armExpiry()
		m.closeFullIfRoom() // the write may have cleared ended messages
		m.c.Log().Info("inbox.write", "a message was written", "id", out.ID, "kind", d.Kind, "delivery", out.Delivery)
	}
	return out, nil
}

// check runs the checks in order and builds the record; nil without a
// refusal is a duplicate.
func (m *Module) check(tx *store.Tx, w world, d *Draft, skipScope bool, now time.Time) (*record, *Refusal, error) {
	set := m.c.Settings()
	nestbox := d.Source.Type == SourceNestbox
	if d.Source.Type == SourceExternal || d.Source.Type == SourceRemote {
		return nil, &Refusal{Reason: ReasonSource, Message: fmt.Sprintf("The source type %s is reserved and not supported.", d.Source.Type)}, nil
	}
	if !nestbox && (d.Source.Type != SourceSession || d.Source.ID == "") {
		return nil, &Refusal{Reason: ReasonSource, Message: "Only a session of a listed folder or of the entry, or nestbox, writes to the inbox."}, nil
	}
	t, ok := m.resolve(w, d.To)
	if !ok {
		return nil, &Refusal{Reason: ReasonTargetUnknown, Message: fmt.Sprintf("This host has no folder or session %s; nothing was sent.", d.To)}, nil
	}
	r := &record{Message: Message{Schema: schema, ID: "msg-" + logx.NewCID(now), Kind: d.Kind, Source: d.Source,
		Target: t.Target, Body: d.Body, CreatedAt: now, ReplyTo: d.ReplyTo, Event: d.Event, Labels: d.Labels,
		SourceMsgID: d.SourceMsgID}}
	if !d.ExpiresAt.IsZero() {
		e := d.ExpiresAt.UTC()
		r.ExpiresAt = &e
	}
	r.State, r.StateChangedAt, r.UnreadSince = StateUnread, now, now
	r.step(Step{At: now, What: stepWritten, By: fromText(r.Message), State: StateUnread})
	if t.Type == TargetNone {
		folder, why := m.dispatch(w, d.Source, d.Labels)
		r.Target.Folder = folder
		r.step(Step{At: now, What: stepDispatched, Note: folder + " (" + why + ")"})
	}
	if !t.otherHost && !nestbox && !skipScope && !m.inScope(d.Source.Folder, r.Target.Folder) {
		return nil, &Refusal{Reason: ReasonScope, Message: fmt.Sprintf("Folder %s may send only to its own folder, the entry "+
			"and its scope pairs (folder.messaging.scope); %s is outside it, so nothing was sent.", d.Source.Folder, toText(r.Message))}, nil
	}
	if !nestbox {
		if l := keyRate.Get(set); !l.Off && m.rateCount(d.Source.ID, now) >= l.V {
			return nil, &Refusal{Reason: ReasonRate, Message: fmt.Sprintf("This session sent %d messages in the last minute, "+
				"the most messaging.rate_per_minute allows; wait and send again.", l.V)}, nil
		}
	}
	if l := keyMaxBody.Get(set); !l.Off && len(d.Body) > l.V*1024 {
		return nil, &Refusal{Reason: ReasonSize, Message: fmt.Sprintf("The message is %d KB, over the %d KB messaging.max_body_kb "+
			"allows; write the content to a file and send its path instead.", (len(d.Body)+1023)/1024, l.V)}, nil
	}
	if !nestbox {
		m.rateAdd(d.Source.ID, now)
	}
	if d.SourceMsgID != "" {
		if _, dup, err := bySourceMsg(tx, d.Source, d.SourceMsgID); err != nil || dup {
			return nil, nil, err
		}
	}
	if t.otherHost {
		r.setState(StateSkipped, "nestbox", now, noteOtherHost+"carrying messages between hosts is not supported yet")
		return r, nil, nil
	}
	full, err := m.makeRoom(tx, now)
	if err != nil {
		return nil, nil, err
	}
	if full && !nestbox && d.Kind == KindMessage {
		m.openFull(tx)
		return nil, &Refusal{Reason: ReasonCapacity, Message: fmt.Sprintf("The inbox is full (inbox.capacity, %d messages); "+
			"nothing was sent. Handled messages are cleared first; unhandled ones wait to be handled or deleted.",
			keyCapacity.Get(set))}, nil
	}
	return r, nil, nil
}

// makeRoom clears ended messages, oldest first, while the inbox is full;
// it reports whether it is still full.
func (m *Module) makeRoom(tx *store.Tx, now time.Time) (bool, error) {
	n, err := count(tx)
	if err != nil {
		return false, err
	}
	capacity := keyCapacity.Get(m.c.Settings())
	if n < capacity {
		return false, nil
	}
	gone, err := deleteEnded(tx, n-capacity+1, now)
	if err != nil {
		return false, err
	}
	if gone > 0 {
		m.c.Log().Info("inbox.capacity", "ended messages were cleared to make room", "deleted", gone)
	}
	return n-gone >= capacity, nil
}

// openFull opens inbox_full.
func (m *Module) openFull(tx *store.Tx) {
	m.c.Emit(codeFull, events.Occurrence{
		Fields: map[string]string{"capacity": fmt.Sprint(keyCapacity.Get(m.c.Settings()))}})
}

// closeFullIfRoom closes inbox_full once fewer messages than the capacity
// are still to be handled; handled ones are cleared when room is needed.
func (m *Module) closeFullIfRoom() {
	var n int
	if err := m.c.Tx(func(tx *store.Tx) (err error) { n, err = countUnhandled(tx); return }); err != nil {
		return
	}
	if n < keyCapacity.Get(m.c.Settings()) {
		m.c.Resolve(codeFull, "", "")
	}
}

// refuse records a refusal: the content goes to the module that keeps it,
// and message_rejected records the fact with the kept item's id.
func (m *Module) refuse(d Draft, r *Refusal, now time.Time) {
	sender := fromText(Message{Source: d.Source})
	target := d.To
	if target != "" && !strings.Contains(target, "/") && target != m.c.Host() {
		// A folder's short name is written as its address on this host.
		target = m.c.Host() + "/" + target
	}
	r.Kept = m.c.Keep(core.Refused{Kind: "message", Sender: sender, Target: target, Time: now, Reason: r.Reason,
		Content: []byte(d.Body)})
	fields := map[string]string{"sender": sender, "target": orNone(target), "time": now.UTC().Format(time.RFC3339),
		"reason": r.Reason, "size": fmt.Sprint(len(d.Body))}
	if r.Kept.ID != "" {
		fields["content_id"] = r.Kept.ID
	} else {
		fields["not_recorded"] = r.Kept.NotRecorded
	}
	m.c.Emit(codeRejected, events.Occurrence{Key: logx.NewCID(now), Fields: fields})
	m.c.Log().Info("inbox.write", "a message was refused", "reason", r.Reason, "sender", sender)
}

func orNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "none"
	}
	return s
}

// rateCount is the number of messages the session sent in the last
// minute.
func (m *Module) rateCount(session string, now time.Time) int {
	ts := m.sent[session]
	keep := ts[:0]
	for _, t := range ts {
		if now.Sub(t) < rateWindow {
			keep = append(keep, t)
		}
	}
	if len(keep) == 0 {
		delete(m.sent, session)
	} else {
		m.sent[session] = keep
	}
	return len(keep)
}

func (m *Module) rateAdd(session string, now time.Time) {
	m.sent[session] = append(m.sent[session], now)
}
