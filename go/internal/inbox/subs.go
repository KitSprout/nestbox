package inbox

// Subscriptions: a folder's (folder.subscribe), the entry's (entry.subscribe)
// and the host default (defaults.subscribe) are read by the events
// package, which also matches events; the message classes are matched here.
// A session's own items add to its folder's; lookForGone says when they end.

import (
	"fmt"
	"slices"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/question"
	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/asking"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// The short words of a subscription that name message classes.
const (
	wordDirect   = "direct"
	wordMessages = "messages"
)

// subsOf is what a session of folder subscribes to: its folder's list
// (the entry's for the entry) and, for a session, its own items. A list
// that does not parse counts as empty and is logged.
func (m *Module) subsOf(tx *store.Tx, folder, session string) []events.Subscription {
	_, subs, err := events.EffectiveSubscriptions(m.c.Settings(), folder, core.EntryFolder)
	if err != nil {
		m.c.Log().WarnErr("inbox.subscribe", logx.Code(err, "subscribe_invalid"), "a folder's subscriptions could not be read", "folder", folder)
	}
	if session == "" {
		return subs
	}
	items, err := tables.OwnItems(tx, session)
	if err != nil {
		m.c.Log().WarnErr("inbox.subscribe", logx.Code(err, "db_read"), "a session's own subscription could not be read")
		return subs
	}
	own, err := events.ParseSubscriptions(items)
	if err != nil {
		return subs
	}
	return append(subs, own...)
}

// deliveryOf is the list in effect for a folder, for the modules that ask.
func (m *Module) deliveryOf(folder string) core.Delivery {
	items, subs, _ := events.EffectiveSubscriptions(m.c.Settings(), folder, core.EntryFolder)
	if items == nil {
		items = []any{}
	}
	return core.Delivery{Items: items, Turns: slices.ContainsFunc(subs, func(s events.Subscription) bool {
		return s.When == events.WhenAuto || s.When == events.WhenAsk
	})}
}

// class is how a message stands to a session: sent to it directly, sent
// to its folder (for the entry also to the host, and untargeted ones that
// fell to it), or not for it.
type class int

const (
	notFor class = iota
	forFolder
	forDirect
)

// classOf is the message's class for the session named session of folder; session ""
// is any session of the folder.
func classOf(r record, folder, session string) class {
	switch r.Target.Type {
	case TargetSession:
		if session != "" && r.Target.Session == session {
			return forDirect
		}
		return notFor
	case TargetFolder, TargetNone, TargetHost:
		if r.Target.Folder == folder && folder != "" {
			return forFolder
		}
	}
	return notFor
}

// matchesMessage reports whether a subscription item takes a message of the
// class: direct takes what was sent to the session itself, messages
// also what was sent to its folder, a table either, where its kind, from and
// label match (a table that names an event code takes no message).
func matchesMessage(s events.Subscription, r record, cl class) bool {
	if cl == notFor {
		return false
	}
	if w, ok := s.Item.(string); ok {
		switch w {
		case wordDirect:
			return cl == forDirect
		case wordMessages:
			return true
		}
		return false
	}
	if len(s.Kinds) > 0 && !slices.Contains(s.Kinds, r.Kind) {
		return false
	}
	if len(s.Codes) > 0 {
		return false
	}
	if len(s.From) > 0 && !slices.ContainsFunc(s.From, func(f string) bool {
		return f != "" && (f == r.Source.Folder || f == r.Source.Address || f == r.Source.ID)
	}) {
		return false
	}
	if len(s.Label) > 0 && !slices.ContainsFunc(s.Label, func(l string) bool { return slices.Contains(r.Labels, l) }) {
		return false
	}
	return true
}

// take is what the subscriptions make of one message for one session at
// one moment: nothing, a notice or the message in full.
type take int

const (
	takeNone take = iota
	takeNotice
	takeFull
)

// takeOf decides from the subscriptions acting at when; nothing while a time
// of day holds the message back.
func takeOf(subs []events.Subscription, r record, cl class, when string, now time.Time) take {
	t := takeNone
	if heldUntil(subs, r, cl).After(now) {
		return t
	}
	for _, s := range subs {
		if !actsAt(s, when) || !matchesMessage(s, r, cl) {
			continue
		}
		if s.Do == events.DoDeliver {
			return takeFull
		}
		t = takeNotice
	}
	return t
}

// actsAt reports whether the item brings in at the moment when: auto and ask
// bring in at a turn too.
func actsAt(s events.Subscription, when string) bool {
	if when == events.WhenTurn {
		return s.AtTurn()
	}
	return s.When == when
}

// heldUntil is when the subscriptions' times of day let the message in.
func heldUntil(subs []events.Subscription, r record, cl class) time.Time {
	return events.HeldUntil(subs, func(s events.Subscription) bool { return matchesMessage(s, r, cl) }, r.arrived(), time.Local)
}

// settingSays tells, once a list that subscribes was changed, when what its
// times of day hold back comes in.
func (m *Module) settingSays(key, folder string) string {
	set := m.c.Settings()
	var items []any
	switch key {
	case question.After.Name():
		return m.askingSays()
	case events.KeyFolder.Name():
		items = events.KeyFolder.For(set, folder)
	case events.KeyEntry.Name():
		items = events.KeyEntry.Get(set)
	case events.KeyDefaults.Name():
		items = events.KeyDefaults.Get(set)
	}
	subs, err := events.ParseSubscriptions(items)
	if s := heldText(subs, subs, "at your next turn there", "at the start of the next new session"); err == nil && s != "" {
		return "With at: " + s + "." + asksAt(set, subs, subs, "You are asked once you have")
	}
	return ""
}

// asksAt says whether and when the user is asked about what the items of subs
// with times of day hold back, asked beginning the sentence in the reader's
// words; "" when none of it comes in in full at a turn by the
// items of all.
func asksAt(set *settings.Set, subs, all []events.Subscription, asked string) string {
	// What an item with when auto or ask brings in comes by itself, whatever
	// the setting.
	subs = slices.DeleteFunc(slices.Clone(subs), func(s events.Subscription) bool {
		return len(s.At) == 0 || !slices.ContainsFunc(all, func(o events.Subscription) bool { return asksOf(o) && o.Meets(s) }) ||
			slices.ContainsFunc(all, func(o events.Subscription) bool {
				return (o.When == events.WhenAuto || o.When == events.WhenAsk) && o.Meets(s)
			})
	})
	if len(subs) == 0 {
		return ""
	}
	if after := question.After.Get(set); !after.Off {
		return " " + asked + " been silent there for " + asking.Span(after.V) + "."
	}
	then := "then"
	if len(subs) == 1 && len(subs[0].At) == 1 {
		then = fmt.Sprintf("at %02d:%02d", subs[0].At[0]/60, subs[0].At[0]%60)
	}
	return " Nothing asks " + then + ": inbox.waiting_notice_after is off."
}

// heldText says until when the items of subs with times of day hold what they
// match, and at what it then comes in by the items of all, those that act
// beside them included; "" without such an item. turn and start are the two
// moments in the reader's words.
func heldText(subs, all []events.Subscription, turn, start string) string {
	subs = slices.DeleteFunc(slices.Clone(subs), func(s events.Subscription) bool { return len(s.At) == 0 })
	if len(subs) == 0 {
		return ""
	}
	times := subs[0].At
	until := ""
	for i, m := range times {
		switch {
		case i > 0 && i == len(times)-1:
			until += " and "
		case i > 0:
			until += ", "
		}
		until += fmt.Sprintf("%02d:%02d", m/60, m%60)
	}
	if len(times) > 1 {
		until = "the next of " + until
	}
	turns, starts := 0, 0 // the items whose matches come in then
	for _, s := range subs {
		if !slices.Equal(s.At, times) {
			until = "the item's time"
		}
		comesIn := func(when string) bool {
			return slices.ContainsFunc(all, func(o events.Subscription) bool { return actsAt(o, when) && o.Meets(s) })
		}
		if comesIn(events.WhenTurn) {
			turns++
		}
		if comesIn(events.WhenStart) {
			starts++
		}
	}
	then := turn + " or " + start + ", as its item says"
	switch {
	case starts == 0:
		then = turn
	case turns == 0:
		then = start
	case turns == len(subs) && starts == len(subs):
		then = turn + " or " + start + ", whichever is first"
	}
	return "held until " + until + ", then brought in " + then
}

// planner says what nestbox does next with a message that waits, for the
// messages of one list at once.
type planner struct {
	m     *Module
	tx    *store.Tx
	items map[string]extension.Next        // of the items for extensions
	subs  map[string][]events.Subscription // of each folder and session looked at
	own   []string                         // the sessions with items of their own
}

func (m *Module) planner(tx *store.Tx) (*planner, error) {
	p := &planner{m: m, tx: tx, subs: map[string][]events.Subscription{}}
	var err error
	if p.items, err = m.hand.Steps(tx); err != nil {
		return nil, err
	}
	p.own, err = tables.Subscribers(tx)
	return p, err
}

// of is the step planned for a message; nil when it waits for a query or
// waits no more.
func (p *planner) of(r record) *extension.Next {
	if r.State != StateUnread || r.Unclaimed != nil {
		return nil
	}
	switch r.Target.Type {
	case TargetExtension, TargetPerson:
		if n, ok := p.items[r.ID]; ok {
			return &n
		}
		return nil
	case TargetSession:
		// One that ended brings nothing in, whatever its folder subscribes to.
		if _, open := p.m.c.Facts().Session(r.Target.Session); !open {
			return nil
		}
		return p.comesIn(r, forDirect, p.subsOf(r.Target.Folder, r.Target.Session), false)
	case TargetFolder, TargetNone, TargetHost:
		if r.Target.Folder == "" {
			return nil
		}
		var next *extension.Next
		open := p.m.c.Facts().Sessions(r.Target.Folder)
		own := 0
		for _, s := range open { // a session of the folder may subscribe for itself
			if slices.Contains(p.own, s) {
				own++
				next = sooner(next, p.comesIn(r, forFolder, p.subsOf(r.Target.Folder, s), false))
			}
		}
		// Where every open session has items of its own, only one still to
		// come goes by the folder's alone: its start counts, no turn.
		starting := own > 0 && own == len(open)
		return sooner(next, p.comesIn(r, forFolder, p.subsOf(r.Target.Folder, ""), starting))
	}
	return nil
}

// bySelf tells whether an item with when auto would bring the message in by
// itself into a session that may take it: its own, or one of its folder's.
func (p *planner) bySelf(r record) bool {
	if quiet(r) || r.Target.Folder == "" {
		return false
	}
	auto := func(subs []events.Subscription, cl class) bool {
		return slices.ContainsFunc(subs, func(s events.Subscription) bool {
			return s.When == events.WhenAuto && s.Do == events.DoDeliver && matchesMessage(s, r, cl)
		})
	}
	if r.Target.Type == TargetSession {
		return auto(p.subsOf(r.Target.Folder, r.Target.Session), forDirect)
	}
	if auto(p.subsOf(r.Target.Folder, ""), forFolder) {
		return true
	}
	return slices.ContainsFunc(p.m.c.Facts().Sessions(r.Target.Folder), func(s string) bool {
		return slices.Contains(p.own, s) && auto(p.subsOf(r.Target.Folder, s), forFolder)
	})
}

func (p *planner) subsOf(folder, session string) []events.Subscription {
	key := folder + "\x00" + session
	if _, ok := p.subs[key]; !ok {
		p.subs[key] = p.m.subsOf(p.tx, folder, session)
	}
	return p.subs[key]
}

// comesIn is the first moment at which a session's subs bring the message in:
// after the time of day that holds it back, the next turn, else a new session;
// with starting only a new session's start.
func (p *planner) comesIn(r record, cl class, subs []events.Subscription, starting bool) *extension.Next {
	what := ""
	for _, s := range subs {
		switch {
		case !matchesMessage(s, r, cl), starting && s.When != events.WhenStart:
		case s.AtTurn():
			what = extension.NextTurn
		case what == "":
			what = extension.NextSession
		}
	}
	if what == "" {
		return nil
	}
	until := heldUntil(subs, r, cl).UTC()
	switch {
	case !until.After(p.m.c.Now()):
		return &extension.Next{What: what}
	case r.ExpiresAt != nil && !r.ExpiresAt.After(until):
		at := r.ExpiresAt.UTC()
		return &extension.Next{What: extension.NextExpires, At: &at}
	}
	return &extension.Next{What: extension.NextAfter, At: &until}
}

// sooner is the earlier of two steps planned for one message: one without a
// time, a turn before a new session, else the one whose time comes first.
func sooner(a, b *extension.Next) *extension.Next {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	case a.At != nil && b.At != nil && b.At.After(*a.At), a.At == nil && b.At != nil, a.What == extension.NextTurn:
		return a
	}
	return b
}

// nextOf is the step planned for one message; nil when it cannot be told.
func (m *Module) nextOf(tx *store.Tx, r record) *extension.Next {
	p, err := m.planner(tx)
	if err != nil {
		return nil
	}
	return p.of(r)
}

// deliveryOf is the word for a planned step in the answer of a write:
// DeliverySubscribed, or DeliveryWaits without one.
func deliveryOf(n *extension.Next) string {
	if n == nil {
		return DeliveryWaits
	}
	return DeliverySubscribed
}
