// Package handover hands the inbox's messages for extensions to their
// programs: one at a time for an extension and in order, a few at the same
// time for all of them, again later when the program says so. What is due is
// computed apart from acting on it, from the waiting items, how far each is
// and the time, so a restart of the warden comes to the same plan. The
// package knows the inbox only through the Side the inbox gives it.
package handover

import (
	"time"

	"nestbox/internal/extension"
)

// Parallel is how many items are handed over at the same time, for all
// extensions together.
//
//nestbox:fixed ext_items_parallel
const Parallel = 4

// Item is a message that waits for an extension.
type Item struct {
	ID, Extension string
}

// Progress is how far an item is.
type Progress struct {
	Tries  int // the runs so far, those that could not start included
	Faults int // the runs that failed for good, of which the second ends it
	Last   time.Time
	Next   time.Time // when it is tried again; zero: at once
	Result string    // why the last try did not hand it over
}

// after is the progress of an item whose try ended Later or in a Fault, and
// whether it is given up.
func after(p Progress, o extension.Outcome, now time.Time) (Progress, bool) {
	p.Tries++
	p.Last, p.Result = now, o.Reason
	if o.End == extension.Fault {
		p.Faults++
		p.Next = now.Add(extension.WaitAfter(1))
		return p, p.Faults > 1
	}
	p.Next = now.Add(extension.WaitAfter(p.Tries))
	return p, false
}

// plan says which of the waiting items, oldest first, are handed over now,
// and when to look again (zero: when something changes). running are the
// extensions an item of which is being handed over: the first item of any
// other is the one that counts, and those behind it wait.
func plan(items []Item, progress map[string]Progress, running map[string]string, now time.Time) (start []Item, look time.Time) {
	seen := map[string]bool{}
	for _, it := range items {
		if seen[it.Extension] {
			continue
		}
		seen[it.Extension] = true
		next := progress[it.ID].Next
		switch {
		case running[it.Extension] != "":
		case next.After(now):
			if look.IsZero() || next.Before(look) {
				look = next
			}
		case len(running)+len(start) < Parallel:
			start = append(start, it)
		}
	}
	return start, look
}

// steps is what nestbox does next with each waiting item: tried again at a
// time, or queued, which one being handed over is too.
func steps(items []Item, progress map[string]Progress, running map[string]string, now time.Time) map[string]extension.Next {
	out := map[string]extension.Next{}
	seen := map[string]bool{}
	for _, it := range items {
		n := extension.Next{What: extension.NextQueued}
		if next := progress[it.ID].Next; !seen[it.Extension] && running[it.Extension] == "" && next.After(now) {
			at := next.UTC()
			n = extension.Next{What: extension.NextRetry, At: &at}
		}
		seen[it.Extension] = true
		out[it.ID] = n
	}
	return out
}
