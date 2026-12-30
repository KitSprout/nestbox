package inbox

// The write path. Every message enters the inbox here, checked in order:
// its source, its target, the sending scope, the rate and the size, then
// de-duplication and the capacity. A refusal records message_rejected, hands
// the content to the module that keeps refused content, and answers the
// sender with the reason; a duplicate is no refusal and answers with the
// message already held.

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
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
	Title       string // a few words, one line; "" for none
	Body        string
	Labels      []string
	ExpiresAt   time.Time // zero: valid until handled
	ReplyTo     string
	SourceMsgID string
	Event       json.RawMessage
	Handling    string // data: lowered by its sender
	// Via and Person are of a message from a person: the inbox extension that
	// brought it in, and who wrote it.
	Via    string
	Person *Person
	// MayReach says, for an extension's message, whether the user lets it
	// send to the target.
	MayReach func(Target) bool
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
	s := Source{Type: SourceSession, ID: m.fromSession(call), Folder: c.Folder}
	if c.Hand {
		s.Type, s.Address = SourceFolder, s.ID
	} else if cv, ok := m.c.Facts().Session(c.Session); ok {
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
	out, err := m.writeAll([]Draft{d}, skipScope)
	if err != nil {
		return WriteReply{}, err
	}
	return out[0], nil
}

// WriteAll writes one message to each of several targets: every one is
// checked first, and one refused refuses all; then all are written in one
// transaction, so that none is written when that fails.
func (m *Module) WriteAll(ds []Draft) ([]WriteReply, error) { return m.writeAll(ds, false) }

// errRefusedAll rolls back the messages written before one was refused.
var errRefusedAll = errors.New("one of the messages was refused")

func (m *Module) writeAll(ds []Draft, skipScope bool) ([]WriteReply, error) {
	now := m.c.Now()
	for i := range ds {
		if ds[i].Kind == "" {
			ds[i].Kind = KindMessage
		}
	}
	out, written := make([]WriteReply, len(ds)), make([]*stored.Record, len(ds))
	var refusal *Refusal
	var refused Draft
	var counted map[string]int
	err := m.c.Tx(func(tx *store.Tx) error {
		counted = map[string]int{}
		w, err := parties.Look(m.c, tx)
		if err != nil {
			return err
		}
		for i := range ds {
			d := &ds[i]
			r, why, err := m.check(tx, w, d, skipScope, now, counted)
			if err != nil {
				return err
			}
			if why != nil {
				if len(ds) > 1 { // say which of the targets was refused
					why.Message = fmt.Sprintf("To %s: %s", orNone(d.To), why.Message)
				}
				refusal, refused = why, *d
				return errRefusedAll
			}
			if r == nil { // a duplicate
				id, _, err := tables.BySourceMsg(tx, d.Source.Type, d.Source.ID, d.Via, d.SourceMsgID)
				out[i] = WriteReply{ID: id, Duplicate: true}
				if err != nil {
					return err
				}
				continue
			}
			if err := stored.Insert(tx, *r); err != nil {
				return err
			}
			if err := m.answered(tx, *r, now); err != nil {
				return err
			}
			out[i], written[i] = WriteReply{ID: r.ID, NotSupported: notSupported(r.Steps)}, r
		}
		decided, v, err := m.decisions(tx)
		if err != nil {
			return err
		}
		for i, o := range out {
			d, ok := decided[o.ID]
			out[i] = answerOf(o.ID, d, ok)
			out[i].Duplicate, out[i].NotSupported = o.Duplicate, o.NotSupported
			if r := written[i]; r != nil && r.Kind == KindMessage && parties.BySession(r.Source) && !o.NotSupported {
				out[i].ReplyNext = v.AnswerTo(*r)
			}
		}
		tx.AfterCommit(m.look)
		return err
	})
	if refusal != nil {
		if refusal.Reason == ReasonCapacity {
			m.openFull() // after the roll-back, which would take the event too
		}
		m.refuse(refused, refusal, now)
		return nil, refusal
	}
	if err != nil {
		m.c.Log().WarnErr("inbox.write", logx.Code(err, "db_write"), "a message could not be written")
		return nil, logx.Code(err, "db_write")
	}
	for key, n := range counted {
		for range n {
			m.rateAdd(key, now)
		}
	}
	for i, o := range out {
		if !o.Duplicate {
			m.closeFullIfRoom() // the write may have cleared ended messages
			m.c.Log().Info("inbox.write", "a message was written", "id", o.ID, "kind", ds[i].Kind, "delivery", o.Delivery)
		}
	}
	return out, nil
}

