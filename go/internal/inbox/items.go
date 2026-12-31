package inbox

// Messages for extensions. What an extension takes, as its record keeps it
// from its manifest, waits here with the extension as target until the
// handover package gives it to the extension's program: a message a session
// sent to it, where the user lets the session's folder, a reply to a message
// of its own, and how a message of its own ended.

import (
	"errors"
	"slices"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/installed"
	"nestbox/internal/core/records"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/handover"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/outgoing"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/reading"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/store"
)

// asked is the draft as an extension looks at it, for itself or for a target.
func asked(tx *store.Tx, hosts []string, d *Draft, extension string) outgoing.Asked {
	who := d.Source
	if d.By != nil {
		who = *d.By
	}
	a := outgoing.Asked{Thing: manifest.Thing{Kind: d.Kind, Senders: parties.NamesOf(hosts, d.Source), Labels: d.Labels},
		Session: parties.BySession(who), Folder: who.Folder, User: d.By != nil && who.ID == ""}
	if d.Kind == KindReply {
		orig, err := stored.Get(tx, d.ReplyTo)
		a.Own = err == nil && outgoing.Writer(orig) == extension
	}
	return a
}

// tellEnded tells an extension of interface 1 that takes it what became of a message of its
// own: a session has it, or it expired. It is told once of a message, and a reply is an
// item of its own. One of the contract is told by the plan (outgoing.Tell).
func (m *Module) tellEnded(tx *store.Tx, r stored.Record) error {
	if r.Source.Type != SourceExtension || r.State != StateExpired && r.State != StateRead {
		return nil
	}
	s, ok := core.Extensions(m.c).Sending(r.Source.ID)
	if !ok || s.Interface > 1 || !manifest.Takes(s.Subscribe, manifest.TakesStatus) {
		return nil
	}
	linked, err := stored.Query(tx, "m.reply_to = ?", r.ID)
	if err != nil || slices.ContainsFunc(linked, func(l stored.Record) bool { return l.Kind == KindState || r.State == StateRead }) {
		return err
	}
	e, how := Ended{State: r.State, SourceMsgID: r.SourceMsgID, Reason: ownRead}, "was read"
	if r.State == StateExpired {
		e.Reason, how = ownExpired, "expired"
	}
	return m.about(tx, r, r.Source.ID, e, how)
}

// The words with which interface 1 says how a message of an extension's own ended.
const (
	ownRead    = "it was read, without a reply until now"
	ownExpired = "its validity passed"
)

// about writes an item that tells the extension of its message r.
func (m *Module) about(tx *store.Tx, r stored.Record, extension string, e Ended, how string) error {
	tx.AfterCommit(m.look)
	return stored.Insert(tx, outgoing.About(m.c.Now(), r, extension, e, how))
}

// saveEnding saves the status of a message whose state changed, and tells
// the extension that sent it when it ended.
func (m *Module) saveEnding(tx *store.Tx, r stored.Record) error {
	if err := m.saveStatus(tx, r); err != nil {
		return err
	}
	return m.tellEnded(tx, r)
}

// statusDone is what the program of an extension of interface 1 is told of a message of its
// own that a session has, in an item of the kind status.
const statusDone = "done"

// formerState puts a new state in the words of interface 1: of a message that the extension
// sent itself how it ended, in the kind status, and of one that it brought in the state.
// What these do not have is an item that it does not take.
func formerState(t *handover.Task, r stored.Record, orig *stored.Record) {
	e := r.Ended
	if e == nil {
		return
	}
	t.Form.State, t.Form.SourceMsgID = e.State, e.SourceMsgID
	switch own := e.Reason == ownRead || e.Reason == ownExpired || orig != nil && orig.Source.Type == SourceExtension; {
	case own && (e.State == StateRead || e.State == StateExpired):
		t.Kind, t.Form.Kind, t.Form.Reason = manifest.TakesStatus, manifest.TakesStatus, ownExpired
		if e.State == StateRead {
			t.Form.State, t.Form.Reason = statusDone, ownRead
		}
	case own || !slices.Contains(handedBack, e.State):
		t.Kind = ""
	}
}

