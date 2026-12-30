// Package lists is the delivery lists as nestbox's settings hold them: their keys,
// which list counts for a folder, how a list is read against what there is on the
// host, when a new item is refused, and what a changed list does that its text does
// not show. What an item is and which messages it is for is the package items'.
package lists

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/settings"
)

const takes = "a list of tables with from, to, kind, label, way, content, timing and session"

// OpPage answers for the page of a list in the settings menu.
const OpPage = "delivery_page"

// The keys of the lists: the host's, the entry's and a folder's. The entry and a
// folder without a list of their own take the host's whole.
var (
	KeyDefaults = settings.Items("defaults.deliver", []any{}, decl.Host, settings.Confirm(decl.AtOnce), settings.DefaultText("[]"),
		settings.OnPage(decl.ListPage{Op: OpPage, Label: "How messages come in", Host: "Host default, and messages of no folder."}),
		settings.Doc("The host default of folder.deliver, and the list for messages that belong to no folder. Empty: nothing comes in by itself."),
		settings.Takes(takes),
		settings.Details("It counts for the entry and for every folder without a list of its own. `folder.deliver` says "+
			"what a list may hold."),
		settings.Example(`'[{way = "next_turn"}]'`, "Bring messages sent to a session into it when you next speak there."),
		settings.Example(`--add '{from = "extension:relay", way = "automatic", session = "notes/1"}'`, "Bring an extension's messages into one session as they arrive, those for no folder too."))
	KeyEntry = settings.Inherit("entry.deliver", decl.Entry, KeyDefaults,
		settings.Doc("The entry's delivery list, as folder.deliver."),
		settings.Takes(takes),
		settings.Details("`folder.deliver` says what a list may hold."),
		settings.Example(`'[{way = "next_turn"}]'`, "Bring the messages sent to a session of the entry into it."))
	KeyFolder = settings.Inherit("folder.deliver", decl.Folder, KeyDefaults,
		settings.Doc("A folder's delivery list: which messages come into which session, how and when; the first item that matches a message decides."),
		settings.Takes(takes),
		settings.Details("A message comes only into a session that is certain for it: the one it was sent to, for a reply the "+
			"one that asked, else the one that the item names with `session`, such as `notes/3`. Any other waits in the "+
			"inbox until a session is asked to read it.\n\n"+
			"`from` (a folder, a session, `extension:<name>` or a target's address such as `person:<name>`), `to` (`me` or "+
			"`group:<name>`), `kind` (`message` or `reply`) and `label` say which messages an item is for, each one value or "+
			"a list; what is left out matches all. An item with `session` is for that session's messages and for those of no "+
			"certain session. With `automatic` and `scheduled` it can be a new one, `notes/new`, or `new` for one in the message's "+
			"own folder: Nestbox opens a session in Claude Code's background for each message, or for all that have gathered by "+
			"the time, with no service needed. An answer goes to the session that asked. The Claude app shows such a session "+
			"under the computer, without a folder, so its title begins with its address. It goes on until you archive it, Claude "+
			"Code ends it or its folder is removed. `inbox.new_sessions` says how many work at a time, and each spends usage, "+
			"about 48,000 tokens or more in its first turn.\n\n"+
			"`way` is `manual` (they wait until they are asked for, the default), `next_turn` (when you next speak there), "+
			"`automatic` (as they arrive: a session that is idle begins a turn with them, one at work takes them at its next "+
			"step and goes on with its work), `scheduled` (all together at the "+
			"time of `timing`, `{at = \"18:00\"}`, with `days` where wanted, or `{every = \"30m\"}`) or `ask_first` (the session "+
			"asks you as soon as it is idle). `automatic` and `scheduled` act without you, and each turn spends usage and reads "+
			"the session's whole context; while a usage limit is met they wait for its reset. `content = \"one_line\"` gives one line with the number and the senders.\n\n"+
			"After its service restarts, a session that messages for `automatic`, `scheduled` or `ask_first` wait for is open again without you, where Claude Code allows it: "+
			"one for each folder, the one with the longest waiting message, else the first that an item names. The others are open again once you open them.\n\n"+
			"nestbox begins a turn by a hook of its own that waits in the session. Where none waits it writes a line to the session, "+
			"which one that skips permission questions takes only with Claude Code's setting "+
			"`crossSessionInbound` at `accept`. nestbox sets it for a service, from its next start on, while an item with "+
			"`automatic`, `scheduled` or `ask_first` counts there and you have not set it yourself. Messages that other "+
			"sessions send with Claude Code's own tools then come into a session that skips these questions too. "+
			"With `hold` or `refuse` there, nestbox begins no turn.\n\n"+
			"In the menu of `nestbox settings set` each list has a page, `How messages come in`: its items in words and in order, each to "+
			"open, carry up or down, or take out, with what it does, how many messages it brings in, and why where it never can."),
		settings.Example(`'[{way = "next_turn"}]'`, "Bring each message into the session it was sent to when you next speak there."),
		settings.Example(`--add '{from = "docs", way = "automatic", session = "notes/3"}'`, "Bring a folder's messages into one session as they arrive."),
		settings.Example(`--add '{from = "extension:relay", way = "automatic", session = "notes/new"}'`, "Open a new session in the folder for each message of an extension."),
		settings.Example(`--add '{from = "extension:backup", way = "scheduled", timing = {at = "18:00"}, session = "notes/3"}'`, "Gather an extension's messages until six in the evening."))
)

