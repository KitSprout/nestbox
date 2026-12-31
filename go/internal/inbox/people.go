package inbox

// People elsewhere, reached through inbox extensions. An inbox extension
// registers the people it carries messages to; a session writes to
// person:<name> with the inbox's own tools; the message is handed to the
// extension as an item, and the extension says how far it has come. A message
// from a person comes in by nestbox api send --person, and each change of its
// state is handed back to the extension where it asks for that. Without an
// inbox extension installed none of this runs: every path starts from one.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/outgoing"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/program"
	"nestbox/internal/inbox/reading"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// RemoteHeld is the progress of a message to a person until its extension
// says more.
const RemoteHeld = "held"

// inboxNamed says whether name is an installed inbox extension.
func (m *Module) inboxNamed(name string) bool {
	s, ok := core.Extensions(m.c).Sending(name)
	return ok && s.Inbox != nil
}

// inboxes are the installed inbox extensions that carry messages to people.
func (m *Module) inboxes() []extform.InboxExtension { return extapi.Inboxes(core.Extensions(m.c)) }

// apiSide is the inbox as the api's package sees it.
type apiSide struct{ m *Module }

func (a apiSide) Folders(tx *store.Tx) ([]string, error) {
	w, err := parties.Look(a.m.c, tx)
	return w.Folders, err
}

func (a apiSide) Progress(tx *store.Tx, id, from string, rem Remote) (changed, handed bool, err error) {
	r, err := stored.Get(tx, id)
	if errors.Is(err, stored.ErrNoMessage) || err == nil && (r.Target.Type != TargetPerson || r.Target.Via != from) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	changed = r.Remote == nil || r.Remote.State != rem.State
	r.Remote = &rem
	return changed, true, stored.StoreStatus(tx, r)
}

func (a apiSide) Nameable() (items.Known, []decl.ListChoice, error) { return a.m.lists.Nameable() }

func (a apiSide) ListsSay(edits []extform.DeliveryEdit) []string { return a.m.lists.EditsSay(edits) }

// dropGone takes the items that name the extension out of the delivery lists once it is
// gone, or has no messages any more, whoever removed it. One that was never there is none
// of these: an item can name an extension before it is added.
func (m *Module) dropGone(name string) {
	gone, was := core.Extensions(m.c).Gone(name), m.talking[name]
	if m.talking[name] = !gone; !gone || !was {
		return
	}
	edits := extapi.Removed(m.c.Settings(), name)
	if len(edits) == 0 {
		return
	}
	content, err := json.Marshal(struct {
		Changes []extform.DeliveryEdit `json:"changes"`
	}{edits})
	if err == nil {
		_, err = m.c.Changes().Propose(change.Proposal{Kind: change.KindSettings, Content: content})
	}
	if err != nil {
		m.c.Log().WarnErr("inbox.lists", logx.Code(err, "write_failed"), "the items that name a removed extension could not be taken out of the delivery lists", "extension", name)
	}
}

// programSide is the inbox as the extensions' requests see it.
type programSide struct{ m *Module }

func (s programSide) draft(w program.Message) Draft {
	d := Draft{Kind: KindMessage, Source: w.Source, Person: w.Person, Group: w.Group, To: w.To, Title: w.Title, Body: w.Text, Labels: w.Labels, ReplyTo: w.ReplyTo,
		SourceMsgID: w.SourceMsgID, Handling: w.Handling, Request: w.Request, MayReach: w.May}
	if w.Source.Type == SourcePerson {
		d.Via = w.Extension
	}
	if w.ReplyTo != "" {
		d.Kind = KindReply
	}
	if w.ExpiresAt != nil {
		d.ExpiresAt = w.ExpiresAt.At.Time
	}
	return d
}

func written(r WriteReply) program.Written {
	return program.Written{ID: r.ID, Delivery: r.Delivery, Next: r.Next, Duplicate: r.Duplicate}
}

func (s programSide) Write(w program.Message) (program.Written, error) {
	r, err := s.m.write(s.draft(w), true)
	return written(r), err
}

func (s programSide) Refused(w program.Message, reason, says string) {
	s.m.refuse(s.draft(w), &Refusal{Reason: reason, Message: says}, s.m.c.Now())
}

func (s programSide) Room(extension string) time.Time {
	now, key := s.m.c.Now(), extform.Address(extension)
	l := keyRate.Get(s.m.c.Settings())
	if n := s.m.rateCount(key, now); !l.Off && n >= l.V {
		return s.m.sent[key][n-l.V].Add(rateWindow)
	}
	return time.Time{}
}

func (s programSide) Standing(tx *store.Tx, id string) (program.Written, error) {
	decided, _, err := s.m.decisions(tx)
	d, ok := decided[id]
	return written(answerOf(id, d, ok)), err
}

func (s programSide) Shown(tx *store.Tx) (func(stored.Record) (stored.Record, *extform.Next), error) {
	decided, v, err := s.m.decisions(tx)
	return func(r stored.Record) (stored.Record, *extform.Next) {
		d, ok := decided[r.ID]
		return v.Shown(r, d), reading.NextOf(d, ok)
	}, err
}

