package events

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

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
	// WhenAuto brings what matches in by itself, in a turn of its own in an
	// idle session; WhenAsk has an idle session ask the user first. Both also
	// bring it in at the next turn, as WhenTurn does.
	WhenAuto = "auto"
	WhenAsk  = "ask"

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
			"label, code, at, when, every and do."),
		settings.Details("`direct` brings in the messages sent to the session itself, `messages` also those sent to its "+
			"folder, in full at your next turn there. A turn that a subagent's report or another session's message "+
			"starts brings nothing in. `events` tells a new session in one line which events are open. What is brought "+
			"in takes room in the session's context.\n\n"+
			"A table chooses more closely. `kind` (message, reply or event), `from` (a folder or a session), "+
			"`label` and `code` (of an event) narrow what counts. `when` is `turn` (your next turn, the default), "+
			"`start` (a new session), `auto` or `ask`. `do` is `deliver` (in full, the default) or `notice` (one line).\n\n"+
			"With `auto` an idle conversation of the folder gets the messages in a turn of its own once you have not "+
			"spoken there for `inbox.automatic_after`; with `ask` it asks you first whether to bring them in. `every` "+
			"(`15m`, `30m` or `1h`, counted from midnight) gathers them until then; without it they come at once. In a "+
			"folder at most one such turn runs at a time and 20 start in an hour. Replies and messages sent as "+
			"information only start nothing. With no conversation open, or past those limits, they come in at your next "+
			"turn. Each such turn or question spends one turn of usage. Where permission questions are skipped they work "+
			"from the service's next start, as `inbox.waiting_notice_after` describes.\n\n"+
			"`at`, a time of day or a list of them in this host's local time, holds a message until the next of them "+
			"after it arrives. It comes in at your next turn after that (with `when` `start`, in the next new session). "+
			"The time itself starts nothing. Where several items match a message, the latest of their times counts."),
		settings.Example(`'["messages"]'`, "Bring the messages for a folder and its sessions into them."),
		settings.Example(`'["messages", {from = "docs", at = "18:00"}]'`, "Bring a folder's messages in, those from docs only after 18:00."),
		settings.Example(`'[{kind = "event", code = "disk_low", when = "start"}]'`, "Give each new session the text of one event while it is open."),
		settings.Example(`'[{from = "extension:pigeon", when = "auto", every = "30m"}]'`, "Bring an extension's messages into an idle conversation by themselves, gathered every half hour."))
)

// ValidEvery says whether s is a value of a subscription's every.
func ValidEvery(s string) bool {
	_, ok := everies[s]
	return ok
}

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
	// At are times of day in minutes after midnight, in order: what matches
	// is held back until the next of them after it arrived.
	At   []int
	When string // WhenTurn, WhenStart, WhenAuto or WhenAsk
	// Every, with WhenAuto or WhenAsk, gathers what matches until the next
	// multiple of it counted from local midnight; zero: at once.
	Every time.Duration
	Do    string // DoDeliver or DoNotice
	// Item is the item as it was written.
	Item any
}

// fields of a subscription table, and the ones kept for later use.
var (
	tableFields = []string{"kind", "from", "label", "code", "at", "when", "every", "do"}
	// everies are the values of every, as written.
	everies        = map[string]time.Duration{"15m": 15 * time.Minute, "30m": 30 * time.Minute, "1h": time.Hour}
	reservedFields = []string{"to", "state"}
)

// ParseSubscriptions reads and checks a whole subscription list. A short word
// stands for a table; a field that is reserved for later is refused with its
// name, so a list that works now keeps its meaning later. The first error
// names the item.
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
	if s.At, err = timesOfDay(t); err != nil {
		return s, err
	}
	if v, ok := t["when"]; ok {
		if s.When, _ = v.(string); !slices.Contains([]string{WhenTurn, WhenStart, WhenAuto, WhenAsk}, s.When) {
			return s, errors.New("when is turn, start, auto or ask; for a time of day use at")
		}
	}
	if v, ok := t["every"]; ok {
		w, _ := v.(string)
		switch d, known := everies[w]; {
		case s.When != WhenAuto && s.When != WhenAsk:
			return s, errors.New("every goes with when auto or ask")
		case !known:
			return s, errors.New("every is 15m, 30m or 1h")
		default:
			s.Every = d
		}
	}
	if v, ok := t["do"]; ok {
		if s.Do, _ = v.(string); s.Do != DoDeliver && s.Do != DoNotice {
			return s, errors.New("do is deliver or notice")
		}
	}
	return s, nil
}