// titleMax is the longest title of a message.
//
//nestbox:fixed message_title_max
const titleMax = 100

// titleRefusal says why a message cannot have the title; "" where it can.
func titleRefusal(title string) string {
	switch n := utf8.RuneCountInString(title); {
	case strings.ContainsFunc(title, func(r rune) bool { return r == '\u2028' || r == '\u2029' || r == '\u0085' || r >= '\n' && r <= '\r' }):
		return "The title has a line break; give it one line, and put the rest into the text. Nothing was sent."
	case n > titleMax:
		return fmt.Sprintf("The title has %d characters, over the %d that one can have; shorten it, and put the rest into the text. Nothing was sent.", n, titleMax)
	}
	return ""
}

// check runs the checks in order and builds the record; nil without a
// refusal is a duplicate. counted are the messages of each sender already
// checked in this write, which count against the rate and are counted here.
func (m *Module) check(tx *store.Tx, w parties.World, d *Draft, skipScope bool, now time.Time, counted map[string]int) (*stored.Record, *Refusal, error) {
	set := m.c.Settings()
	nestbox := d.Source.Type == SourceNestbox
	fromPerson := d.Source.Type == SourcePerson
	ext := d.Source.Type == SourceExtension || fromPerson
	if d.Source.Type == SourceExternal {
		return nil, &Refusal{Reason: ReasonSource, Message: fmt.Sprintf("The source type %s is reserved and not supported.", d.Source.Type)}, nil
	}
	if !nestbox && (!parties.BySession(d.Source) && !ext || d.Source.ID == "") {
		return nil, &Refusal{Reason: ReasonSource, Message: "Only a session of a listed folder or of the entry, an installed " +
			"extension that sends messages, or nestbox writes to the inbox."}, nil
	}
	sender := d.Source.ID // the extension that sends, by its name
	if fromPerson {
		sender = d.Via
	}
	var t parties.Resolved
	var via *extform.InboxExtension
	p, isPerson, why := m.resolvePerson(tx, w, d)
	switch {
	case why != nil:
		return nil, why, nil
	case isPerson:
		t, via = p.target, &p.via
	default:
		var ok bool
		t, ok = parties.Resolve(m.c, w, d.To)
		if name, ext := extform.Named(strings.TrimSpace(d.To)); !ok && ext {
			return nil, &Refusal{Reason: ReasonTargetUnknown, Message: fmt.Sprintf("No installed extension %s takes messages; nothing was sent.", name)}, nil
		}
		if !ok {
			return nil, &Refusal{Reason: ReasonTargetUnknown, Message: fmt.Sprintf("This host has no folder or session %s; nothing was sent.", d.To)}, nil
		}
		if parties.BySession(d.Source) && !m.c.Facts().OfAccountInUse(t.Organization) {
			return nil, refuseOtherAccount(d.To), nil
		}
		if t.OtherHost && t.Type == TargetFolder {
			if why := m.otherHostRefusal(d.To); why != nil {
				return nil, why, nil
			}
		}
	}
	r := &stored.Record{Message: Message{Schema: schema, ID: "msg-" + logx.NewCID(now), Kind: d.Kind, Source: d.Source,
		Target: t.Target, Title: d.Title, Body: d.Body, CreatedAt: now, ReplyTo: d.ReplyTo, Event: d.Event, Labels: d.Labels,
		SourceMsgID: d.SourceMsgID, Handling: d.Handling, Person: d.Person,
		Organization: parties.Account(m.c, w, d.Source, t)}}
	if fromPerson {
		r.Via = d.Via
	}
	if !d.ExpiresAt.IsZero() {
		e := d.ExpiresAt.UTC()
		r.ExpiresAt = &e
	}
	taken := false
	if t.Type == TargetExtension {
		name, _ := extform.Named(t.Address)
		s, _ := core.Extensions(m.c).Sending(name)
		if s.Inbox != nil && d.Kind == KindMessage {
			return nil, &Refusal{Reason: ReasonTargetUnknown, Message: fmt.Sprintf("Extension %s carries messages to people: "+
				"write to person:<name>, and call inbox_targets to see whom it reaches. Nothing was sent.", name)}, nil
		}
		var why *Refusal
		if taken, why = forExtension(tx, w.Hosts, d, name, s); why != nil {
			return nil, why, nil
		}
		if taken {
			r.ExpiresAt = lastDay(r.ExpiresAt, now)
		}
	}
	if via != nil {
		if why := mayWritePerson(w.Hosts, d, *via); why != nil {
			return nil, why, nil
		}
		r.Via, r.ExpiresAt = via.Name, lastDay(r.ExpiresAt, now)
		r.Remote = &Remote{State: RemoteHeld, At: now.UTC()}
	}
	if ext && (t.OtherHost || isItem(t.Target) || t.Type != TargetNone && (d.MayReach == nil || !d.MayReach(t.Target))) {
		return nil, &Refusal{Reason: ReasonNotAllowed, Message: fmt.Sprintf("Extension %s may not send to %s; run 'nestbox "+
			"extensions set %s' in a terminal to choose the folders it sends to.", sender, orNone(d.To), sender)}, nil
	}
	r.State, r.StateChangedAt, r.UnreadSince = StateUnread, now, now
	r.Step(Step{At: now, What: stepWritten, By: form.FromText(r.Message), State: StateUnread})
	if t.Type == TargetNone && !ext { // what an extension leaves without a folder belongs to none
		folder, why := parties.Dispatch(m.c, w, d.Source, d.Labels)
		r.Target.Folder = folder
		r.Step(Step{At: now, What: stepDispatched, Note: folder + " (" + why + ")"})
	}
	if !t.OtherHost && !nestbox && !ext && !isItem(t.Target) && !skipScope && !parties.InScope(m.c, d.Source.Folder, r.Target.Folder) {
		return nil, &Refusal{Reason: ReasonScope, Message: fmt.Sprintf("%s; %s is outside it, so nothing was sent.",
			parties.ScopeText(d.Source.Folder, "send"), core.Address(m.c, form.ToText(r.Message)))}, nil
	}
	key := rateKey(d.Source, d.Via)
	if !nestbox {
		if l := keyRate.Get(set); !l.Off && m.rateCount(key, now)+counted[key] >= l.V {
			who := "This session"
			if ext {
				who = "Extension " + sender
			}
			return nil, &Refusal{Reason: ReasonRate, Message: fmt.Sprintf("%s sent %d messages in the last minute, "+
				"the most messaging.rate_per_minute allows; wait and send again.", who, l.V)}, nil
		}
	}
	if why := titleRefusal(d.Title); why != "" {
		return nil, &Refusal{Reason: ReasonSize, Message: why}, nil
	}
	if l := keyMaxBody.Get(set); !l.Off || via != nil && via.Inbox.MaxTextKB > 0 {
		limit, what := l.V, "messaging.max_body_kb"
		if via != nil && via.Inbox.MaxTextKB > 0 && (l.Off || via.Inbox.MaxTextKB < limit) {
			limit, what = via.Inbox.MaxTextKB, "extension "+via.Name
		}
		if len(d.Body) > limit*1024 {
			advice := "write the content to a file and send its path instead"
			if via != nil {
				advice = "a person elsewhere cannot read a file of this host, so shorten the message or split it"
			}
			return nil, &Refusal{Reason: ReasonSize, Message: fmt.Sprintf("The message is %d KB, over the %d KB %s "+
				"allows; %s.", (len(d.Body)+1023)/1024, limit, what, advice)}, nil
		}
	}
	if !nestbox {
		counted[key]++
	}
	if d.SourceMsgID != "" {
		if _, dup, err := tables.BySourceMsg(tx, d.Source.Type, d.Source.ID, d.Via, d.SourceMsgID); err != nil || dup {
			return nil, nil, err
		}
	}
	if t.OtherHost {
		r.SetState(StateFailed, "nestbox", now, noteOtherHost+"carrying messages between hosts is not supported yet")
		return r, nil, nil
	}
	if t.Type == TargetExtension && !taken {
		r.SetState(StateRead, "nestbox", now, "the extension takes no replies; kept here")
		return r, nil, nil
	}
	full, others, err := m.makeRoom(tx, now)
	if err != nil {
		return nil, nil, err
	}
	if full && !nestbox && d.Kind == KindMessage {
		of := ""
		if others > 0 {
			of = fmt.Sprintf(" %d of them %s to another account.", others, plural(others, "belongs", "belong"))
		}
		return nil, &Refusal{Reason: ReasonCapacity, Message: fmt.Sprintf("The inbox is full (inbox.capacity, %d messages); "+
			"nothing was sent. Read messages are cleared first; unread ones wait to be read or deleted.%s",
			keyCapacity.Get(set), of)}, nil
	}
	return r, nil, nil
}

