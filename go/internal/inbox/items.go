package inbox

// Messages for extensions. What an extension takes, as its record keeps it
// from its manifest, waits here with the extension as target until the
// handover package gives it to the extension's program: a message a session
// sent to it, where the user lets the session's folder, a reply to a message
// of its own, and how a message of its own ended.

import (
	"context"
	"errors"
	"maps"
	"slices"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/installed"
	"nestbox/internal/core/reach"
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

// saveEnding saves the status of a message whose state changed, and tells
// the extension that sent it when it ended.
func (m *Module) saveEnding(tx *store.Tx, r stored.Record) error {
	if err := m.saveStatus(tx, r); err != nil {
		return err
	}
	tx.AfterCommit(m.look)
	return outgoing.Ended(tx, m.c.Now(), core.Extensions(m.c), r)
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
func (s itemSide) AcknowledgedBy(take func(name, id string, said ack.Said) (bool, error)) {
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
	_, titles := records.SessionNames(s.m.c, tx)
	return handover.Task{ID: r.ID, Extension: name, Item: outgoing.Of(r, orig, name, records.Hosts(s.m.c, tx), titles)}, true, nil
}

// held is the item as it is now; false when it is gone, or was handed over to somebody else
// since it was given to the extension.
func (s itemSide) held(tx *store.Tx, t handover.Task) (stored.Record, bool, error) {
	r, err := stored.Get(tx, t.ID)
	if errors.Is(err, stored.ErrNoMessage) {
		return r, false, nil
	}
	name, _ := reading.Receiver(r)
	return r, err == nil && name == t.Extension && (outgoing.Own(r.Kind) || form.ToText(r.Message) == t.Item.To), err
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

func (s itemSide) Declined(tx *store.Tx, t handover.Task, reason string) (waits bool, err error) {
	r, ok, err := s.held(tx, t)
	if !ok || r.HasEnded() {
		return false, err
	}
	// Its file has another entry than the user agreed to: that is not decided yet.
	if agreed, known := core.Extensions(s.m.c).Sending(t.Extension); known {
		if _, takes := manifest.TakeFor(agreed.Subscribe, t.Item.Thing(agreed.Interface)); takes {
			return true, nil
		}
	}
	return false, s.m.takeOut(tx, r, reason)
}

// Waits drops the opening of an event that ended while the extension was being given it.
func (s itemSide) Waits(tx *store.Tx, t handover.Task) error {
	if t.Item.Kind != manifest.TakesEvent {
		return nil
	}
	running := maps.Clone(s.m.hand.Running())
	delete(running, t.Extension)
	_, err := outgoing.DropEnded(context.Background(), tx, s.m.c.Events(), running)
	return err
}

// handOutEvents gives the extensions what opened and ended of nestbox's events since it was
// looked last. Where that fails it is tried again: nothing is marked then.
func (m *Module) handOutEvents() {
	m.events.Stop()
	m.events = nil
	var changed, known bool
	err := m.c.Tx(func(tx *store.Tx) (err error) {
		changed, known, err = outgoing.HandOut(context.Background(), tx, m.c.Now(), m.c.Events(), core.Extensions(m.c), m.hand.Running())
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.events", logx.Code(err, "db_write"), "the events could not be handed out to the extensions; it is tried again")
	}
	if err != nil || !known {
		m.events = m.c.At(m.c.Now().Add(reach.Retry), core.Act, "inbox.events", m.handOutEvents)
		return
	}
	if changed {
		m.look()
	}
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
			case r.Target.Type == TargetPerson && known && s.Inbox == nil && s.Interface <= manifest.Interface:
			default:
				continue
			}
			if err := m.takeOut(tx, r, why); err != nil {
				return err
			}
		}
		if err := outgoing.DropNotGiven(tx, x); err != nil {
			return err
		}
		// One was with its extension when a warden ended, and so counts as never given.
		_, err = outgoing.DropEnded(context.Background(), tx, m.c.Events(), m.hand.Running())
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("inbox.handover", logx.Code(err, "db_write"), "the messages of a removed extension could not be taken back")
	}
}

// takeOut ends an item that its extension does not get any more: a message or a reply
// failed with the reason, a code, and what nestbox itself had to tell the extension is
// deleted.
func (m *Module) takeOut(tx *store.Tx, r stored.Record, why string) error {
	if outgoing.Own(r.Kind) {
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
	c.On(core.OnNotify(core.NotifyEventsDue, core.Act, func(any) { m.handOutEvents() }))
	m.handOutEvents()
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
