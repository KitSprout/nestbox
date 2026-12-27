package status

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/events"
)

// EventItem is one event as status, `nestbox events` and the events tool
// give it. An event of a code this version does not know is given as stored.
type EventItem struct {
	ID     EventID `json:"id"`
	Code   string  `json:"code"`
	Kind   string  `json:"kind"` // action, record or unknown
	Known  bool    `json:"known"`
	Host   string  `json:"host"`
	Folder string  `json:"folder"`
	What   string  `json:"what"`
	ToDo   string  `json:"todo"`
	// Brief is the event's state in a few words; Text its two sentences as
	// one line.
	Brief    string     `json:"brief"`
	Text     string     `json:"text"`
	State    string     `json:"state"` // open, resolved or acknowledged; empty for a record
	Started  time.Time  `json:"started_at"`
	Updated  time.Time  `json:"updated_at"`
	Ended    *time.Time `json:"ended_at"`
	MarkedBy string     `json:"marked_by"`
	// MarkedByAddress is the address of the session that marked the event
	// handled, when a session did and its address is known.
	MarkedByAddress string `json:"marked_by_address,omitempty"`
}

// withAddresses adds the address of each session that marked an event
// handled ("session <id> in <folder>").
func withAddresses(items []EventItem, addresses map[string]string) {
	for i, e := range items {
		id := markedSession(e.MarkedBy)
		if id == "" {
			continue
		}
		items[i].MarkedByAddress = addresses[id]
	}
}

// markedSession is the id of the session that marked an event handled
// ("session <id> in <folder>"); "" when none did.
func markedSession(by string) string {
	rest, ok := strings.CutPrefix(by, "session ")
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, " in ")
	return id
}

func itemOf(e events.Event) EventItem {
	it := EventItem{ID: EventID(e.ID), Code: e.Code, Kind: "unknown", Known: e.Known, Host: e.Host, Folder: e.Folder,
		What: e.What, ToDo: e.ToDo, Brief: e.Brief, State: string(e.State), Started: e.Started.UTC(),
		Updated: e.Updated.UTC(), MarkedBy: e.MarkedBy}
	if e.Kind != 0 {
		it.Kind = e.Kind.String()
	}
	if !e.Ended.IsZero() {
		t := e.Ended.UTC()
		it.Ended = &t
	}
	it.Text = EventText(it)
	return it
}

// itemsNewestFirst turns the events, as the store lists them (oldest first),
// into items, newest first: the one order of every view that lists events.
func itemsNewestFirst(evs []events.Event) []EventItem {
	items := make([]EventItem, 0, len(evs))
	for i := len(evs) - 1; i >= 0; i-- {
		items = append(items, itemOf(evs[i]))
	}
	return items
}

// eventsForm is the public answer of nestbox events; an event needs the user while
// its state is open.
type eventsForm struct {
	Rows []eventForm `json:"rows" doc:"the events, newest first"`
}

type eventForm struct {
	ID       EventID    `json:"id" doc:"the event, as nestbox events ack takes it"`
	Code     string     `json:"code" doc:"what happened; docs/events.md lists the codes"`
	Folder   string     `json:"folder" doc:"the folder it is about; null for the host" is:"text or null"`
	What     string     `json:"what" doc:"what happened, as a sentence"`
	ToDo     string     `json:"todo" doc:"what to do, as a sentence; null when nothing" is:"text or null"`
	State    string     `json:"state" doc:"open while it needs you, closed, acknowledged, record for what only tells what happened, or unknown"`
	Created  time.Time  `json:"created_at" doc:"when it began"`
	Closed   *time.Time `json:"closed_at" doc:"when it was closed"`
	MarkedBy string     `json:"marked_by" doc:"who acknowledged it: a session by its address, or its id where none is known, or terminal" is:"text or null"`
	Kind     string     `json:"kind" doc:"action (it needs you) or record; unknown when a code this version does not have was kept without it"`
	Brief    string     `json:"brief" doc:"the event in a few words; null for a record" is:"text or null"`
	Updated  time.Time  `json:"updated_at" doc:"when it last changed"`
}

// eventsVerbose are its fields that come only with --verbose.
var eventsVerbose = []string{"rows.kind", "rows.brief", "rows.updated_at"}