// itemSide is the inbox as the handover package sees it.
type itemSide struct{ m *Module }

func (s itemSide) Look() { s.m.look() }

func itemsWhere(states ...string) (string, []any) {
	w, args := tables.InStates(states...)
	return w + " AND m.target_type IN (?, ?)", append(args, TargetExtension, TargetPerson)
}

// isItem says whether a message to t is handed to an extension.
func isItem(t Target) bool { return outgoing.Is(t) }

// AcknowledgedBy has take get what an extension says of an item.
func (s itemSide) AcknowledgedBy(take func(name, id string, said ack.Said) bool) {
	core.Extensions(s.m.c).AcknowledgedBy(take)
}

func (s itemSide) Task(tx *store.Tx, id string) (handover.Task, bool, error) {
	r, err := stored.Get(tx, id)
	if errors.Is(err, stored.ErrNoMessage) || err == nil && r.HasEnded() {
		return handover.Task{}, false, nil
	}
	if err != nil {
		return handover.Task{}, false, err
	}
	name, _ := reading.Receiver(r)
	var orig *stored.Record
	if o, err := stored.Get(tx, r.ReplyTo); err == nil {
		orig = &o
	} else if !errors.Is(err, stored.ErrNoMessage) {
		return handover.Task{}, false, err
	}
	hosts := records.Hosts(s.m.c, tx)
	_, titles := records.SessionNames(s.m.c, tx)
	t := handover.Task{ID: r.ID, Extension: name, Item: outgoing.Of(r, orig, name, hosts, titles)}
	t.Kind, t.Senders, t.Labels = t.Item.Kind, parties.NamesOf(hosts, r.Source), r.Labels
	t.Form = handover.Form{Schema: handover.FormSchema, ID: r.ID, Kind: t.Kind, At: r.CreatedAt.UTC(), Text: r.Body, ReplyTo: r.ReplyTo}
	if r.Kind == KindState {
		formerState(&t, r, orig)
	} else {
		t.Form.From, t.Form.To, t.Form.Title, t.Form.Labels = form.FromText(r.Message), form.ToText(r.Message), r.Title, r.Labels
		t.Form.ReplyTo, t.Form.SourceMsgID = t.Item.ReplyTo, t.Item.SourceMsgID
	}
	return t, true, nil
}

// held is the item as it is now; false when it is gone, or was handed over to somebody else
// since it was given to the extension.
func (s itemSide) held(tx *store.Tx, t handover.Task) (stored.Record, bool, error) {
	r, err := stored.Get(tx, t.ID)
	if errors.Is(err, stored.ErrNoMessage) {
		return r, false, nil
	}
	name, _ := reading.Receiver(r)
	return r, err == nil && name == t.Extension && (r.Kind == KindState || form.ToText(r.Message) == t.Item.To), err
}

// end ends the extension's item in state and says whether it did: not when it ended
// otherwise meanwhile. One whose validity passed while its program ran and took it is read
// all the same.
func (s itemSide) end(tx *store.Tx, t handover.Task, state, note string) (bool, error) {
	r, ok, err := s.held(tx, t)
	if !ok || r.HasEnded() && (r.State != StateExpired || state != StateRead) {
		return false, err
	}
	r.SetState(state, "nestbox", s.m.c.Now(), note)
	if err := s.m.saveStatus(tx, r); err != nil {
		return true, err
	}
	return true, outgoing.ByItself(tx, r, t.Extension)
}