// rateKey is what a source's messages are counted under for the rate cap: a
// person's, under the extension that brought them in, via.
func rateKey(s Source, via string) string {
	switch s.Type {
	case SourceExtension:
		return extform.Address(s.ID)
	case SourcePerson:
		return extform.Address(via)
	}
	return s.ID
}

// answered marks the message that a reply answers read and answered. A session's
// reply to one nobody has takes it: its receiver does not get it any more.
func (m *Module) answered(tx *store.Tx, reply stored.Record, now time.Time) error {
	if reply.Kind != KindReply || reply.ReplyTo == "" {
		return nil
	}
	orig, err := stored.Get(tx, reply.ReplyTo)
	switch {
	case err != nil || orig.State != StateUnread && orig.State != StateRead:
		return nil // gone, or it ended without having been read
	case orig.State == StateRead:
	case parties.BySession(reply.Source):
		orig.Given(reply.Source.ID, now, "answered with "+reply.ID)
	default:
		orig.SetState(StateRead, reply.Source.Address, now, "answered with "+reply.ID)
	}
	orig.Answered = true
	if orig.Session == reply.Source.ID { // an answer settles it, however the turn ends
		if err := tables.SettleMessage(tx, orig.ID); err != nil {
			return err
		}
	}
	return m.saveStatus(tx, orig)
}

