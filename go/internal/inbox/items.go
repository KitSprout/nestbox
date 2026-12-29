package inbox

// Messages for extensions. What an extension takes, as its record keeps it
// from its manifest, waits here with the extension as target until the
// handover package gives it to the extension's program: a message a session
// sent to it, where the user lets the session's folder, a reply to a message
// of its own, and how a message of its own ended.

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/installed"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/handover"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// outgoingExpiry is the life of a message for an extension that is not handed
// over.
//
//nestbox:fixed outgoing_expiry
const outgoingExpiry = 7 * 24 * time.Hour

// namesOf are the names a from can give a source by.
func namesOf(s Source) []string {
	return slices.DeleteFunc([]string{s.Folder, s.Address, s.ID}, func(n string) bool { return n == "" })
}

// forExtension checks a message for the extension name: whether it takes it.
// A reply to a message of its own is always let through, and kept as read
// where it takes none.
func forExtension(tx *store.Tx, d *Draft, name string, s extension.Sending) (taken bool, refusal *Refusal) {
	_, matches := manifest.TakeFor(s.Subscribe, d.Kind, namesOf(d.Source), d.Labels)
	if d.Kind == KindReply {
		if orig, err := get(tx, d.ReplyTo); err == nil && orig.Source.Type == SourceExtension && orig.Source.ID == name {
			return matches, nil
		}
	}
	no := func(format string, a ...any) (bool, *Refusal) {
		return false, &Refusal{Reason: ReasonNotAllowed, Message: fmt.Sprintf(format, a...)}
	}
	switch {
	case d.Kind != KindMessage || !manifest.Takes(s.Subscribe, KindMessage):
		return no("Extension %s takes no messages; a session can only reply to a message the extension sent.", name)
	case !bySession(d.Source) || !s.From.In(d.Source.Folder):
		return no("Sessions of %s may not send to extension %s; run 'nestbox extensions set %s' in a terminal to allow it.",
			orNone(d.Source.Folder), name, name)
	case !matches:
		return no("Extension %s takes only %s; nothing was sent.", name, manifest.What(s.Subscribe))
	}
	return true, nil
}

// lastDay is the end of validity of a message for an extension: its own, or
// outgoingExpiry when that is earlier.
func lastDay(own *time.Time, now time.Time) *time.Time {
	end := now.Add(outgoingExpiry).UTC()
	if own != nil && own.Before(end) {
		return own
	}
	return &end
}

// tellEnded tells an extension that takes it what became of a message of its own:
// a session has it, or it expired. It is told once of a message, and a reply is an
// item of its own.
func (m *Module) tellEnded(tx *store.Tx, r record) error {
	if r.Source.Type != SourceExtension || r.State != StateExpired && r.State != StateRead {
		return nil
	}
	s, ok := core.Extensions(m.c).Sending(r.Source.ID)
	if !ok || !manifest.Takes(s.Subscribe, manifest.TakesStatus) {
		return nil
	}
	linked, err := query(tx, "m.reply_to = ?", r.ID)
	if err != nil || slices.ContainsFunc(linked, func(l record) bool { return l.Kind == KindState || r.State == StateRead }) {
		return err
	}
	now := m.c.Now()
	e := Ended{State: r.State, SourceMsgID: r.SourceMsgID, Reason: "it was read, without a reply until now"}
	how := "was read"
	if r.State == StateExpired {
		e.Reason, how = "its validity passed", "expired"
	}
	it := record{Message: Message{Schema: schema, ID: "msg-" + logx.NewCID(now), Kind: KindState, Source: Source{Type: SourceNestbox},
		Target: Target{Type: TargetExtension, Address: r.Source.Address}, CreatedAt: now, ReplyTo: r.ID, Ended: &e, Organization: r.Organization,
		Body:      fmt.Sprintf("The message to %s %s: %s", form.ToText(r.Message), how, form.FirstWords(r.Body, firstWordsMax)),
		ExpiresAt: lastDay(nil, now)}}
	it.State, it.StateChangedAt, it.UnreadSince = StateUnread, now, now
	it.step(Step{At: now, What: stepWritten, By: "nestbox", State: StateUnread})
	if err := insert(tx, it); err != nil {
		return err
	}
	tx.AfterCommit(func() {
		m.armExpiry()
		m.hand.Look()
	})
	return nil
}

// saveEnding saves the status of a message whose state changed, and tells
// the extension that sent it when it ended.
func (m *Module) saveEnding(tx *store.Tx, r record) error {
	if err := m.saveStatus(tx, r); err != nil {
		return err
	}
	return m.tellEnded(tx, r)
}

// statusDone is what an extension's program is told of a message of its own that a
// session has, in an item of the kind status.
const statusDone = "done"

