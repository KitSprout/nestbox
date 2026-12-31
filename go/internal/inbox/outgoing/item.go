// Package outgoing is what an extension is given of the inbox by the contract: an item,
// made of a message as it is kept, and the items that tell it how its own messages stand.
// How an item is carried to the extension, and what follows from its word on it, is not
// known here (package handover).
package outgoing

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"time"

	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/store"
)

// Expiry is the life of a message for an extension that is not handed over.
//
//nestbox:fixed outgoing_expiry
const Expiry = 7 * 24 * time.Hour

// LastDay is the end of validity of a message for an extension: its own, or Expiry when
// that is earlier.
func LastDay(own *time.Time, now time.Time) *time.Time {
	end := now.Add(Expiry).UTC()
	if own != nil && own.Before(end) {
		return own
	}
	return &end
}

// Item is one item, whatever carries it. Its id is the message's, the same each time.
type Item struct {
	ID string
	envelope.Item
	// Senders are the names that an entry's from can give its sender by.
	Senders []string
	// Former is the item for an extension of interface 1.
	Former Form
}

// Is says whether the message t is for is handed to an extension: the extension itself, or
// a target that it registered.
func Is(t form.Target) bool {
	return t.Type == parties.TargetExtension || t.Type == parties.TargetPerson
}

// Writer is the extension that sent the message or brought it in; "" for none.
func Writer(r stored.Record) string {
	switch r.Source.Type {
	case parties.SourceExtension:
		return r.Source.ID
	case parties.SourcePerson:
		return r.Via
	}
	return ""
}

// KindOf is the kind of the item that the message is for the extension: an answer to
// somebody else's message, which was handed over to it, is a message. orig is the message
// that it answers, nil where that is gone.
func KindOf(r stored.Record, orig *stored.Record, extension string) string {
	if r.Kind != manifest.TakesReply {
		return r.Kind
	}
	if orig != nil && Writer(*orig) == extension ||
		orig == nil && !slices.ContainsFunc(r.Steps, func(s form.Step) bool { return s.What == form.StepReassigned }) {
		return r.Kind
	}
	return manifest.TakesMessage
}

// Of is the message r as an item for the extension. titles are the titles of the sessions
// by their ids. A message for a target says neither from which session nor from which
// folder it comes, and a new state names nobody.
func Of(r stored.Record, orig *stored.Record, extension string, hosts []string, titles map[string]string) Item {
	it := of(r, orig, extension, hosts, titles)
	it.Former = former(r, orig, it)
	return it
}

func of(r stored.Record, orig *stored.Record, extension string, hosts []string, titles map[string]string) Item {
	it := Item{ID: r.ID}
	it.Item = envelope.Item{Kind: KindOf(r, orig, extension), CreatedAt: envelope.Time{Time: r.CreatedAt.UTC()}}
	if it.Kind == manifest.TakesState {
		it.ReplyTo = r.ReplyTo
		if e := r.Ended; e != nil {
			it.State, it.SourceMsgID = e.State, e.SourceMsgID
			if e.State == manifest.StateUnclaimed {
				it.Reason = e.Reason
			}
		}
		return it
	}
	if it.Kind == manifest.TakesEvent {
		it.Text, it.Event = r.Body, eventOf(r)
		return it
	}
	it.Senders = parties.NamesOf(hosts, r.Source)
	it.Text, it.To, it.Labels = r.Body, form.ToText(r.Message), r.Labels
	if r.Title != "" {
		it.Title = form.OneLine(r.Title)
	}
	if r.Target.Type != parties.TargetPerson {
		it.From, it.FromTitle = from(r, hosts), form.OneLine(titles[r.Source.ID])
		if r.Source.Type == parties.SourcePerson {
			it.FromTitle = form.PersonTitle(r.Message)
		}
	}
	if e := r.ExpiresAt; e != nil && e.Before(r.CreatedAt.Add(Expiry)) { // else it is nestbox's own
		it.ExpiresAt = &envelope.Time{Time: e.UTC()}
	}
	if it.Kind == manifest.TakesReply {
		if it.ReplyTo = r.ReplyTo; orig != nil {
			it.SourceMsgID = orig.SourceMsgID
		}
	}
	return it
}

// from is the address of who wrote it: a session without one is its folder.
func from(r stored.Record, hosts []string) string {
	if r.Source.Address == "" && parties.BySession(r.Source) && r.Source.Folder != "" && len(hosts) > 0 {
		return hosts[0] + "/" + r.Source.Folder
	}
	return r.Source.Address
}

// Thing is the item as the entries of messages.subscribe look at it, for the interface that
// the manifest is written for.
func (it Item) Thing(number int) manifest.Thing {
	x := manifest.Thing{Kind: it.Kind, Senders: it.Senders, Labels: it.Labels, State: it.State}
	if e := it.Event; e != nil {
		x.Code, x.State = e.Code, e.State
	}
	if number < 2 {
		x.Kind, x.State, x.Code = it.Former.Kind, "", ""
	}
	return x
}

// ThingOf is the message r as the entries of the extension's messages.subscribe look at it,
// by the form of the contract.
func ThingOf(tx *store.Tx, r stored.Record, extension string, hosts []string) (manifest.Thing, error) {
	orig, err := Answered(tx, r)
	if err != nil {
		return manifest.Thing{}, err
	}
	return of(r, orig, extension, hosts, nil).Thing(manifest.Interface), nil
}

// Answered is the message that r answers; nil where it answers none, or that is gone.
func Answered(tx *store.Tx, r stored.Record) (*stored.Record, error) {
	if r.ReplyTo == "" {
		return nil, nil
	}
	o, err := stored.Get(tx, r.ReplyTo)
	if errors.Is(err, stored.ErrNoMessage) {
		return nil, nil
	}
	return &o, err
}

// Envelope is the item in the form of the contract.
func (it Item) Envelope() envelope.Envelope {
	return envelope.Envelope{Type: envelope.TypeItem.Name, ID: it.ID, Body: &it.Item}
}

// Input is what a program reads on standard input for the item.
func (it Item) Input(number int) ([]byte, error) {
	if number < 2 {
		return it.Former.line()
	}
	var out bytes.Buffer
	err := envelope.Write(&out, it.Envelope())
	return out.Bytes(), err
}

// Variables are the main fields for a short script, by their names after NESTBOX_EXT_ITEM_.
// One that cannot be a variable is left out.
func (it Item) Variables(number int) map[string]string {
	if number < 2 {
		return it.Former.variables()
	}
	fields := map[string]string{"ID": it.ID, "KIND": it.Kind, "TEXT": it.Text, "FROM": it.From, "STATE": it.State}
	if e := it.Event; e != nil {
		fields["CODE"], fields["STATE"], fields["FOLDER"] = e.Code, e.State, e.Folder
	}
	return variablesOf(fields)
}

// variableMax is the longest text given in a variable as well: a system
// starts no program with a much longer one. Standard input has it whole.
const variableMax = 100 << 10

// variablesOf are those of the fields that a variable can hold.
func variablesOf(fields map[string]string) map[string]string {
	out := map[string]string{}
	for name, v := range fields {
		if v != "" && len(v) <= variableMax && !strings.ContainsRune(v, 0) {
			out[name] = v
		}
	}
	return out
}