// makeRoom clears ended messages, those first whose retention began first, while
// the inbox is full; it reports whether it is still full, and how many of the
// messages that are left belong to another account than the one in use.
func (m *Module) makeRoom(tx *store.Tx, now time.Time) (full bool, others int, err error) {
	n, err := tables.Count(tx)
	if err != nil {
		return false, 0, err
	}
	capacity := keyCapacity.Get(m.c.Settings())
	if n < capacity {
		return false, 0, nil
	}
	gone, err := tables.DeleteEnded(tx, n-capacity+1, now, ended...)
	if err != nil {
		return false, 0, err
	}
	if gone > 0 {
		m.c.Log().Info("inbox.capacity", "ended messages were cleared to make room", "deleted", gone)
	}
	if n-gone < capacity {
		return false, 0, nil
	}
	accounts, err := tables.Accounts(tx)
	for organization, k := range accounts {
		if !m.c.Facts().OfAccountInUse(organization) {
			others += k
		}
	}
	return true, others, err
}

// openFull opens inbox_full.
func (m *Module) openFull() {
	m.c.Emit(codeFull, events.Occurrence{
		Fields: map[string]string{"capacity": fmt.Sprint(keyCapacity.Get(m.c.Settings()))}})
}

// closeFullIfRoom closes inbox_full once fewer messages than the capacity are
// unread; ended ones are cleared when room is needed.
func (m *Module) closeFullIfRoom() {
	var n int
	if err := m.c.Tx(func(tx *store.Tx) (err error) { n, err = tables.CountIn(tx, StateUnread); return }); err != nil {
		return
	}
	if n < keyCapacity.Get(m.c.Settings()) {
		m.c.Resolve(codeFull, "", "")
	}
}

// refuse records a refusal: the content goes to the module that keeps it,
// and message_rejected records the fact with the kept item's id.
func (m *Module) refuse(d Draft, r *Refusal, now time.Time) {
	sender := form.FromText(Message{Source: d.Source})
	target := strings.TrimSpace(d.To)
	_, scheme := manifest.TargetOf(target)
	if _, ext := extform.Named(target); target != "" && !ext && !scheme {
		_ = m.c.Tx(func(tx *store.Tx) error {
			w, err := parties.Look(m.c, tx)
			if err == nil {
				target = w.Whole(target)
			}
			return err
		})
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

func refuseOtherAccount(to string) *Refusal {
	return &Refusal{Reason: ReasonTargetUnknown, Message: fmt.Sprintf("Session %s belongs to another account than the one in use; "+
		"nothing was sent.", to)}
}
