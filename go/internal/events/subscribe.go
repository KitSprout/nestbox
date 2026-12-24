package events

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

// The values of a subscription's fields.
const (
	// KindMessage, KindReply and KindEvent are what a subscription's kind
	// names; a subscription with no kind covers all of them.
	KindMessage = "message"
	KindReply   = "reply"
	KindEvent   = "event"

	// WhenTurn brings what matches in at the start of the subscriber's next
	// turn, WhenStart at the start of a new session.
	WhenTurn  = "turn"
	WhenStart = "start"

	// DoDeliver gives the matched item itself, DoNotice one line about them.
	DoDeliver = "deliver"
	DoNotice  = "notice"
)

// The short words of a subscription list.
const (
	wordDirect   = "direct"
	wordMessages = "messages"
	wordEvents   = "events"
)

// The settings keys that hold subscriptions: the host default, the
// entry's and a folder's. The entry's and a folder's own value, when it is
// not written, is the host default.
var (
	KeyDefaults = settings.Items("defaults.subscribe", []any{}, decl.Host, settings.Confirm(decl.AtOnce),
		settings.Valid(checkItems), settings.DefaultText("[]"), settings.Words(wordDirect, wordMessages, wordEvents),
		settings.Doc("The host default of folder.subscribe: what is brought into sessions. Empty: nothing."),
		settings.Details("It counts for the entry and for every folder without a value of its own. `folder.subscribe` says "+
			"what a list may hold."),
		settings.Example(`'["messages"]'`, "Bring messages into the sessions of every folder."))
	KeyEntry = settings.Inherit("entry.subscribe", decl.Entry, KeyDefaults,
		settings.Doc("The entry's subscriptions, as folder.subscribe."),
		settings.Details("`folder.subscribe` says what a list may hold."),
		settings.Example(`'["messages", "events"]'`, "Bring the entry's messages into it, and tell a new session of open events."))
	KeyFolder = settings.Inherit("folder.subscribe", decl.Folder, KeyDefaults,
		settings.Doc("A folder's subscriptions: the words direct, messages and events, or tables with kind, from, "+
			"label, code, when and do."),
		settings.Details("`direct` brings in the messages sent to the session itself, `messages` also those sent to its "+
			"folder, in full at your next turn there. A turn that a subagent's report or another session's message "+
			"starts brings nothing in. `events` tells a new session in one line which events are open. What is brought "+
			"in takes room in the session's context.\n\n"+
			"A table chooses more closely. `kind` (message, reply or event), `from` (a folder or a session), "+
			"`label` and `code` (of an event) narrow what counts. `when` is `turn` (your next turn, the default) "+
			"or `start` (a new session). `do` is `deliver` (in full, the default) or `notice` (one line)."),
		settings.Example(`'["messages"]'`, "Bring the messages for a folder and its sessions into them."),
		settings.Example(`'[{kind = "event", code = "disk_low", when = "start"}]'`, "Give each new session the text of one event while it is open."))
)

func checkItems(items []any) error {
	_, err := ParseSubscriptions(items)
	return err
}

// Subscription is one item of a subscription list, read and checked.
type Subscription struct {
	// Kinds are the kinds the subscription covers; none: every kind.
	Kinds []string
	// From, Label and Codes narrow what matches; each is a list of which any
	// one matches, and an empty one does not narrow.
	From, Label, Codes []string
	When               string // WhenTurn or WhenStart
	Do                 string // DoDeliver or DoNotice
	// Item is the item as it was written.
	Item any
}

// fields of a subscription table, and the ones kept for later use.
var (
	tableFields    = []string{"kind", "from", "label", "code", "when", "do"}
	reservedFields = []string{"to", "state"}
	reservedWhens  = []string{"schedule", "now", "wake", "new_session"}
)

// ParseSubscriptions reads and checks a whole subscription list. A short word
// stands for a table; a field or value that is reserved for later is refused
// with its name, so a list that works now keeps its meaning later. The first
// error names the item.
func ParseSubscriptions(items []any) ([]Subscription, error) {
	out := make([]Subscription, 0, len(items))
	for i, item := range items {
		s, err := parseItem(item)
		if err != nil {
			return nil, fmt.Errorf("item %d: %w", i+1, err)
		}
		out = append(out, s)
	}
	return out, nil
}

func parseItem(item any) (Subscription, error) {
	switch x := item.(type) {
	case string:
		return parseWord(x)
	case map[string]any:
		return parseTable(x)
	}
	return Subscription{}, fmt.Errorf("must be a word or a table, not %T", item)
}

func parseWord(w string) (Subscription, error) {
	s := Subscription{When: WhenTurn, Do: DoDeliver, Item: w}
	switch w {
	case wordDirect:
		s.Kinds = []string{KindMessage, KindReply}
	case wordMessages:
		s.Kinds = []string{KindMessage, KindReply}
	case wordEvents:
		s.Kinds, s.When, s.Do = []string{KindEvent}, WhenStart, DoNotice
	default:
		return s, fmt.Errorf("%q is not one of direct, messages, events", w)
	}
	return s, nil
}

