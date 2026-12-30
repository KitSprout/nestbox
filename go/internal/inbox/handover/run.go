package handover

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"nestbox/internal/extform"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
)

// Task is an item as it is handed over.
type Task struct {
	ID, Extension, Kind string
	// Senders are the names an entry's from can give the sender by, Labels
	// its labels.
	Senders, Labels []string
	Form            Form
}

// Form is what the program reads on standard input.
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

// variableMax is the longest text given in a variable as well: a system
// starts no program with a much longer one. Standard input has it whole.
const variableMax = 100 << 10

// variables are the main fields for a short script. One that cannot be a
// variable is left out.
func (f Form) variables() map[string]string {
	out := map[string]string{}
	for name, v := range map[string]string{"ID": f.ID, "KIND": f.Kind, "TEXT": f.Text, "FROM": f.From, "STATE": f.State} {
		if v != "" && len(v) <= variableMax && !strings.ContainsRune(v, 0) {
			out[name] = v
		}
	}
	return out
}

// entry is what the extension runs for the item.
func (t Task) entry(m *manifest.Manifest) (run []string, limit time.Duration, refused string) {
	if m.Messages == nil {
		return nil, 0, "the extension takes no messages any more"
	}
	take, ok := manifest.TakeFor(m.Messages.Subscribe, t.Kind, t.Senders, t.Labels)
	if !ok {
		return nil, 0, "the extension takes no such message any more"
	}
	return take.Run, take.Limit(), ""
}

// Runner hands one item to its extension's program. It runs in a worker.
type Runner func(ctx context.Context, t Task, environ []string) extform.Outcome

// Check says whether the extension can be run for an item now. It runs in a worker.
type Check func(t Task, environ []string) bool

// Hand hands something to an extension once, its program run with environ.
type Hand func(ctx context.Context, h extform.Handing, environ []string) extform.Outcome

func (t Task) handing() extform.Handing {
	return extform.Handing{Extension: t.Extension, Needs: manifest.MessagesCapability.Name, Entry: t.entry, Item: t.Form.variables()}
}

// Programs is the Runner that starts the extensions' programs.
func Programs(hand Hand, log *logx.Logger) Runner {
	return func(ctx context.Context, t Task, environ []string) extform.Outcome {
		input, err := json.Marshal(t.Form)
		if err != nil {
			return extform.Outcome{End: extform.Fault, Reason: err.Error()}
		}
		h := t.handing()
		h.Input, h.Log = input, log
		return hand(ctx, h, environ)
	}
}

// Checks is the Check of the extensions' files.
func Checks(ready func(h extform.Handing, environ []string) bool) Check {
	return func(t Task, environ []string) bool { return ready(t.handing(), environ) }
}
