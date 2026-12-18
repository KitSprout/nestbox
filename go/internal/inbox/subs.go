package inbox

// Subscriptions: a folder's (folder.subscribe), the entry's (entry.subscribe)
// and the host default (defaults.subscribe) are read by the events
// package, which also matches events; the message classes are matched here.
// A session's own items add to its folder's and end with it.

import (
	"slices"

	"nestbox/internal/core"
	"nestbox/internal/events"
	"nestbox/internal/logx"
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
	items, err := ownItems(tx, session)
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

// takeOf decides from the subscriptions acting at when.
func takeOf(subs []events.Subscription, r record, cl class, when string) take {
	t := takeNone
	for _, s := range subs {
		if s.When != when || !matchesMessage(s, r, cl) {
			continue
		}
		if s.Do == events.DoDeliver {
			return takeFull
		}
		t = takeNotice
	}
	return t
}

// subscribed reports whether a subscription of the receiver matches the
// message, at any moment: the session's own items and its folder's for
// a session, the folder's for a folder, the entry's for the host and
// for an untargeted message that fell to the entry.
func (m *Module) subscribed(tx *store.Tx, r record) bool {
	switch r.Target.Type {
	case TargetSession:
		subs := m.subsOf(tx, r.Target.Folder, r.Target.Session)
		return slices.ContainsFunc(subs, func(s events.Subscription) bool { return matchesMessage(s, r, forDirect) })
	case TargetFolder, TargetNone, TargetHost:
		if r.Target.Folder == "" {
			return false
		}
		subs := m.subsOf(tx, r.Target.Folder, "")
		if slices.ContainsFunc(subs, func(s events.Subscription) bool { return matchesMessage(s, r, forFolder) }) {
			return true
		}
		// A session of the folder may subscribe for itself.
		sessions, err := subscribers(tx)
		if err != nil {
			return false
		}
		for _, c := range sessions {
			if cv, ok := m.c.Facts().Session(c); ok && cv.Folder == r.Target.Folder {
				own, _ := ownItems(tx, c)
				parsed, _ := events.ParseSubscriptions(own)
				if slices.ContainsFunc(parsed, func(s events.Subscription) bool { return matchesMessage(s, r, forFolder) }) {
					return true
				}
			}
		}
	}
	return false
}

// Subscribed answers, for a message already written, whether a subscription
// of its receiver brings it in: DeliverySubscribed or DeliveryWaits.
func (m *Module) Subscribed(id string) (string, error) {
	out := DeliveryWaits
	err := m.c.Tx(func(tx *store.Tx) error {
		r, err := get(tx, id)
		if err != nil {
			return err
		}
		if m.subscribed(tx, r) {
			out = DeliverySubscribed
		}
		return nil
	})
	return out, err
}