// itemSide is the inbox as the handover package sees it.
type itemSide struct{ m *Module }

func itemsWhere(states ...string) (string, []any) {
	w, args := tables.InStates(states...)
	return w + " AND m.target_type IN (?, ?)", append(args, TargetExtension, TargetPerson)
}

// isItem says whether a message to t is handed to an extension's program: one
// to the extension, or to a person it carries messages to.
func isItem(t Target) bool { return t.Type == TargetExtension || t.Type == TargetPerson }

// receiver is the extension a message is handed to; false for one that is
// handed to none.
func receiver(r record) (string, bool) {
	switch r.Target.Type {
	case TargetExtension:
		return extension.Named(r.Target.Address)
	case TargetPerson:
		return r.Via, r.Via != ""
	}
	return "", false
}

func (s itemSide) Items(tx *store.Tx) ([]handover.Item, error) {
	// One whose validity passed is not handed over, also before it is marked
	// expired: after a sleep of the host both fall due at once.
	w, args := itemsWhere(StateUnread)
	list, err := query(tx, w+" AND (m.expires_at IS NULL OR m.expires_at > ?)", append(args, tables.MS(s.m.c.Now()))...)
	out := make([]handover.Item, 0, len(list))
	for _, r := range list {
		if name, ok := receiver(r); ok {
			out = append(out, handover.Item{ID: r.ID, Extension: name})
		}
	}
	return out, err
}

func (itemSide) Task(tx *store.Tx, id string) (handover.Task, bool, error) {
	r, err := get(tx, id)
	if errors.Is(err, errNoMessage) || err == nil && r.ended() {
		return handover.Task{}, false, nil
	}
	if err != nil {
		return handover.Task{}, false, err
	}
	name, _ := receiver(r)
	t := handover.Task{ID: r.ID, Extension: name, Kind: r.Kind, Senders: namesOf(r.Source), Labels: r.Labels,
		Form: handover.Form{Schema: handover.FormSchema, ID: r.ID, Kind: r.Kind, At: r.CreatedAt.UTC(), Text: r.Body, ReplyTo: r.ReplyTo}}
	switch r.Kind {
	case KindState:
		if r.Ended != nil {
			t.Form.State, t.Form.Reason, t.Form.SourceMsgID = r.Ended.State, r.Ended.Reason, r.Ended.SourceMsgID
			if r.Ended.Reason != "" { // of a message of its own, which it knows by the words of its interface
				t.Kind, t.Form.Kind = manifest.TakesStatus, manifest.TakesStatus
				if r.Ended.State == StateRead {
					t.Form.State = statusDone
				}
			}
		}
	default:
		t.Form.From, t.Form.To, t.Form.Labels = form.FromText(r.Message), form.ToText(r.Message), r.Labels
		if orig, err := get(tx, r.ReplyTo); r.Kind == KindReply && err == nil {
			t.Form.SourceMsgID = orig.SourceMsgID
		}
	}
	return t, true, nil
}

// end ends the extension's item in state and says whether it did: not when
// it ended otherwise or was handed over to somebody else meanwhile. One whose
// validity passed while its program ran and took it is read all the same.
func (s itemSide) end(tx *store.Tx, t handover.Task, state, note string) (bool, error) {
	r, err := get(tx, t.ID)
	switch {
	case errors.Is(err, errNoMessage):
		return false, nil
	case err != nil:
		return false, err
	case func() bool { n, _ := receiver(r); return n != t.Extension }(),
		r.ended() && (r.State != StateExpired || state != StateRead):
		return false, nil
	}
	r.setState(state, "nestbox", s.m.c.Now(), note)
	return true, s.m.saveStatus(tx, r)
}

func (s itemSide) HandedOver(tx *store.Tx, t handover.Task) error {
	_, err := s.end(tx, t, StateRead, "handed to "+extension.Address(t.Extension))
	tx.AfterCommit(func() { s.m.failure(t.Extension, "") })
	return err
}

func (s itemSide) GivenUp(tx *store.Tx, t handover.Task, reason string) error {
	did, err := s.end(tx, t, StateFailed, reason)
	if did {
		tx.AfterCommit(func() { s.m.failure(t.Extension, reason) })
	}
	return err
}

func (s itemSide) Declined(tx *store.Tx, t handover.Task, reason string) error {
	_, err := s.end(tx, t, StateFailed, reason)
	return err
}

// Environ is the environment that services inherit.
func (s itemSide) Environ() ([]string, bool) { return s.m.c.Facts().Environ() }

// failure keeps, or with "" takes back, why the last item could not be handed
// to the extension, for its state.
func (m *Module) failure(name, reason string) {
	if err := core.Extensions(m.c).NoteFailure(name, reason); err != nil {
		m.c.Log().WarnErr("inbox.handover", logx.Code(err, "file_write"), "an extension's problem could not be recorded", "extension", name)
	}
}