// Keys are the keys of the lists.
func Keys() []decl.Key { return []decl.Key{KeyDefaults, KeyEntry, KeyFolder} }

// Of names the list that the key of a changed setting holds: a folder's or the entry's
// name, "" for the host's; ok is false for any other key.
func Of(key, folder string) (list string, ok bool) {
	switch key {
	case KeyDefaults.Name():
		return "", true
	case KeyEntry.Name():
		return core.EntryFolder, true
	case KeyFolder.Name():
		return folder, true
	}
	return "", false
}

// Own is the list of a folder or the entry as it is written, "" for the host's; false
// where it has none of its own and the host's counts.
func Own(set *settings.Set, folder string) ([]any, bool) {
	switch {
	case folder == "":
		return KeyDefaults.Get(set), true
	case folder == core.EntryFolder:
		return KeyEntry.Get(set), KeyEntry.Own(set, "") != ""
	case !set.HasFolder(folder):
		return nil, false
	}
	return KeyFolder.For(set, folder), KeyFolder.Own(set, folder) != ""
}

// Effective is the list that counts for a folder, the entry or, with "", for a message
// of no folder.
func Effective(set *settings.Set, folder string) []any {
	list, own := Own(set, folder)
	if !own {
		list = KeyDefaults.Get(set)
	}
	if list == nil {
		return []any{}
	}
	return list
}

// Turns says that an item has nestbox begin turns by itself in a session of the folder:
// one of the list that counts for it, or one of the host's list that names a session there.
// newOnly: each such item has it open new sessions, so that no session of the folder's
// service is given a turn. hosts are the names that this host has and had.
func Turns(set *settings.Set, folder string, hosts []string) (is, newOnly bool) {
	open := false
	look := func(raw []any, all bool) {
		for _, it := range items.Read(folder, raw, hosts).Items {
			if way, _ := items.WayOf(it.Way); way.Turn && (it.Session.Folder == folder || all && it.Session.Folder == "") {
				is, open = true, open || !it.Session.New
			}
		}
	}
	look(Effective(set, folder), true)
	look(KeyDefaults.Get(set), false)
	return is, is && !open
}

// BringsIn says that an item, of whatever way, brings messages into a session of the folder.
func BringsIn(set *settings.Set, folder string, hosts []string) bool {
	brings := func(raw []any, all bool) bool {
		return slices.ContainsFunc(items.Read(folder, raw, hosts).Items, func(it items.Item) bool {
			return it.Way != items.Manual && (it.Session.Folder == folder || all && it.Session.Folder == "")
		})
	}
	return brings(Effective(set, folder), true) || brings(KeyDefaults.Get(set), false)
}

// Text is an item in one form, by which it is known as the same.
func Text(item any) string {
	b, _ := json.Marshal(item) // a table's fields in the order of their names
	return string(b)
}

// Host is what the lists are read against.
type Host struct {
	Set   *settings.Set
	Known items.Known
	// Since is when each item came into its list as it stands, by the list and Text.
	Since func(list, item string) time.Time
}

// Read reads the list of a folder, "" for the host's.
func (h Host) Read(folder string) plan.List {
	raw, own := Own(h.Set, folder)
	if !own {
		raw, folder = KeyDefaults.Get(h.Set), ""
	}
	l := plan.List{List: items.Read(folder, raw, h.Known.Hosts).Against(h.Known)}
	for _, it := range raw {
		l.Since = append(l.Since, h.Since(folder, Text(it)))
	}
	return l
}

// All are the lists of their own, by folder, and the host's.
func (h Host) All() (own map[string]plan.List, host plan.List) {
	own = map[string]plan.List{}
	for _, f := range append(h.Set.Folders(), core.EntryFolder) {
		if _, has := Own(h.Set, f); has {
			own[f] = h.Read(f)
		}
	}
	return own, h.Read("")
}

// ItemsOf reads a list as a change gives it, a TOML value. Its numbers and dates stay what
// they are, so that an item of a later version is written back as it stands.
func ItemsOf(text string) []any {
	out, _ := KeyDefaults.Read(text)
	return out
}

// Refuse says why a list cannot be set as now, where was is what it is: for an item that
// is new or changed. One that stands already stays, whatever is in it; one of which only the
// session is another is held against that alone, and a session that an item names already
// is not named anew.
func Refuse(folder, was, now string, k items.Known) error {
	had, but := map[string]bool{}, map[string]bool{}
	k.Stand = nil
	for _, it := range ItemsOf(was) {
		had[Text(it)], but[Text(items.WithoutSession(it))] = true, true
		if s := items.SessionIn(it, k.Hosts); s != "" {
			k.Stand = append(k.Stand, s)
		}
	}
	for i, it := range ItemsOf(now) {
		if had[Text(it)] {
			continue
		}
		check := items.Check
		if but[Text(items.WithoutSession(it))] {
			check = items.CheckNamed
		}
		if err := check(folder, it, k); err != nil {
			return fmt.Errorf("item %d: %w", i+1, err)
		}
	}
	return nil
}