func (s itemSide) HandedOver(tx *store.Tx, t handover.Task) error {
	_, err := s.end(tx, t, StateRead, "handed to "+extform.Address(t.Extension))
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
	r, ok, err := s.held(tx, t)
	if !ok || r.HasEnded() {
		return err
	}
	return s.m.takeOut(tx, r, reason)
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
		list, err := stored.Query(tx, w+" AND (m.target_address = ? OR m.target_type = ? AND m.target_via = ?)",
			append(args, extform.Address(name), TargetPerson, name)...)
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
func (m *Module) marked(r stored.Record) {
	defer m.look()
	name, ok := reading.Receiver(r)
	if !ok {
		return
	}
	if err := m.c.Tx(func(tx *store.Tx) error { return handover.Forget(tx, r.ID) }); err != nil {
		m.c.Log().WarnErr("inbox.handover", logx.Code(err, "db_write"), "the progress of a message could not be dropped", "id", r.ID)
	}
	m.settleFailure(name)
}

// extensionChanged tries at once what waits for the extension name, which was added,
// set, updated or removed, and takes back what it takes no more.
func (m *Module) extensionChanged(name string) {
	if err := m.c.Tx(func(tx *store.Tx) error { return m.hand.Again(tx, name) }); err != nil {
		m.c.Log().WarnErr("inbox.extension", logx.Code(err, "db_write"), "what waits for an extension that was changed could not be tried at once", "extension", name)
	}
	m.takeBack()
	m.settleFailures()
	m.dropGone(name)
	m.look()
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
		list, err := stored.Query(tx, w, args...)
		if err != nil {
			return err
		}
		x := core.Extensions(m.c)
		for _, r := range list {
			name, _ := reading.Receiver(r)
			s, known := x.Sending(name)
			why := messaging.NoLongerTaken
			switch {
			case x.Gone(name):
				if !slices.ContainsFunc(x.Versions(), func(v installed.Versions) bool { return v.Name == name }) {
					why = messaging.ExtensionRemoved
				}
			case r.Target.Type == TargetPerson && known && s.Inbox == nil:
			default:
				continue
			}
			if err := m.takeOut(tx, r, why); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.handover", logx.Code(err, "db_write"), "the messages of a removed extension could not be taken back")
	}
}

// takeOut ends an item that its extension does not get any more: a message or a reply
// failed with the reason, a code, and what nestbox itself had to tell the extension is
// deleted.
func (m *Module) takeOut(tx *store.Tx, r stored.Record, why string) error {
	if r.Kind == KindState {
		return tables.Remove(tx, r.ID)
	}
	r.SetState(StateFailed, "nestbox", m.c.Now(), why)
	if r.Target.Type == TargetPerson {
		r.Remote = &Remote{State: "failed", At: m.c.Now().UTC(), Note: messaging.FailedText(why)}
	}
	return m.saveStatus(tx, r)
}

// startHandover starts handing items over.
func (m *Module) startHandover(c core.Core) {
	if m.runner == nil {
		m.runner = handover.Programs(core.Extensions(c).Hand, c.Log())
	}
	m.hand = handover.New(c, itemSide{m}, m.runner, handover.Checks(core.Extensions(c).Ready))
	c.On(core.OnNotify(installed.NotifyChanged, core.Act, func(v any) {
		name, _ := v.(string)
		m.extensionChanged(name)
	}))
	c.On(core.OnFact(facts.FactEnviron, core.Act, func(ch facts.Change) {
		if ch.Old == nil {
			m.look() // the first environment to run a program in
		}
		m.hand.Check() // a program can be in this one
	}))
	m.takeBack()
	m.settleFailures()
	m.hand.Begin()
	m.talking = map[string]bool{}
	for _, v := range core.Extensions(c).Versions() {
		m.talking[v.Name] = !core.Extensions(c).Gone(v.Name)
	}
}

// noClaim is the refusal of a claim of an item for an extension.
func noClaim(r *stored.Record) *api.Error {
	return refusedErr("Message %s is for %s; nestbox hands it over, and no session claims it.", r.ID, r.Target.Address)
}
