package manifest

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// The kinds of what an extension takes from the inbox.
const (
	TakesMessage = "message" // a message a session sent to it
	TakesReply   = "reply"   // a reply to a message of its own
	TakesEvent   = "event"   // an event of nestbox
)

// ItemTimeout ends the run for one item or report when its entry gives no
// time.
//
//nestbox:fixed ext_item_timeout
const ItemTimeout = 2 * time.Minute

// Take is one entry of what an extension takes: nestbox runs Run once for
// each item it matches.
type Take struct {
	Kind string `json:"kind"`
	// From and Label narrow it, each a list of which any one matches; none:
	// every sender, every label.
	From  []string `json:"from,omitempty"`
	Label []string `json:"label,omitempty"`
	// Code are the events it takes and State which of their ends, open or
	// closed; for the kind state, State are the states it takes, none: all.
	Code    []string      `json:"code,omitempty"`
	State   []string      `json:"state,omitempty"`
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

// Thing is an item as the entries look at it.
type Thing struct {
	Kind string
	// Senders are the names that an entry's from can give its sender by.
	Senders, Labels []string
	State           string // the new state, of the kinds state and event
	Code            string // of the kind event
}

// Matches says whether the entry takes the item.
func (t Take) Matches(x Thing) bool {
	one := func(want, have []string) bool {
		return len(want) == 0 || slices.ContainsFunc(want, func(w string) bool { return slices.Contains(have, w) })
	}
	return t.Kind == x.Kind && one(t.From, x.Senders) && one(t.Label, x.Labels) && (x.State == "" || one(t.State, []string{x.State})) &&
		(x.Code == "" || one(t.Code, []string{x.Code}))
}

// TakeFor is the first of takes that matches an item.
func TakeFor(takes []Take, x Thing) (Take, bool) {
	for _, t := range takes {
		if t.Matches(x) {
			return t, true
		}
	}
	return Take{}, false
}

// Takes says whether takes has an entry of kind.
func Takes(takes []Take, kind string) bool {
	return slices.ContainsFunc(takes, func(t Take) bool { return t.Kind == kind })
}

// EventsOf are the event codes that takes has entries for, each once, in their order.
func EventsOf(takes []Take) []string {
	var out []string
	for _, t := range takes {
		for _, c := range t.Code {
			if t.Kind == TakesEvent && !slices.Contains(out, c) {
				out = append(out, c)
			}
		}
	}
	return out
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

// program reads what nestbox runs by itself for an entry of the manifest,
// its run and its timeout.
func (p *parser) program(f map[string]json.RawMessage, at string) (run []string, timeout time.Duration) {
	var c Command
	if x := p.run(&c, f["run"], at); x != "" {
		p.unknown("%s of %s", x, at)
	}
	return c.Run, p.timeout(f, at)
}

// timeout reads the timeout of an entry of the manifest; 0 when it has none.
func (p *parser) timeout(f map[string]json.RawMessage, at string) time.Duration {
	s := p.text(f["timeout"], "timeout of "+at)
	if s == "" {
		return 0
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		p.bad("the timeout of %s must be a duration, such as 30s or 5m", at)
	}
	return d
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
		if p := InDirs(name, slices.DeleteFunc(slices.Clone(dirs), func(d string) bool { return d == "" })); p != "" {
			return p, nil
		}
		return "", fmt.Errorf("%q is not in PATH", name)
	}
}
