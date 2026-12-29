// Package subscribe is what a session asks for that says which messages come into it: into
// which of the delivery lists its items go and where they stand there, which they take the
// place of, and the text by which the user confirms such a change, whoever asked for it.
package subscribe

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/core/change"
	"nestbox/internal/decl"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/lists"
)

// Host is what is known of the host where items are held against each other.
type Host struct {
	Names []string // the names that this host has and had
	// Carriers are the installed extensions that bring in the messages of a target.
	Carriers func(target string) []string
}

func (h Host) read(folder string, raw []any) items.List { return items.Read(folder, raw, h.Names) }

func (h Host) one(raw any) items.Item { return h.read("", []any{raw}).Items[0] }

// itemsIn are the items that a change names, as a list has them.
func itemsIn(raw decl.Items) []any {
	out := make([]any, len(raw))
	for i, r := range raw {
		_ = json.Unmarshal(r, &out[i])
	}
	return out
}

func asGiven(list []any) decl.Items {
	var out decl.Items
	for _, it := range list {
		out = append(out, json.RawMessage(lists.Text(it)))
	}
	return out
}

func indexOf(list []any, item any) int {
	return slices.IndexFunc(list, func(x any) bool { return lists.Text(x) == lists.Text(item) })
}

func equal(a, b []any) bool {
	return slices.EqualFunc(a, b, func(x, y any) bool { return lists.Text(x) == lists.Text(y) })
}

// ErrChanged is that an item to be taken out or replaced is no longer as it was.
type ErrChanged struct{ Item string }

func (e *ErrChanged) Error() string {
	return "an item that it takes out was changed or taken out meanwhile: " + e.Item
}

// replaces says that an item takes the place of one that is there: the one that matches the
// same as it and names a session too. One without a session is for each message's own, and
// one of another session for replies alone is for the answers to that session: these stay,
// behind it.
func (h Host) replaces(raw, there any) bool {
	if items.Match(raw) != items.Match(there) {
		return false
	}
	it, old := h.one(raw), h.one(there)
	return it.Session == old.Session || it.Session.Named() && old.Session.Named() && !it.Replies()
}

// Place is the list with the change made of it. An item that is put in stands in front of
// the first one that would take its messages, and in the place of one that it replaces;
// several stand in the order in which they are given. A change that was made
// already leaves the list as it is.
func (h Host) Place(list []any, p change.Placing) ([]any, error) {
	in, out := itemsIn(p.In), itemsIn(p.Out)
	if there := slices.DeleteFunc(slices.Clone(out), func(x any) bool { return indexOf(list, x) < 0 }); !p.Undo && len(there) < len(out) {
		p.Out = asGiven(there)
		if next, err := h.Place(list, p); err == nil && len(in) > 0 && len(there) == 0 && equal(next, list) {
			return list, nil
		}
		i := slices.IndexFunc(out, func(x any) bool { return indexOf(list, x) < 0 })
		return nil, &ErrChanged{Words(h.one(out[i]))}
	}
	next := slices.Clone(list)
	at := map[string]int{} // where what was taken out stood, by what it matches
	for _, it := range out {
		if i := indexOf(next, it); i >= 0 { // else it is gone already, which only an Undo passes over
			next = slices.Delete(next, i, i+1)
			at[items.Match(it)] = i
		}
	}
	if p.Undo {
		return h.back(next, in, itemsIn(p.Was)), nil
	}
	last := -1 // where the one after it was put
	for _, it := range slices.Backward(in) {
		m := items.Match(it)
		to, was := at[m]
		if !was {
			to = len(next)
		}
		for i := 0; i < len(next); {
			if h.replaces(it, next[i]) {
				next, to = slices.Delete(next, i, i+1), min(to, i)
			} else {
				i++
			}
		}
		if to = min(to, h.before(next, it)); to == len(next) && last >= 0 {
			to = last // none is in its way, so they stand as they were given
		}
		next, last = slices.Insert(next, to, it), to
	}
	return next, nil
}

// before is the place in front of the first item that would take the item's messages, the
// end where none would.
func (h Host) before(list []any, item any) int {
	mine := h.one(item)
	for i, other := range h.read("", list).Items {
		if (items.List{}).Meet(other, mine, h.Carriers) {
			return i
		}
	}
	return len(list)
}

