package status

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/events"
)

// EventItem is one event as status, `nestbox events` and the events tool
// give it. An event of a code this version does not know is given as stored.
type EventItem struct {
	ID     EventID `json:"id" doc:"the event, as nestbox events ack takes it"`
	Code   string  `json:"code" doc:"what happened; docs/events.md lists the codes"`
	Kind   string  `json:"kind" doc:"action (it needs you), record, or unknown for a code this version does not have"` // action, record or unknown
	Known  bool    `json:"known" doc:"whether this version has the code"`
	Host   string  `json:"host" doc:"this host's name"`
	Folder string  `json:"folder" doc:"the folder it is about; empty for the host"`
	What   string  `json:"what" doc:"what happened, as a sentence"`
	ToDo   string  `json:"todo" doc:"what to do, as a sentence; empty when nothing"`
	// Brief is the event's state in a few words; Text its two sentences as
	// one line.
	Brief    string     `json:"brief" doc:"the event in a few words"`
	Text     string     `json:"text" doc:"what and todo as one line"`
	NeedsYou bool       `json:"needs_user" doc:"whether it waits for you now"`
	State    string     `json:"state" doc:"open, resolved or acknowledged; empty for a record"` // open, resolved or acknowledged; empty for a record
	Started  time.Time  `json:"started_at" doc:"when it began"`
	Updated  time.Time  `json:"updated_at" doc:"when it last changed"`
	Ended    *time.Time `json:"ended_at" doc:"when it was closed"`
	MarkedBy string     `json:"marked_by" doc:"who acknowledged it"`
	// MarkedByAddress is the address of the session that marked the event
	// handled, when a session did and its address is known.
	MarkedByAddress string `json:"marked_by_address,omitempty" doc:"that session's address, when a session did"`
}

// withAddresses adds the address of each session that marked an event
// handled ("session <id> in <folder>").
func withAddresses(items []EventItem, addresses map[string]string) {
	for i, e := range items {
		rest, ok := strings.CutPrefix(e.MarkedBy, "session ")
		if !ok {
			continue
		}
		id, _, _ := strings.Cut(rest, " in ")
		items[i].MarkedByAddress = addresses[id]
	}
}

func itemOf(e events.Event) EventItem {
	it := EventItem{ID: EventID(e.ID), Code: e.Code, Kind: "unknown", Known: e.Known, Host: e.Host, Folder: e.Folder,
		What: e.What, ToDo: e.ToDo, Brief: e.Brief, NeedsYou: e.NeedsUser(), State: string(e.State), Started: e.Started.UTC(),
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
