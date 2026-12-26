package extension

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

// The kinds of what an extension takes from the inbox.
const (
	TakesMessage = "message" // a message a session sent to it
	TakesReply   = "reply"   // a reply to a message of its own
	TakesStatus  = "status"  // how a message of its own ended
)

// ItemTimeout ends the run for one item or report when its entry gives no
// time.
const ItemTimeout = 2 * time.Minute

// Take is one entry of what an extension takes: nestbox runs Run once for
// each item it matches.
type Take struct {
	Kind string `json:"kind"`
	// From and Label narrow it, each a list of which any one matches; none:
	// every sender, every label.
	From    []string      `json:"from,omitempty"`
	Label   []string      `json:"label,omitempty"`
	Run     []string      `json:"run"`
	Timeout time.Duration `json:"timeout,omitempty"` // 0: ItemTimeout
}

// Limit is how long the run for one item may take.
func (t Take) Limit() time.Duration { return itemLimit(t.Timeout) }

// itemLimit is a run's time as its manifest gives it, or ItemTimeout.
func itemLimit(given time.Duration) time.Duration {
	if given > 0 {
		return given
	}
	return ItemTimeout
}

// Matches says whether the entry takes an item of kind from a sender with
// any of the names senders, with labels.
func (t Take) Matches(kind string, senders, labels []string) bool {
	one := func(want, have []string) bool {
		return len(want) == 0 || slices.ContainsFunc(want, func(w string) bool { return slices.Contains(have, w) })
	}
	return t.Kind == kind && one(t.From, senders) && one(t.Label, labels)
}

// TakeFor is the first of takes that matches an item.
func TakeFor(takes []Take, kind string, senders, labels []string) (Take, bool) {
	for _, t := range takes {
		if t.Matches(kind, senders, labels) {
			return t, true
		}
	}
	return Take{}, false
}

// Takes says whether takes has an entry of kind.
func Takes(takes []Take, kind string) bool {
	return slices.ContainsFunc(takes, func(t Take) bool { return t.Kind == kind })
}

// What says in a few words which messages takes has entries for, for a
// refusal: "messages from web", "messages labelled deploy".
func What(takes []Take) string {
	var out []string
	for _, t := range takes {
		if t.Kind != TakesMessage {
			continue
		}
		s := "messages"
		if len(t.From) > 0 {
			s += " from " + strings.Join(t.From, " or ")
		}
		if len(t.Label) > 0 {
			s += " labelled " + strings.Join(t.Label, " or ")
		}
		out = append(out, s)
	}
	return strings.Join(out, ", and ")
}

// take reads one entry of messages.subscribe.
func (p *parser) take(raw json.RawMessage, i int) Take {
	at := fmt.Sprintf("entry %d of messages.subscribe", i+1)
	n := len(p.problems)
	f, unknown := p.object(raw, at, "kind", "from", "label", "run", "timeout", "code", "state", "folders")
	if f == nil {
		return Take{}
	}
	for _, k := range unknown {
		p.bad("%s", notKnown(fmt.Sprintf("the field %q of %s", k, at)))
	}
	t := Take{Kind: p.text(f["kind"], "kind of "+at)}
	_, code := f["code"]
	_, state := f["state"]
	_, folders := f["folders"]
	switch {
	case t.Kind == "event" || code || state:
		p.bad("%s takes nestbox's events, which is reserved and not supported", at)
	case folders:
		p.bad("%s takes copies of the folders' messages, which is reserved and not supported", at)
	case !slices.Contains([]string{TakesMessage, TakesReply, TakesStatus, TakesState}, t.Kind) && len(p.problems) == n:
		p.bad("the kind of %s is message, reply, status or state, not %q", at, t.Kind)
	}
	t.From, t.Label = p.oneOrMore(f["from"], "from of "+at), p.oneOrMore(f["label"], "label of "+at)
	if (t.Kind == TakesStatus || t.Kind == TakesState) && len(t.From)+len(t.Label) > 0 {
		p.bad("%s: a change of a message's state has no sender and no label, so from and label do not go with the kind %s", at, t.Kind)
	}
	t.Run, t.Timeout = p.program(f, at)
	return t
}

// program reads what nestbox runs by itself for an entry of the manifest,
// its run and its timeout.
func (p *parser) program(f map[string]json.RawMessage, at string) (run []string, timeout time.Duration) {
	var c Command
	if x := p.run(&c, f["run"], at); x != "" {
		p.bad("%s", notKnown(x+" of "+at))
	}
	if s := p.text(f["timeout"], "timeout of "+at); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil || d <= 0 {
			p.bad("the timeout of %s must be a duration, such as 30s or 5m", at)
		}
		timeout = d
	}
	return c.Run, timeout
}

// oneOrMore reads a text or a list of texts.
func (p *parser) oneOrMore(raw json.RawMessage, where string) []string {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil && !isNull(raw) {
		if s == "" {
			p.bad("%s must not be empty", where)
			return nil
		}
		return []string{s}
	}
	return p.texts(raw, where)
}

// LookPathIn finds programs in the PATH of environ, as a program started with
// it would, and not in this process's own.
func LookPathIn(environ []string) func(string) (string, error) {
	var dirs []string
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			dirs = strings.Split(v, string(os.PathListSeparator))
		}
	}
	return func(name string) (string, error) {
		if p := inDirs(name, slices.DeleteFunc(slices.Clone(dirs), func(d string) bool { return d == "" })); p != "" {
			return p, nil
		}
		return "", fmt.Errorf("%q is not in PATH", name)
	}
}

// failure is what is kept of an item an extension could not take.
type failure struct {
	Reason string `json:"reason"`
}

// NoteFailure keeps why an item could not be handed to the extension name,
// which its state then shows; "" takes it back.
func NoteFailure(lay layout.Layout, name, reason string) error {
	if CheckName(name) != nil {
		return nil
	}
	path := lay.ExtensionFailure(name)
	if reason == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if _, err := os.Stat(lay.ExtensionRecord(name)); err != nil {
		return nil // removed meanwhile
	}
	b, _ := json.Marshal(failure{Reason: reason})
	return fsx.WriteFile(path, append(b, '\n'), layout.FileMode)
}

// Failing are the names of the extensions NoteFailure kept a reason for.
func Failing(lay layout.Layout) []string {
	entries, err := os.ReadDir(lay.Extensions())
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if CheckName(e.Name()) == nil && lastFailure(lay, e.Name()) != "" {
			out = append(out, e.Name())
		}
	}
	return out
}

// Gone says whether no extension of the name is installed, or one that has
// no messages; one whose record cannot be read is not gone.
func Gone(lay layout.Layout, name string) bool {
	if CheckName(name) != nil {
		return true
	}
	b, ok, err := fsx.ReadIfExists(lay.ExtensionRecord(name))
	if err != nil {
		return false
	}
	var r Record
	return !ok || json.Unmarshal(b, &r) == nil && r.Messages == nil
}

// lastFailure is what NoteFailure kept; "" when nothing is.
func lastFailure(lay layout.Layout, name string) string {
	b, ok, err := fsx.ReadIfExists(lay.ExtensionFailure(name))
	var f failure
	if !ok || err != nil || json.Unmarshal(b, &f) != nil {
		return ""
	}
	return f.Reason
}
