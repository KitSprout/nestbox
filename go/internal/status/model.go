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
	"sort"
	"time"

	"nestbox/internal/core/statusdoc"
)

// SchemaVersion is the format version of the document.
const SchemaVersion = 1

// Unknown is the value of a field that could not be read.
const Unknown = statusdoc.Unknown

// The fixed set of folder states.
const (
	StateOnline      = "online"
	StateStarting    = "starting"
	StateDown        = "down"
	StateDisabled    = "disabled"
	StateMissing     = "missing"
	StateNeedsAction = "needs_action"
	StateUnknown     = "unknown"
)

// Doc is the status document. Host and each folder are objects of the
// fields the reference names (host.* and folder.*); Sources tells, for
// each value, where it was read from and when.
type Doc struct {
	Schema  int               `json:"schema"`
	Host    map[string]any    `json:"host"`
	Folders []map[string]any  `json:"folders"`
	Events  []EventItem       `json:"events"`
	Sources map[string]Source `json:"sources"`
	// EventsUnread says the open events could not be read, so Events is empty.
	EventsUnread bool `json:"events_unread,omitempty"`
}

// Source is where a value was read from and when. Its key in Doc.Sources is
// "host.<field>" or "folders.<name>.<field>".
type Source struct {
	Source string    `json:"source"`
	ReadAt time.Time `json:"read_at"`
}

// hostOrder and folderOrder are the orders fields are shown in, before the rest by name.
var (
	hostOrder   = []string{"name", "summary", "observed_at", "nestbox_version", "keeper", "limits"}
	folderOrder = []string{"short", "state", "reason", "version", "observed_at"}
)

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
