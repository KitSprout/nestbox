// Package status is the feature module that makes nestbox's status: the
// document seen in a session, by `nestbox status` and in
// run/status.json, assembled from what every module contributes, and the
// listing and acknowledgement of events.
//
// A section of the status appears when its owner contributes it (through the
// core's status contributors); what no module gives is not made up. What the
// core knows by itself, the facts, holds, waiting actions and limits, is
// filled in for fields no contributor gave.
package status

import (
	"encoding/json"
	"slices"
	"sort"
	"time"

	"nestbox/internal/decl"
)

// Unknown is the word of a state that could not be read, and what a text shows of any
// value that could not be.
const Unknown = "unknown"

// The fixed set of folder states.
const (
	StateOnline      = "online"
	StateStarting    = "starting"
	StateDown        = "down"
	StateDisabled    = "disabled"
	StateMissing     = "missing"
	StateNeedsAction = "needs_action"
	StateUnknown     = Unknown
)

// Doc is the status document, by the names of the answer (jsonForm): Host has the
// host's own fields, those of one module in one object, and each folder is an object of
// its fields. A value that is nil is one that there is none of; what could not be read is
// nil too and named in not_read of its object. Sources tells where the values were read
// from and when.
type Doc struct {
	Host    map[string]any    `json:"host"`
	Folders []map[string]any  `json:"folders"`
	Events  []EventItem       `json:"events"`
	Sources map[string]Source `json:"sources"`
	// EventsUnread says the open events could not be read, so Events is empty.
	EventsUnread bool `json:"events_unread,omitempty"`
	// CheckFailedAfter is how long the checks for new versions may fail before the full
	// text says so.
	CheckFailedAfter time.Duration `json:"check_failed_after,omitempty"`
}

// Source is where a value was read from and when. Its key in Doc.Sources is the path of
// the value: "summary", "folders.<name>.state", "inbox"; a member of an object has a key of
// its own where it was read apart from the rest, as "inbox.blocked".
type Source struct {
	Source string    `json:"source" doc:"what it was read from"`
	ReadAt time.Time `json:"read_at" doc:"when"`
}

// unread says whether the field of an object could not be read.
func unread(m map[string]any, field string) bool { return slices.Contains(notRead(m), field) }

// notRead are the names of the fields of an object that could not be read.
func notRead(m map[string]any) (names []string) {
	switch l := m[decl.NotRead].(type) {
	case []string:
		return l
	case []any:
		for _, x := range l {
			names = append(names, str(x))
		}
	}
	return names
}

// jsonShape gives a value of the document the shape it has after the JSON form is
// read back (objects and lists of plain values), so the text reads the same
// document whether or not it went through JSON.
func jsonShape(v any) any {
	switch v.(type) {
	case nil, string, bool, float64, int, int64, time.Time, []any, map[string]any:
		return v
	}
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if json.Unmarshal(b, &out) != nil {
		return v
	}
	return out
}

func orderedKeys(m map[string]any, first []string) []string {
	var out, rest []string
	seen := map[string]bool{}
	for _, k := range first {
		if _, ok := m[k]; ok {
			out = append(out, k)
			seen[k] = true
		}
	}
	for k := range m {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}
