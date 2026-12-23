package handover

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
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

// Runner hands one item to its extension's program. It runs in a worker.
type Runner func(ctx context.Context, t Task, environ []string) Outcome

// Programs is the Runner that starts the extensions' programs.
func Programs(lay layout.Layout, version string, clk clock.Clock) Runner {
	return func(ctx context.Context, t Task, environ []string) Outcome {
		host := extension.ThisHost(version)
		host.LookPath = extension.LookPathIn(environ)
		release, err := extension.TryLockExtension(lay, t.Extension)
		if err != nil {
			return Outcome{Later, "it is being updated"}
		}
		release()
		x, err := extension.Open(lay, host, t.Extension)
		switch {
		case err != nil:
			return Outcome{Later, "it is not installed"}
		case x.Problem != "":
			return Outcome{Later, x.Problem}
		case x.Manifest.Messages == nil:
			return Outcome{Refused, "the extension takes no messages any more"}
		}
		take, ok := extension.TakeFor(x.Manifest.Messages.Subscribe, t.Kind, t.Senders, t.Labels)
		if !ok {
			return Outcome{Refused, "the extension takes no such message any more"}
		}
		if missing := x.Missing(take, host); len(missing) > 0 {
			return Outcome{Later, missing[0]}
		}
		input, err := json.Marshal(t.Form)
		if err != nil {
			return Outcome{Fault, err.Error()}
		}
		res, err := extension.Run{Ext: x, Command: extension.Command{Run: take.Run}, Caller: extension.ByNestbox,
			Dir: lay.ExtensionData(t.Extension), Environ: environ, Stdin: bytes.NewReader(input), Item: t.Form.variables(),
			Apart: true, Timeout: take.Limit(), Clock: clk, LookPath: host.LookPath}.Do(ctx)
		return outcome(res, err, take.Limit())
	}
}

// outcome reads how a run ended.
func outcome(res extension.Result, err error, limit time.Duration) Outcome {
	why := reason(res.Reason())
	var over *extension.OutputError
	switch {
	case errors.As(err, &over): // it ended with 0; what it prints is not used
		return Outcome{End: Done}
	case err != nil:
		return Outcome{Later, err.Error()} // it did not start
	case res.TimedOut:
		return Outcome{Fault, fmt.Sprintf("it did not end within %s", limit)}
	case res.Stopped:
		return Outcome{Later, "it was stopped"}
	case res.Code == 0:
		return Outcome{End: Done}
	case res.Code == extension.ExitOffline:
		return Outcome{Later, orElse(why, "it cannot reach the outside")}
	case res.Code == extension.ExitLater:
		return Outcome{Later, orElse(why, "it asked to be tried again")}
	}
	return Outcome{Fault, orElse(why, "its program failed and gave no reason")}
}

// reasonMax is how much of what a program said is kept.
const reasonMax = 300

// reason is the first line of what a program said, cut.
func reason(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(s); len(r) > reasonMax {
		return string(r[:reasonMax]) + "..."
	}
	return s
}

func orElse(s, other string) string {
	if s == "" {
		return other
	}
	return s
}