func (s programSide) Called(extension, session string) bool {
	_, open := s.m.c.Facts().Session(session)
	return open && slices.Contains(s.m.called[extension], session)
}

func (s programSide) Ends(tx *store.Tx, r stored.Record, extension string) error {
	if err := s.m.saveEnding(tx, r); err != nil {
		return err
	}
	return outgoing.ByItself(tx, r, extension)
}

func (s programSide) Anew(tx *store.Tx, r stored.Record, extension string) error {
	if err := s.m.saveStatus(tx, r); err != nil {
		return err
	}
	if err := outgoing.ByItself(tx, r, extension); err != nil {
		return err
	}
	return s.m.begunAnew(tx, r.ID, false)
}

func (s programSide) HandOver(tx *store.Tx, r stored.Record, to parties.Resolved, by, request string) (program.Written, error) {
	out, err := s.m.handOver(tx, r, to, by, request, false)
	return written(out), err
}

func (s programSide) Settled(was stored.Record) {
	if name, ok := reading.Receiver(was); ok {
		s.m.hand.Settled(name, was.ID)
	}
	s.m.marked(was)
	s.m.closeFullIfRoom()
}

// Targets are the types of the list of targets, the api package's.
type (
	TargetsArgs  = extapi.TargetsArgs
	TargetsReply = extapi.TargetsReply
)

// saveStatus writes a message's status; a message from a person whose state
// changed is handed back to the extension of interface 1 that brought it in.
func (m *Module) saveStatus(tx *store.Tx, r stored.Record) error {
	old := ""
	if r.Source.Type == SourcePerson {
		if err := tx.QueryRow(`SELECT state FROM inbox_history WHERE msg_id = ?`, r.ID).Scan(&old); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if err := stored.StoreStatus(tx, r); err != nil {
		return err
	}
	if r.Source.Type == SourcePerson && old != r.State {
		tx.AfterCommit(m.look)
		return outgoing.HandBack(tx, m.c.Now(), core.Extensions(m.c), r, r.State)
	}
	return nil
}

// dropPeople takes away the targets of the extensions that are no longer installed inbox
// extensions, or whose manifest has their scheme no more. Where that cannot be said now,
// they stay.
func (m *Module) dropPeople(tx *store.Tx) error {
	all, err := core.Extensions(m.c).Targets(tx)
	if err != nil {
		return err
	}
	for name, targets := range all {
		if m.inboxNamed(name) {
			continue
		}
		schemes, known := core.Extensions(m.c).Schemes(name)
		for _, t := range targets {
			if !known || slices.ContainsFunc(schemes, func(s manifest.Scheme) bool { return s.Scheme == t.Scheme }) {
				continue
			}
			if err := core.Extensions(m.c).SetTargets(tx, name, t.Scheme, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// resolvePerson reads a target of the form <scheme>:<name>[@<extension>][/<folder>];
// what it finds of a scheme that no installed extension declares is a refusal. handled is
// false for any other target, an extension among them, which goes on as before.
func (m *Module) resolvePerson(tx *store.Tx, w parties.World, d *Draft) (t parties.Resolved, handled bool, why *Refusal) {
	if d.ReplyTo != "" && d.Kind == KindReply {
		// A reply goes back through the extension that brought the message in.
		if orig, err := stored.Get(tx, d.ReplyTo); err == nil && orig.Source.Type == SourcePerson {
			for _, x := range m.inboxes() {
				if x.Name == orig.Via {
					return parties.Resolved{Target: Target{Type: TargetPerson, Address: orig.Source.Address, Via: x.Name}}, true, nil
				}
			}
			return parties.Resolved{}, true, &Refusal{Reason: ReasonExtensionRemoved, Message: fmt.Sprintf("Message %s came in through "+
				"extension %s, which was removed, so the reply cannot be carried back; nothing was sent.", orig.ID, orig.Via)}
		}
	}
	at, ok := manifest.TargetOf(d.To)
	if _, ext := extform.Named(strings.TrimSpace(d.To)); !ok || ext {
		return parties.Resolved{}, false, nil
	}
	if t, found := parties.Resolve(m.c, w, d.To); found && !t.OtherHost { // a session's id can have a colon, as pid:629
		return parties.Resolved{}, false, nil
	}
	x, address, reason, says := extapi.Find(tx, core.Extensions(m.c), at, d.To)
	if says != "" {
		return parties.Resolved{}, true, &Refusal{Reason: reason, Message: says}
	}
	return parties.Resolved{Target: Target{Type: TargetPerson, Address: address, Via: x.Name}}, true, nil
}

// otherHostRefusal is the refusal of an x/y whose x is no host this host
// knows, while an inbox extension is installed: it may be meant for a person.
func (m *Module) otherHostRefusal(to string) *Refusal {
	if says := extapi.Elsewhere(m.inboxes(), strings.TrimSpace(to)); says != "" {
		return &Refusal{Reason: ReasonTargetUnknown, Message: says}
	}
	return nil
}