// statusEvent is an open event in the public answer of the status, which holds no
// other: what is the same for each of them is left out.
type statusEvent struct {
	ID      EventID   `json:"id" doc:"the event, as nestbox events ack takes it"`
	Code    string    `json:"code" doc:"what happened; docs/events.md lists the codes"`
	Folder  string    `json:"folder" doc:"the folder it is about; null for the host" is:"text or null"`
	Brief   string    `json:"brief" doc:"the event in a few words" is:"text or null"`
	What    string    `json:"what" doc:"what happened, as a sentence"`
	ToDo    string    `json:"todo" doc:"what to do, as a sentence; null when nothing" is:"text or null"`
	Created time.Time `json:"created_at" doc:"when it began"`
	Updated time.Time `json:"updated_at" doc:"when it last changed"`
}

// answerEvents makes of a reply what the JSON of nestbox events gives.
func answerEvents(reply json.RawMessage, _ bool) (any, error) {
	var r EventsReply
	err := json.Unmarshal(reply, &r)
	forAnswer(r.Events)
	out := eventsForm{Rows: make([]eventForm, len(r.Events))}
	for i, e := range r.Events {
		out.Rows[i] = eventForm{e.ID, e.Code, e.Folder, e.What, e.ToDo, e.State, e.Started, e.Ended, e.MarkedBy, e.Kind, e.Brief, e.Updated}
	}
	return out, err
}

// belowEvents says under the table of the events what happened and what to do,
// whole: a paragraph for each code. Events of one code that say the same share
// it; where they do not, each paragraph has in front the ids it is for.
func belowEvents(rows []map[string]json.RawMessage) []string {
	text := func(r map[string]json.RawMessage, name string) (s string) {
		_ = json.Unmarshal(r[name], &s)
		return s
	}
	type paragraph struct {
		code, sentence string
		ids            []string
	}
	var all []*paragraph
	of := map[string]int{} // how many paragraphs a code has
	for _, r := range rows {
		c, s := text(r, "code"), events.Compose(text(r, "what"), text(r, "todo"))
		at := slices.IndexFunc(all, func(p *paragraph) bool { return p.code == c && p.sentence == s })
		if at < 0 {
			at = len(all)
			all = append(all, &paragraph{code: c, sentence: s})
			of[c]++
		}
		all[at].ids = append(all[at].ids, text(r, "id"))
	}
	out := make([]string, len(all))
	for i, p := range all {
		out[i] = p.code + ": " + p.sentence
		if of[p.code] > 1 {
			out[i] = strings.Join(p.ids, ", ") + " " + out[i]
		}
	}
	return out
}

// forAnswer gives each event the one word of its state and who marked it as an
// address or a word, as the JSON has them.
func forAnswer(items []EventItem) {
	for i, e := range items {
		switch {
		case e.State == string(events.Resolved):
			e.State = "closed"
		case e.State == "" && e.Kind == decl.RecordEvent.String():
			e.State = "record"
		case e.State == "":
			e.State = StateUnknown
		}
		if id := markedSession(e.MarkedBy); id != "" {
			e.MarkedBy = cmp.Or(e.MarkedByAddress, id)
		}
		items[i] = e
	}
}

// EventName is an event's id as every view writes it.
func EventName(id int64) string { return events.Name(id) }

// EventID is an event's id as a command or a tool takes it: the number, or
// the number after "evt-", as a JSON number or a string.
type EventID int64

// MarshalJSON writes the id as every view does, "evt-5".
func (e EventID) MarshalJSON() ([]byte, error) {
	return []byte(`"` + EventName(int64(e)) + `"`), nil
}

// UnmarshalJSON reads 5, "5" and "evt-5".
func (e *EventID) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	s = strings.TrimPrefix(s, "evt-")
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return fmt.Errorf("%q is not an event id such as evt-5", strings.Trim(string(b), `"`))
	}
	*e = EventID(n)
	return nil
}

// EventText is an event's text as one line: what happened and what to do,
// `Free disk 9.4% (limit 10%): free some space.`; the same in the status,
// the events list, the tools and the JSON form's text.
func EventText(e EventItem) string { return events.Compose(e.What, e.ToDo) }