// back has items come back into a list, each beside those that it stood beside in the list
// of before.
func (h Host) back(list, in, was []any) []any {
	for _, it := range in {
		if indexOf(list, it) >= 0 {
			continue // it is back already
		}
		to, stood := h.before(list, it), indexOf(was, it)
		if stood >= 0 {
			for i := len(was) - 1; i > stood; i-- {
				if at := indexOf(list, was[i]); at >= 0 {
					to = at
				}
			}
			for i := range stood {
				if at := indexOf(list, was[i]); at >= 0 {
					to = at + 1
				}
			}
		}
		list = slices.Insert(list, to, it)
	}
	return list
}

// PlaceText is Place of a list as TOML text.
func (h Host) PlaceText(now string, p change.Placing) (string, error) {
	next, err := h.Place(lists.ItemsOf(now), p)
	if err != nil {
		return "", err
	}
	return lists.KeyDefaults.Text(next), nil
}

// Undo is the change that takes back what another one made of a list.
func Undo(c change.ListChange) change.Placing {
	was, now := lists.ItemsOf(c.Was), lists.ItemsOf(c.Now)
	missing := func(from, in []any) []any {
		return slices.DeleteFunc(slices.Clone(from), func(x any) bool { return indexOf(in, x) >= 0 })
	}
	return change.Placing{In: asGiven(missing(was, now)), Out: asGiven(missing(now, was)), Undo: true, Was: asGiven(was)}
}

// Stand are the lists that say what comes into the session: of its folder or the entry,
// where it has one of its own, and the host's.
type Stand struct {
	Session, Folder string
	Own, Host       []any
	HasOwn          bool
}

func (s Stand) key() change.ListEdit {
	if s.Folder == "entry" {
		return change.ListEdit{Key: lists.KeyEntry.Name()}
	}
	return change.ListEdit{Key: lists.KeyFolder.Name(), Folder: s.Folder}
}

// counts is the list that counts for the folder's messages.
func (s Stand) counts() []any {
	if s.HasOwn {
		return s.Own
	}
	return s.Host
}

// Named are the items as the session asks for them, each with the session itself.
func (s Stand) Named(given []any, h Host) ([]any, error) {
	seen := map[string]int{}
	out := make([]any, len(given))
	for i, g := range given {
		t, ok := g.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("item %d: an item is a table", i+1)
		}
		named := map[string]any{}
		for k, v := range t {
			named[k] = v
		}
		if v, is := t["session"]; is {
			if it := h.one(map[string]any{"session": v}); it.Session.Address != s.Session {
				return nil, fmt.Errorf("item %d: session is this one, %s; leave it out", i+1, s.Session)
			}
		}
		named["session"] = s.Session
		if before, twice := seen[items.Match(named)]; twice {
			return nil, fmt.Errorf("item %d is for the same messages as item %d", i+1, before)
		}
		seen[items.Match(named)] = i + 1
		if from := h.one(named).From; from.Given && len(from.Values) > 0 && !slices.ContainsFunc(from.Values, func(x items.Sender) bool { return x.Session != s.Session }) {
			return nil, fmt.Errorf("item %d is for what this session sends itself, which does not come back to it", i+1)
		}
		out[i] = named
	}
	return out, nil
}

