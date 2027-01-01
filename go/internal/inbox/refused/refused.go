// Package refused holds how many messages of one sender the inbox refused in a minute, so
// that a program that sends on and on what is refused fills neither what is kept of it nor
// the events, and holds nobody else up.
package refused

import (
	"maps"
	"slices"
	"time"

	"nestbox/internal/core"
)

const (
	// perMinute is how many refused messages of one sender are kept and recorded in a
	// minute; the rest is counted.
	//
	//nestbox:fixed blocked_per_minute
	perMinute = 20
	// window is that minute; it begins with the first message that is refused.
	window = time.Minute
)

// Counts are the minutes that run, by the sender; the loop alone uses them, and a warden
// that ends without a word forgets them.
type Counts struct {
	c    core.Core
	tell func(sender string, more int, since time.Time)
	of   map[string]*minute
}

type minute struct {
	sender     string
	since      time.Time
	kept, more int
	end        *core.Timer
}

// New counts from now on. tell is told at the end of a minute how many messages of the
// sender were refused in it beyond those that were kept; a warden that ends tells it before.
func New(c core.Core, tell func(sender string, more int, since time.Time)) *Counts {
	n := &Counts{c: c, tell: tell, of: map[string]*minute{}}
	c.On(core.OnNotify(core.NotifyEnding, core.Act, func(any) {
		for _, key := range slices.Sorted(maps.Keys(n.of)) {
			n.over(key)
		}
	}))
	return n
}

// Keeps counts a refused message of the sender key, whom sender names in what is told, and
// says whether it is one of those that are kept.
func (n *Counts) Keeps(key, sender string) bool {
	m := n.of[key]
	if m == nil {
		now := n.c.Now()
		m = &minute{sender: sender, since: now}
		m.end = n.c.At(now.Add(window), core.Act, "refused", func() { n.over(key) })
		n.of[key] = m
	}
	if m.kept < perMinute {
		m.kept++
		return true
	}
	if m.more++; m.more == 1 {
		n.c.Log().Warn("inbox.refused", "many_refused", "the inbox refuses one message of a sender after the other; until the minute ends they are only counted", "sender", sender)
	}
	return false
}

func (n *Counts) over(key string) {
	m := n.of[key]
	delete(n.of, key)
	m.end.Stop()
	if m.more > 0 {
		n.tell(m.sender, m.more, m.since)
	}
}
