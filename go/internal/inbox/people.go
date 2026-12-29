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
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/inbox/form"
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
var handedBack = []string{StateRead, StateInProgress, StateDone, StateSkipped, StateExpired, StateDeleted}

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
	w, err := a.m.lookWorld(tx)
	return w.folders, err
}

func (a apiSide) Progress(tx *store.Tx, id, from string, rem Remote) (changed, handed bool, err error) {
	r, err := get(tx, id)
	if errors.Is(err, errNoMessage) || err == nil && (r.Target.Type != TargetPerson || r.Via != from) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	changed = r.Remote == nil || r.Remote.State != rem.State
	r.Remote = &rem
	return changed, true, storeStatus(tx, r)
}

// Targets are the types of the list of targets, the api package's.
type (
	TargetsArgs  = extapi.TargetsArgs
	TargetsReply = extapi.TargetsReply
)

// saveStatus writes a message's status; a message from a person whose state
// changed is handed back to the extension that brought it in.
func (m *Module) saveStatus(tx *store.Tx, r record) error {
	old := ""
	if r.Source.Type == SourcePerson {
		if err := tx.QueryRow(`SELECT state FROM inbox_history WHERE msg_id = ?`, r.ID).Scan(&old); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if err := storeStatus(tx, r); err != nil {
		return err
	}
	if r.Source.Type == SourcePerson && old != r.State {
		return m.handBack(tx, r, r.State)
	}
	return nil
}

// handBack writes an item of the kind state for the inbox extension that
// brought r in, when it takes such items.
func (m *Module) handBack(tx *store.Tx, r record, state string) error {
	if r.Source.Type != SourcePerson || r.Via == "" || !slices.Contains(handedBack, state) {
		return nil
	}
	s, ok := core.Extensions(m.c).Sending(r.Via)
	if !ok || s.Inbox == nil || !manifest.Takes(s.Subscribe, manifest.TakesState) {
		return nil
	}
	now := m.c.Now()
	it := record{Message: Message{Schema: schema, ID: "msg-" + logx.NewCID(now), Kind: KindState, Source: Source{Type: SourceNestbox},
		Target: Target{Type: TargetExtension, Address: extension.Address(r.Via)}, CreatedAt: now, ReplyTo: r.ID,
		Ended:     &Ended{State: state, SourceMsgID: r.SourceMsgID},
		Body:      fmt.Sprintf("The message from %s is %s: %s", form.FromText(r.Message), strings.ReplaceAll(state, "_", " "), form.FirstWords(r.Body, firstWordsMax)),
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

// dropPeople takes away the people of the extensions that are no longer
// installed inbox extensions.
func (m *Module) dropPeople(tx *store.Tx) error {
	all, err := core.Extensions(m.c).Targets(tx)
	if err != nil {
		return err
	}
	for name := range all {
		if !m.inboxNamed(name) {
			if err := core.Extensions(m.c).SetTargets(tx, name, manifest.KindPerson, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// person is a target that names a person, as a write finds it.
type person struct {
	target resolved
	via    extension.InboxExtension
}

// resolvePerson reads a target of the form person:<name>[/<folder>], and an
// x/y whose x is no host this host knows while an inbox extension is
// installed. handled is false for any other target, which goes on as before.
func (m *Module) resolvePerson(tx *store.Tx, w world, d *Draft) (p person, handled bool, why *Refusal) {
	name, folder, isPerson := manifest.PersonOf(d.To)
	if !isPerson {
		return person{}, false, nil
	}
	if d.ReplyTo != "" && d.Kind == KindReply {
		// A reply goes back through the extension that brought the message in.
		if orig, err := get(tx, d.ReplyTo); err == nil && orig.Source.Type == SourcePerson {
			for _, x := range m.inboxes() {
				if x.Name == orig.Via {
					return person{target: resolved{Target: Target{Type: TargetPerson, Address: orig.Source.Address}}, via: x}, true, nil
				}
			}
			return person{}, true, &Refusal{Reason: ReasonExtensionRemoved, Message: fmt.Sprintf("Message %s came in through "+
				"extension %s, which was removed, so the reply cannot be carried back; nothing was sent.", orig.ID, orig.Via)}
		}
	}
	x, reason, says := extapi.Find(tx, core.Extensions(m.c), name, d.To)
	if says != "" {
		return person{}, true, &Refusal{Reason: reason, Message: says}
	}
	return person{target: resolved{Target: Target{Type: TargetPerson, Address: manifest.PersonAddress(name, folder)}}, via: x}, true, nil
}

// otherHostRefusal is the refusal of an x/y whose x is no host this host
// knows, while an inbox extension is installed: it may be meant for a person.
func (m *Module) otherHostRefusal(to string) *Refusal {
	to = strings.TrimSpace(to)
	if strings.Count(to, "/") != 1 || len(m.inboxes()) == 0 {
		return nil
	}
	host, _, _ := strings.Cut(to, "/")
	return &Refusal{Reason: ReasonTargetUnknown, Message: fmt.Sprintf("This host knows no host %s; to write to a person "+
		"through an inbox extension, write person:%s. Nothing was sent.", host, to)}
}

// mayWritePerson says why the draft's sender may not write to a person
// through the extension x; nil when it may.
func mayWritePerson(d *Draft, x extension.InboxExtension) *Refusal {
	if d.Kind == KindReply && d.ReplyTo != "" {
		return nil
	}
	if why := extapi.MayWrite(x, d.Source.Type == SourceSession, d.Source.Folder, namesOf(d.Source), d.Labels); why != "" {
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
