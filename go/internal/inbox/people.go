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

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/lists"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// RemoteHeld is the progress of a message to a person until its extension
// says more.
const RemoteHeld = "held"

// StateDeleted is the state handed back for a message from a person that was
// deleted.
const StateDeleted = "deleted"

// handedBack are the states an inbox extension is told of for a message it
// brought in.
var handedBack = []string{StateRead, StateExpired, StateDeleted}

// inboxNamed says whether name is an installed inbox extension.
func (m *Module) inboxNamed(name string) bool {
	s, ok := core.Extensions(m.c).Sending(name)
	return ok && s.Inbox != nil
}

// inboxes are the installed inbox extensions that carry messages to people.
func (m *Module) inboxes() []extension.InboxExtension { return extapi.Inboxes(core.Extensions(m.c)) }

// apiSide is the inbox as the api's package sees it.
type apiSide struct{ m *Module }

func (a apiSide) Folders(tx *store.Tx) ([]string, error) {
	w, err := parties.Look(a.m.c, tx)
	return w.Folders, err
}

func (a apiSide) Progress(tx *store.Tx, id, from string, rem Remote) (changed, handed bool, err error) {
	r, err := stored.Get(tx, id)
	if errors.Is(err, stored.ErrNoMessage) || err == nil && (r.Target.Type != TargetPerson || r.Via != from) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	changed = r.Remote == nil || r.Remote.State != rem.State
	r.Remote = &rem
	return changed, true, stored.StoreStatus(tx, r)
}

func (a apiSide) Nameable() (k items.Known, sessions []decl.ListChoice, err error) {
	err = a.m.c.Tx(func(tx *store.Tx) error {
		w, err := parties.Look(a.m.c, tx)
		k, sessions = named(a.m.c, w), sessionsFor(a.m.c, w, "")
		return err
	})
	return k, sessions, err
}

func (a apiSide) ListsSay(edits []extension.DeliveryEdit) []string {
	if len(edits) == 0 {
		return nil
	}
	set := a.m.c.Settings()
	var changed []change.ListChange
	for _, e := range edits {
		list, _ := lists.Of(e.Key, e.Folder)
		_, own := lists.Own(set, list)
		changed = append(changed, change.ListChange{Key: e.Key, Folder: list, Was: lists.KeyDefaults.Text(lists.Effective(set, list)), Now: e.Value, Leaves: !own})
	}
	f := a.m.listFacts(changed)
	var out []string
	for _, c := range changed {
		for _, s := range f.Saves(c, nil) {
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	return out
}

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
		Changes []extension.DeliveryEdit `json:"changes"`
	}{edits})
	if err == nil {
		_, err = m.c.Changes().Propose(change.Proposal{Kind: change.KindSettings, Content: content})
	}
	if err != nil {
		m.c.Log().WarnErr("inbox.lists", logx.Code(err, "write_failed"), "the items that name a removed extension could not be taken out of the delivery lists", "extension", name)
	}
}

// Targets are the types of the list of targets, the api package's.
type (
	TargetsArgs  = extapi.TargetsArgs
	TargetsReply = extapi.TargetsReply
)

// saveStatus writes a message's status; a message from a person whose state
// changed is handed back to the extension that brought it in.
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
		return m.handBack(tx, r, r.State)
	}
	return nil
}

