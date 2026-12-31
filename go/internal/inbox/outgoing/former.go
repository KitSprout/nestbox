package outgoing

import (
	"encoding/json"
	"slices"
	"time"

	"nestbox/internal/core/installed"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// What an extension of interface 1 is given, in its form and its words. All of it goes with
// that interface.

// Form is an item as the program of such an extension reads it on standard input.
type Form struct {
	Schema  int       `json:"schema"`
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`
	At      time.Time `json:"at"`
	Title   string    `json:"title,omitempty"`
	Text    string    `json:"text"`
	From    string    `json:"from,omitempty"`
	To      string    `json:"to,omitempty"`
	Labels  []string  `json:"labels,omitempty"`
	ReplyTo string    `json:"reply_to,omitempty"`
	State   string    `json:"state,omitempty"`
	Reason  string    `json:"reason,omitempty"`
	// SourceMsgID is the extension's own id of the message the item is about.
	SourceMsgID string `json:"source_msg_id,omitempty"`
}

// FormSchema is the version of Form.
const FormSchema = 1

func (f Form) line() ([]byte, error) { return json.Marshal(f) }

func (f Form) variables() map[string]string {
	return variablesOf(map[string]string{"ID": f.ID, "KIND": f.Kind, "TEXT": f.Text, "FROM": f.From, "STATE": f.State})
}

// The words for how a message of an extension's own ended.
const (
	stateDone  = "done" // a session has it
	ownRead    = "it was read, without a reply until now"
	ownExpired = "its validity passed"
)

// formerStates are the states that an inbox extension is told of for a message it brought in.
var formerStates = []string{manifest.StateRead, manifest.StateExpired, manifest.StateDeleted}

// former is the message r, whose item is it, in that form. A new state of a message that the
// extension sent itself is of the kind status, which tells how it ended, and one of a message
// that it brought in of the kind state; its kind is "" for a state that has no word here.
func former(r stored.Record, orig *stored.Record, it Item) Form {
	f := Form{Schema: FormSchema, ID: r.ID, Kind: it.Kind, At: r.CreatedAt.UTC(), Text: r.Body, ReplyTo: it.ReplyTo, SourceMsgID: it.SourceMsgID}
	if it.Kind != manifest.TakesState {
		f.From, f.To, f.Title, f.Labels = form.FromText(r.Message), form.ToText(r.Message), r.Title, r.Labels
		return f
	}
	e := r.Ended
	if e == nil {
		return f
	}
	f.State = e.State
	switch own := e.Reason == ownRead || e.Reason == ownExpired || orig != nil && orig.Source.Type == parties.SourceExtension; {
	case own && e.State == manifest.StateRead:
		f.Kind, f.State, f.Reason = manifest.TakesStatus, stateDone, ownRead
	case own && e.State == manifest.StateExpired:
		f.Kind, f.Reason = manifest.TakesStatus, ownExpired
	case own || !slices.Contains(formerStates, e.State):
		f.Kind = ""
	}
	return f
}

// Ended tells such an extension that takes it what became of a message of its own: a session
// has it, or it expired. It is told once of a message, and a reply is an item of its own.
func Ended(tx *store.Tx, now time.Time, x installed.Known, r stored.Record) error {
	if r.Source.Type != parties.SourceExtension || r.State != form.StateExpired && r.State != form.StateRead {
		return nil
	}
	s, ok := x.Sending(r.Source.ID)
	if !ok || s.Interface > 1 || !manifest.Takes(s.Subscribe, manifest.TakesStatus) {
		return nil
	}
	linked, err := stored.Query(tx, "m.reply_to = ?", r.ID)
	if err != nil || slices.ContainsFunc(linked, func(l stored.Record) bool { return l.Kind == manifest.TakesState || r.State == form.StateRead }) {
		return err
	}
	e, how := form.Ended{State: r.State, SourceMsgID: r.SourceMsgID, Reason: ownRead}, "was read"
	if r.State == form.StateExpired {
		e.Reason, how = ownExpired, "expired"
	}
	return stored.Insert(tx, about(now, r, r.Source.ID, e, how))
}

// HandBack tells such an inbox extension, where it takes that, of a state of a message that it
// brought in.
func HandBack(tx *store.Tx, now time.Time, x installed.Known, r stored.Record, state string) error {
	if r.Source.Type != parties.SourcePerson || r.Via == "" || !slices.Contains(formerStates, state) {
		return nil
	}
	s, ok := x.Sending(r.Via)
	if !ok || s.Interface > 1 || s.Inbox == nil || !manifest.Takes(s.Subscribe, manifest.TakesState) {
		return nil
	}
	return stored.Insert(tx, about(now, r, r.Via, form.Ended{State: state, SourceMsgID: r.SourceMsgID}, "is "+state))
}
