package subscribe

import (
	"slices"
	"strings"

	"nestbox/internal/core/change"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/lists"
)

// modeBypass is the permission mode that asks nothing.
const modeBypass = "bypassPermissions"

// Of is what an item of a list does, as the page of the list has it: Says of all of it, and
// Notes of one of its fields.
type Of struct {
	Says  []string
	Notes map[string][]string
}

// Page is what each item of the list does as the change leaves it. host is the host's list
// then, which alone counts for messages of no folder, and quiet says that nothing tells the
// user of messages that wait.
func (f Facts) Page(c change.ListChange, host items.List, quiet bool) []Of {
	e := f.edits([]change.ListChange{c})[0]
	out := make([]Of, 0, len(e.now.Items))
	for _, it := range e.now.Items {
		says, _ := f.of(made{it, []edit{e}})
		if it.Way != items.Manual && !it.Session.Named() && !it.Replies() {
			says = append(says, "A message that was sent to no session waits in the inbox while none is named here.")
		}
		if it.Session.New && it.Session.Folder == "" && c.Folder == "" {
			says = append(says, "A message of no folder waits in the inbox.")
		}
		out = append(out, Of{says, f.notes(it, c.Folder, host, quiet)})
	}
	return out
}

// notes are what there is to know beside the way and the session of an item that brings
// something in.
func (f Facts) notes(it items.Item, folder string, host items.List, quiet bool) map[string][]string {
	if it.Way == items.Manual {
		return nil
	}
	way, _ := items.WayOf(it.Way)
	session := it.Session.Address
	out := map[string][]string{}
	add := func(field, s string) { out[field] = append(out[field], s) }
	if folder != "" {
		for _, s := range it.From.Values {
			named := func(h items.Item) bool {
				return h.Session.Named() && (!h.From.Given || slices.Contains(h.From.Values, s))
			}
			if s.Extension != "" && !slices.ContainsFunc(host.Items, named) {
				add("session", "What "+s.Extension+" sends to no folder goes by the host default alone, where no item for it names a session.")
			}
		}
	}
	if session != "" {
		folder = it.Session.Folder
		once := "Once " + session + " is archived they wait in the inbox until another session is named"
		if quiet {
			once += "; nothing tells you of them then, as inbox.notice.way is off"
		}
		add("session", once+".")
	}
	if way.Turn && folder != "" && f.Mode(folder+"/"+modeOfNone) == modeBypass {
		add("way", "Permission questions are skipped in "+folder+", so messages that other sessions send with Claude Code's own tools come in there too.")
	}
	return out
}

// modeOfNone stands for a session that there is none of, whose mode is the one its folder's
// sessions start in.
const modeOfNone = "0"

// Saves is what a change of a list does, before the page saves it. Unlike Asked it always
// tells all: also of an item that kept messages in the inbox and goes, and what the turns
// spend that the next item begins with them. idle says of an item why it does nothing, ""
// where it does.
func (f Facts) Saves(c change.ListChange, idle func(items.Item) string) []string {
	changed := []change.ListChange{c}
	e := f.edits(changed)
	added, gone := differ(e)
	out := f.put(added, idle)
	say := func(s string) {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	for _, m := range gone {
		it := m.item
		lines, all := f.taken([]made{m}, added)
		for _, s := range lines {
			say(s)
		}
		if !all {
			say(capital(it.Who(true)) + " no longer have this item: " + Words(it) + ".")
		}
		if all && len(lines) == 0 {
			continue // the item in its place tells of it
		}
		for _, next := range e[0].now.Items {
			if !e[0].now.Meet(next, it, f.Carriers) {
				continue
			}
			if slices.ContainsFunc(added, func(a made) bool { return lists.Text(a.item.Written) == lists.Text(next.Written) }) {
				break // told above
			}
			as, _ := f.comesAs(next)
			if !all && next.Way != items.Manual {
				say("By the next item, " + lower(as.Statement()))
			}
			if way, _ := items.WayOf(as.Way); way.Alone {
				say(f.spends(as))
			}
			break
		}
	}
	for _, s := range f.returns(changed) {
		say(s)
	}
	return out
}

// spends says what each turn costs that the item begins.
func (f Facts) spends(it items.Item) string {
	of, _ := f.of(made{it, []edit{{}}})
	for _, s := range of {
		if strings.Contains(s, "uses usage") {
			return s
		}
	}
	return "Each turn uses usage."
}