func parseTable(t map[string]any) (Subscription, error) {
	s := Subscription{When: WhenTurn, Do: DoDeliver, Item: t}
	for _, k := range slices.Sorted(maps.Keys(t)) {
		switch {
		case slices.Contains(reservedFields, k):
			return s, fmt.Errorf("the field %q is reserved and not supported", k)
		case !slices.Contains(tableFields, k):
			return s, fmt.Errorf("no field %q (the fields are %s)", k, strings.Join(tableFields, ", "))
		}
	}
	var err error
	if s.Kinds, err = words(t, "kind"); err != nil {
		return s, err
	}
	for _, k := range s.Kinds {
		if k != KindMessage && k != KindReply && k != KindEvent {
			return s, fmt.Errorf("kind %q is not message, reply or event", k)
		}
	}
	if s.From, err = words(t, "from"); err != nil {
		return s, err
	}
	if s.Label, err = words(t, "label"); err != nil {
		return s, err
	}
	if s.Codes, err = words(t, "code"); err != nil {
		return s, err
	}
	if v, ok := t["when"]; ok {
		w, ok := v.(string)
		_, table := v.(map[string]any)
		switch {
		case table:
			return s, fmt.Errorf("a table for when is reserved and not supported; use turn or start")
		case !ok:
			return s, fmt.Errorf("when must be text")
		case w == WhenTurn || w == WhenStart:
			s.When = w
		case slices.Contains(reservedWhens, w):
			return s, fmt.Errorf("when %q is reserved and not supported; use turn or start", w)
		default:
			return s, fmt.Errorf("when %q is not turn or start", w)
		}
	}
	if v, ok := t["do"]; ok {
		d, ok := v.(string)
		switch {
		case !ok:
			return s, fmt.Errorf("do must be text")
		case d == DoDeliver || d == DoNotice:
			s.Do = d
		default:
			return s, fmt.Errorf("do %q is not deliver or notice (other values are reserved and not supported)", d)
		}
	}
	return s, nil
}

// words reads a field that is one text or a list of texts.
func words(t map[string]any, field string) ([]string, error) {
	v, ok := t[field]
	if !ok {
		return nil, nil
	}
	switch x := v.(type) {
	case string:
		return []string{x}, nil
	case []string:
		return x, nil
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("%s must be text or a list of texts", field)
			}
			out = append(out, s)
		}
		return out, nil
	}
	return nil, fmt.Errorf("%s must be text or a list of texts", field)
}

// coversEvents reports whether the subscription can match an event: its kind
// admits events, and it names no sender and no label (an event has neither,
// and every field given has to match).
func (s Subscription) coversEvents() bool {
	if len(s.Kinds) > 0 && !slices.Contains(s.Kinds, KindEvent) {
		return false
	}
	return len(s.From) == 0 && len(s.Label) == 0
}

// MatchesEvent reports whether the subscription matches the event: an open
// action event, for every subscriber, of a code the subscription names or any
// code when it names none.
func (s Subscription) MatchesEvent(e Event) bool {
	if e.Kind != Action || e.State != Open || !s.coversEvents() {
		return false
	}
	return len(s.Codes) == 0 || slices.Contains(s.Codes, e.Code)
}

// AtStart is what a new session's subscriptions bring in from the open
// events: Full are the events to give in full (what happened and what to do),
// Notice those to tell in one line with their count and codes. An event that
// several subscriptions match comes once, in full if any of them asks for
// that.
type AtStart struct {
	Full, Notice []Event
}

// EventsAtStart picks, from the open events (oldest first), those the
// subscriptions bring into a new session. Only a subscription that acts
// at a session's start counts; the inbox brings in what one that acts at
// a turn matches.
func EventsAtStart(subs []Subscription, open []Event) AtStart {
	var out AtStart
	for _, e := range open {
		notice, full := false, false
		for _, s := range subs {
			if s.When != WhenStart || !s.MatchesEvent(e) {
				continue
			}
			if s.Do == DoDeliver {
				full = true
			} else {
				notice = true
			}
		}
		switch {
		case full:
			out.Full = append(out.Full, e)
		case notice:
			out.Notice = append(out.Notice, e)
		}
	}
	return out
}

// EffectiveSubscriptions is the folder's subscription list in effect: its own
// when it writes one, else the host default. The entry is named with
// EntryFolder. A list that does not parse is empty here and the error is
// returned beside it.
func EffectiveSubscriptions(set *settings.Set, folder, entry string) ([]any, []Subscription, error) {
	var items []any
	switch {
	case folder == entry:
		items = KeyEntry.Get(set)
	case !set.HasFolder(folder):
		items = KeyDefaults.Get(set) // a folder the file does not list has the host's default
	default:
		items = KeyFolder.For(set, folder)
	}
	subs, err := ParseSubscriptions(items)
	if err != nil {
		return items, nil, err
	}
	return items, subs, nil
}