// timesOfDay reads the field at: "HH:MM" or a list of them.
func timesOfDay(t map[string]any) ([]int, error) {
	list, err := words(t, "at")
	if err != nil {
		return nil, err
	}
	if _, given := t["at"]; given && len(list) == 0 {
		return nil, errors.New("at names no time of day")
	}
	var out []int
	for _, w := range list {
		c, err := time.Parse("15:04", w)
		if err != nil {
			return nil, fmt.Errorf(`at %q is no time of day; write it as HH:MM, such as "09:00"`, w)
		}
		if c.Format("15:04") != w {
			return nil, fmt.Errorf("at %q is no time of day; write it as %q", w, c.Format("15:04"))
		}
		out = append(out, c.Hour()*60+c.Minute())
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// AtTurn reports whether the item brings what it matches in at the user's next
// turn: when turn, and auto and ask, which also do.
func (s Subscription) AtTurn() bool {
	return s.When == WhenTurn || s.When == WhenAuto || s.When == WhenAsk
}

// Moment is when an item with when auto or ask lets in what arrived at
// arrival: then, or with every the next multiple of it counted from local
// midnight.
func (s Subscription) Moment(arrival time.Time, zone *time.Location) time.Time {
	if s.Every <= 0 {
		return arrival
	}
	local := arrival.In(zone)
	midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, zone)
	for t := midnight; ; t = t.Add(s.Every) {
		if !t.Before(arrival) {
			return t
		}
	}
}

// HeldUntil is when a subscription list lets in what arrived at arrival: for
// each item that matches it and names times of day, the first of them that
// begins after the arrival, and of these the latest. Zero when no such item
// names one. Every text that brings something in goes by it.
func HeldUntil(subs []Subscription, matches func(Subscription) bool, arrival time.Time, zone *time.Location) time.Time {
	var until time.Time
	for _, s := range subs {
		if len(s.At) == 0 || !matches(s) {
			continue
		}
		if t := s.next(arrival, zone); t.After(until) {
			until = t
		}
	}
	return until
}

// next is the first of the item's times of day that begins after t.
func (s Subscription) next(t time.Time, zone *time.Location) time.Time {
	local := t.In(zone)
	for day := 0; ; day++ {
		for _, m := range s.At {
			c := time.Date(local.Year(), local.Month(), local.Day()+day, m/60, m%60, 0, 0, zone)
			// A time that the change to summer time skips may come out before
			// the change: as much later is after it.
			if early := (m - c.Hour()*60 - c.Minute() + 24*60) % (24 * 60); early < 12*60 {
				c = c.Add(time.Duration(early) * time.Minute)
			}
			if c.After(t) {
				return c
			}
		}
	}
}

// Meets reports whether one message or event can match both items, as far as
// the items alone tell: a sender written as its folder in one and as a session
// in the other counts as two.
func (s Subscription) Meets(o Subscription) bool {
	apart := func(a, b []string) bool {
		return len(a) > 0 && len(b) > 0 && !slices.ContainsFunc(a, func(v string) bool { return slices.Contains(b, v) })
	}
	if apart(s.From, o.From) || apart(s.Codes, o.Codes) {
		return false
	}
	return s.coversEvents() && o.coversEvents() ||
		s.covers(KindMessage) && o.covers(KindMessage) || s.covers(KindReply) && o.covers(KindReply)
}

// covers reports whether the subscription can match a message of the kind;
// one that names an event's code matches none.
func (s Subscription) covers(kind string) bool {
	return len(s.Codes) == 0 && (len(s.Kinds) == 0 || slices.Contains(s.Kinds, kind))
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
// subscriptions bring into a new session at now. Only a subscription that
// acts at a session's start counts; the inbox brings in what one that acts at
// a turn matches.
func EventsAtStart(subs []Subscription, open []Event, now time.Time, zone *time.Location) AtStart {
	var out AtStart
	for _, e := range open {
		if HeldUntil(subs, func(s Subscription) bool { return s.MatchesEvent(e) }, e.Started, zone).After(now) {
			continue
		}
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
