package handover

import (
	"context"
	"encoding/json"
	"time"

	"nestbox/internal/extform"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/outgoing"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
)

// Task is an item as it is handed over: Item to an extension of the contract, and Kind,
// Senders, Labels and Form to one of interface 1.
type Task struct {
	ID, Extension, Kind string
	// Senders are the names an entry's from can give the sender by, Labels
	// its labels.
	Senders, Labels []string
	Form            Form
	Item            outgoing.Item
}

// Form is what the program of an extension of interface 1 reads on standard input.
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

// variables are the main fields for a short script. One that cannot be a
// variable is left out.
func (f Form) variables() map[string]string {
	return outgoing.VariablesOf(map[string]string{"ID": f.ID, "KIND": f.Kind, "TEXT": f.Text, "FROM": f.From, "STATE": f.State})
}

// entry is what the extension runs for the item.
func (t Task) entry(m *manifest.Manifest) (run []string, limit time.Duration, refused string) {
	is := t.Item.Thing()
	if m.Interface < 2 {
		is = manifest.Thing{Kind: t.Kind, Senders: t.Senders, Labels: t.Labels}
	}
	if m.Messages != nil && is.Kind != "" {
		if take, ok := manifest.TakeFor(m.Messages.Subscribe, is); ok {
			return take.Run, take.Limit(), ""
		}
	}
	return nil, 0, messaging.NoLongerTaken
}

// input is what the program reads, for the interface number.
func (t Task) input(number int) ([]byte, error) {
	if number < 2 {
		return json.Marshal(t.Form)
	}
	return t.Item.Line()
}

func (t Task) variables(number int) map[string]string {
	if number < 2 {
		return t.Form.variables()
	}
	return t.Item.Variables()
}

// Runner hands one item to its extension's program. It runs in a worker.
type Runner func(ctx context.Context, t Task, environ []string) extform.Outcome

// Check says whether the extension can be run for an item now. It runs in a worker.
type Check func(t Task, environ []string) bool

// Hand hands something to an extension once, its program run with environ.
type Hand func(ctx context.Context, h extform.Handing, environ []string) extform.Outcome

func (t Task) handing() extform.Handing {
	return extform.Handing{Extension: t.Extension, Needs: manifest.MessagesCapability.Name, Entry: t.entry, Form: t.input, Item: t.variables}
}

// Programs is the Runner that starts the extensions' programs.
func Programs(hand Hand, log *logx.Logger) Runner {
	return func(ctx context.Context, t Task, environ []string) extform.Outcome {
		h := t.handing()
		h.Log = log
		return hand(ctx, h, environ)
	}
}

// Checks is the Check of the extensions' files.
func Checks(ready func(h extform.Handing, environ []string) bool) Check {
	return func(t Task, environ []string) bool { return ready(t.handing(), environ) }
}
