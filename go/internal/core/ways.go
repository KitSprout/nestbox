package core

import (
	"slices"

	"nestbox/internal/core/reach"
)

// WayPart contributes a way into the sessions of a tool. A folder's sessions go by the one
// that was given last of those that have it.
func WayPart(w reach.Way) Part {
	return Part{func(h *handle) { h.w.ways = append(h.w.ways, w) }}
}

// InboxPart contributes the inbox, to which the ways tell what happens in the sessions.
func InboxPart(i reach.Inbox) Part { return Part{func(h *handle) { h.w.inbox = i }} }

// Ways are the contributed ones.
func Ways(c Core) []reach.Way { return c.(*handle).w.ways }

// WayOf is the way into the folder's sessions.
func WayOf(c Core, folder string) reach.Way {
	for _, w := range slices.Backward(Ways(c)) {
		if w.Has(folder) {
			return w
		}
	}
	return reach.Nowhere{}
}

// Inbox is the contributed inbox, or one that takes nothing.
func Inbox(c Core) reach.Inbox {
	if i := c.(*handle).w.inbox; i != nil {
		return i
	}
	return reach.Nobody{}
}