// handBack writes an item of the kind state for the inbox extension that
// brought r in, when it takes such items.
func (m *Module) handBack(tx *store.Tx, r stored.Record, state string) error {
	if r.Source.Type != SourcePerson || r.Via == "" || !slices.Contains(handedBack, state) {
		return nil
	}
	s, ok := core.Extensions(m.c).Sending(r.Via)
	if !ok || s.Inbox == nil || !manifest.Takes(s.Subscribe, manifest.TakesState) {
		return nil
	}
	now := m.c.Now()
	it := stored.Record{Message: Message{Schema: schema, ID: "msg-" + logx.NewCID(now), Kind: KindState, Source: Source{Type: SourceNestbox},
		Target: Target{Type: TargetExtension, Address: extension.Address(r.Via)}, CreatedAt: now, ReplyTo: r.ID, Organization: r.Organization,
		Ended:     &Ended{State: state, SourceMsgID: r.SourceMsgID},
		Body:      fmt.Sprintf("The message from %s is %s: %s", form.FromText(r.Message), state, form.FirstWords(r.Body, firstWordsMax)),
		ExpiresAt: lastDay(nil, now)}}
	it.State, it.StateChangedAt, it.UnreadSince = StateUnread, now, now
	it.Step(Step{At: now, What: stepWritten, By: "nestbox", State: StateUnread})
	if err := stored.Insert(tx, it); err != nil {
		return err
	}
	tx.AfterCommit(func() {
		m.look()
	})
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

// person is a target that an extension registered, as a write finds it.
type person struct {
	target parties.Resolved
	via    extension.InboxExtension
}

// resolvePerson reads a target of the form <scheme>:<name>[@<extension>][/<folder>];
// what it finds of a scheme that no installed extension declares is a refusal. handled is
// false for any other target, an extension among them, which goes on as before.
func (m *Module) resolvePerson(tx *store.Tx, w parties.World, d *Draft) (p person, handled bool, why *Refusal) {
	if d.ReplyTo != "" && d.Kind == KindReply {
		// A reply goes back through the extension that brought the message in.
		if orig, err := stored.Get(tx, d.ReplyTo); err == nil && orig.Source.Type == SourcePerson {
			for _, x := range m.inboxes() {
				if x.Name == orig.Via {
					return person{target: parties.Resolved{Target: Target{Type: TargetPerson, Address: orig.Source.Address}}, via: x}, true, nil
				}
			}
			return person{}, true, &Refusal{Reason: ReasonExtensionRemoved, Message: fmt.Sprintf("Message %s came in through "+
				"extension %s, which was removed, so the reply cannot be carried back; nothing was sent.", orig.ID, orig.Via)}
		}
	}
	at, ok := manifest.TargetOf(d.To)
	if _, ext := extension.Named(strings.TrimSpace(d.To)); !ok || ext {
		return person{}, false, nil
	}
	if t, found := parties.Resolve(m.c, w, d.To); found && !t.OtherHost { // a session's id can have a colon, as pid:629
		return person{}, false, nil
	}
	x, address, reason, says := extapi.Find(tx, core.Extensions(m.c), at, d.To)
	if says != "" {
		return person{}, true, &Refusal{Reason: reason, Message: says}
	}
	return person{target: parties.Resolved{Target: Target{Type: TargetPerson, Address: address}}, via: x}, true, nil
}

// otherHostRefusal is the refusal of an x/y whose x is no host this host
// knows, while an inbox extension is installed: it may be meant for a person.
func (m *Module) otherHostRefusal(to string) *Refusal {
	if says := extapi.Elsewhere(m.inboxes(), strings.TrimSpace(to)); says != "" {
		return &Refusal{Reason: ReasonTargetUnknown, Message: says}
	}
	return nil
}

// mayWritePerson says why the draft's sender may not write to a person
// through the extension x; nil when it may.
func mayWritePerson(d *Draft, x extension.InboxExtension) *Refusal {
	if d.Kind == KindReply && d.ReplyTo != "" {
		return nil
	}
	if why := extapi.MayWrite(x, d.To, parties.BySession(d.Source), d.Source.Folder, namesOf(d.Source), d.Labels); why != "" {
		return &Refusal{Reason: ReasonNotAllowed, Message: why}
	}
	return nil
}

// personTitle is how a list names a person who wrote.
func personTitle(r Message) string {
	if r.Source.Type != SourcePerson {
		return ""
	}
	return extapi.Title(r.Person, r.Via)
}