// Subscribe are the changes that have the messages of the items come into the session.
// What an extension brings in can be of no folder, for which the host's list alone counts;
// what a session sends is for a folder, whose own list it goes into, so that no other
// folder's messages are reached. Where the folder has a list of its own all of them go into
// it, also where it gets that list only before the yes. None: it is so already.
func (s Stand) Subscribe(named []any, h Host) ([]change.ListEdit, error) {
	var host []any
	makes := false // the folder needs a list of its own
	for _, raw := range named {
		it := h.one(raw)
		sessions, outside, anyone := it.Senders()
		if outside && !(anyone && it.Replies()) {
			host = append(host, raw)
		}
		makes = makes || sessions
	}
	edit := func(e change.ListEdit, now, in []any) (change.ListEdit, bool, error) {
		e.Place = change.Placing{In: asGiven(in), Out: asGiven(slices.DeleteFunc(slices.Clone(now), func(x any) bool {
			return !slices.ContainsFunc(in, func(n any) bool { return h.replaces(n, x) })
		}))}
		next, err := h.Place(now, e.Place)
		return e, !equal(next, now), err
	}
	own, changesOwn, err := edit(s.key(), s.counts(), named)
	if err != nil {
		return nil, err
	}
	if own.Place.IfOwn = !makes; !makes && !s.HasOwn {
		own.Place.Out, changesOwn = nil, false
	}
	all, changesHost, err := edit(change.ListEdit{Key: lists.KeyDefaults.Name()}, s.Host, host)
	var out []change.ListEdit
	if changesOwn || changesHost && own.Place.IfOwn {
		out = append(out, own)
	}
	if changesHost {
		out = append(out, all)
	}
	return out, err
}

// Unsubscribe are the changes that take out the items which name the session: all, or
// those that are only for messages which one of the given items matches.
func (s Stand) Unsubscribe(given []any, h Host) ([]change.ListEdit, error) {
	var ask []items.Item
	for i, g := range given {
		if _, ok := g.(map[string]any); !ok {
			return nil, fmt.Errorf("item %d: an item is a table", i+1)
		}
		it := h.one(g)
		if len(it.Unknown) > 0 {
			return nil, fmt.Errorf("item %d: %s is not known", i+1, strings.Join(it.Unknown, ", "))
		}
		ask = append(ask, it)
	}
	var out []change.ListEdit
	var named []string
	each := []struct {
		edit change.ListEdit
		now  []any
	}{{change.ListEdit{Key: lists.KeyDefaults.Name()}, s.Host}}
	if s.HasOwn {
		each = slices.Insert(each, 0, struct {
			edit change.ListEdit
			now  []any
		}{s.key(), s.Own})
	}
	for _, l := range each {
		var gone, rest []any
		for _, raw := range l.now {
			it := h.one(raw)
			mine := it.Session.Address == s.Session
			if mine {
				named = append(named, Words(it))
			}
			if mine && (len(ask) == 0 || slices.ContainsFunc(ask, func(a items.Item) bool { return items.WithinMatch(a, it, h.Carriers) })) {
				gone = append(gone, raw)
			} else {
				rest = append(rest, raw)
			}
		}
		if len(gone) == 0 {
			continue
		}
		left := h.read("", rest)
		for _, raw := range gone {
			it := h.one(raw)
			for _, next := range left.Items {
				if !left.Meet(next, it, h.Carriers) {
					continue
				}
				if next.Session.Address == s.Session && next.Way != items.Manual {
					return nil, fmt.Errorf("%s would still come into %s by another item: %s; name that one too", it.Who(true), s.Session, Words(next))
				}
				break
			}
		}
		l.edit.Place = change.Placing{Out: asGiven(gone)}
		out = append(out, l.edit)
	}
	if len(out) == 0 && len(named) > 0 {
		slices.Sort(named)
		return nil, errors.New("no item for " + s.Session + " is within what you name; there is " + strings.Join(slices.Compact(named), "; "))
	}
	return out, nil
}

// Words is an item with its fields in a few words: "from person:kim, automatic, session
// git/2".
func Words(it items.Item) string {
	t, _ := it.Written.(map[string]any)
	var out []string
	for _, f := range []string{"from", "to", "kind", "label"} {
		v, given := t[f]
		if !given {
			continue
		}
		list, is := v.([]any)
		if !is {
			list = []any{v}
		}
		var values []string
		for _, x := range list {
			values = append(values, fmt.Sprint(x))
		}
		out = append(out, f+" "+strings.Join(values, " or "))
	}
	way, _ := items.WayOf(it.Way)
	out = append(out, strings.ToLower(way.Label))
	if it.Way == items.Scheduled {
		out = append(out, items.When(it.Timing))
	}
	if it.OneLine {
		out = append(out, "one line")
	}
	if v, given := t["session"]; given {
		out = append(out, "session "+fmt.Sprint(v))
	}
	return strings.Join(out, ", ")
}