// settleFailures takes back the problem of each extension without a failed
// item, which the sweep and a full inbox delete, and of one that takes no messages
// any more.
func (m *Module) settleFailures() {
	for _, name := range core.Extensions(m.c).Failing() {
		m.settleFailure(name)
	}
}

func (m *Module) settleFailure(name string) {
	if core.Extensions(m.c).Gone(name) {
		m.failure(name, "")
		return
	}
	failed := 0
	err := m.c.Tx(func(tx *store.Tx) error {
		w, args := itemsWhere(StateFailed)
		list, err := query(tx, w+" AND (m.target_address = ? OR m.target_type = ? AND m.via = ?)",
			append(args, extension.Address(name), TargetPerson, name)...)
		failed = len(list)
		return err
	})
	if err == nil && failed == 0 {
		m.failure(name, "")
	}
}

// marked follows a mark, a deletion or a hand-over of an item for an
// extension: one made unread again is handed over anew, and once no failed one is left the
// extension's problem is gone.
func (m *Module) marked(r record) {
	m.ask.Look()
	name, ok := receiver(r)
	if !ok {
		return
	}
	if err := m.c.Tx(func(tx *store.Tx) error { return handover.Forget(tx, r.ID) }); err != nil {
		m.c.Log().WarnErr("inbox.handover", logx.Code(err, "db_write"), "the progress of a message could not be dropped", "id", r.ID)
	}
	m.settleFailure(name)
	m.hand.Look()
}

// changedOp is told by a command that it changed an extension.
func (m *Module) changedOp(call *core.Call) {
	var a extension.ChangedArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	core.Extensions(m.c).Changed(a.Extension)
	call.Reply(struct{}{})
}

// extensionChanged tries at once what waits for the extension name, which was added,
// set, updated or removed, and takes back what it takes no more.
func (m *Module) extensionChanged(name string) {
	if err := m.c.Tx(func(tx *store.Tx) error { return m.hand.Again(tx, name) }); err != nil {
		m.c.Log().WarnErr("inbox.extension", logx.Code(err, "db_write"), "what waits for an extension that was changed could not be tried at once", "extension", name)
	}
	m.takeBack()
	m.settleFailures()
	m.hand.Look()
}

// takeBack ends the items for extensions that are no longer installed or have no
// messages any more: a message or a reply failed, so that who sent it sees why;
// what nestbox itself had to tell the extension is deleted.
func (m *Module) takeBack() {
	err := m.c.Tx(func(tx *store.Tx) error {
		if err := m.dropPeople(tx); err != nil {
			return err
		}
		w, args := itemsWhere(StateUnread)
		list, err := query(tx, w, args...)
		if err != nil {
			return err
		}
		for _, r := range list {
			name, _ := receiver(r)
			if !core.Extensions(m.c).Gone(name) && (r.Target.Type != TargetPerson || m.inboxNamed(name)) {
				continue
			}
			if r.Kind == KindState {
				if err := tables.Remove(tx, r.ID); err != nil {
					return err
				}
				continue
			}
			r.setState(StateFailed, "nestbox", m.c.Now(), noteExtensionRemoved)
			if r.Target.Type == TargetPerson {
				r.Remote = &Remote{State: "failed", At: m.c.Now().UTC(), Note: "the extension was removed"}
			}
			if err := m.saveStatus(tx, r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.handover", logx.Code(err, "db_write"), "the messages of a removed extension could not be taken back")
	}
}

// noteExtensionRemoved is why the items of a removed extension failed.
const noteExtensionRemoved = "the extension was removed"

// startHandover starts handing items over.
func (m *Module) startHandover(c core.Core) {
	if m.runner == nil {
		m.runner = handover.Programs(core.Extensions(c).Hand, c.Log())
	}
	m.hand = handover.New(c, itemSide{m}, m.runner)
	c.Handle(extension.OpChanged, m.changedOp)
	c.On(core.OnNotify(installed.NotifyChanged, core.Act, func(v any) {
		name, _ := v.(string)
		m.extensionChanged(name)
	}))
	c.On(core.OnFact(facts.FactEnviron, core.Act, func(ch facts.Change) {
		if ch.Old == nil {
			m.hand.Look() // the first environment to run a program in
		}
	}))
	m.takeBack()
	m.settleFailures()
	m.hand.Look()
}

// noClaim is the refusal of a claim of an item for an extension.
func noClaim(r *record) *api.Error {
	return refusedErr("Message %s is for %s; nestbox hands it over, and no session claims it.", r.ID, r.Target.Address)
}
