package extapi

import (
	"maps"
	"slices"

	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/lists"
	"nestbox/internal/manifest"
)

// deliveryItem is the item that has an extension's messages come in as way and every
// say.
func deliveryItem(name string, way extension.DeliveryWay) map[string]any {
	return withWay(map[string]any{}, extension.Address(name), way)
}

// namesOnly says whether an item's from names address, and gives
// the item without it: nil when it named nothing else.
func namesOnly(item any, address string) (names bool, without any) {
	t, ok := item.(map[string]any)
	if !ok {
		return false, item
	}
	switch from := t["from"].(type) {
	case string:
		if from != address {
			return false, item
		}
		return true, nil
	case []any:
		rest := slices.DeleteFunc(slices.Clone(from), func(v any) bool { return v == address })
		switch len(rest) {
		case len(from):
			return false, item
		case 0:
			return true, nil
		}
		out := maps.Clone(t)
		out["from"] = rest
		return true, out
	}
	return false, item
}

// deliveryOp answers how an extension's messages come in and which
// settings make that as asked; it changes nothing.
func (s *service) deliveryOp(call *core.Call) {
	var a extension.DeliveryArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if manifest.CheckName(a.Extension) != nil {
		badArgs(call, "%q is not an extension's name.", a.Extension)
		return
	}
	want := extension.DeliveryWay{Way: a.Way, Every: a.Every}
	if want.Way == "" {
		want.Way = items.Manual
	}
	if items.Check("", deliveryItem(a.Extension, want), items.Known{}) != nil {
		badArgs(call, "The way %q with every %q is not one for messages to come in.", a.Way, a.Every)
		return
	}
	set := s.c.Settings()
	reply := extension.DeliveryReply{Edits: []extension.DeliveryEdit{}, Ways: map[string]extension.DeliveryWay{}, Halts: []string{}, Refuses: []string{}}
	host, _ := lists.Own(set, "")
	if len(a.Folders) == 0 { // it sends nowhere any more
		if next, changed := placed("", host, a.Extension, false, want, false); changed {
			reply.Edits = append(reply.Edits, extension.DeliveryEdit{Key: lists.KeyDefaults.Name(), Value: lists.KeyDefaults.Text(next)})
		}
	}
	for _, f := range append([]string{core.EntryFolder}, set.Folders()...) {
		if _, twice := reply.Ways[f]; twice {
			continue // the entry listed among the folders
		}
		switch records.StartMode(s.c, f) {
		case modeAsks:
			reply.Halts = append(reply.Halts, f)
		case modeDenies:
			reply.Refuses = append(reply.Refuses, f)
		}
		now := lists.Effective(set, f)
		reply.Ways[f] = wayIn(f, now, a.Extension)
		sends, sent := slices.Contains(a.Folders, f), slices.Contains(a.Had, f)
		if _, own := lists.Own(set, f); !own && !sends {
			continue // it follows the host's list, and goes on doing so
		}
		if a.Had != nil && (!sends && !sent || sends && sent && a.Keep) {
			continue // nobody chose anything for it
		}
		next, changed := placed(f, now, a.Extension, sends, want, a.Keep)
		if !changed {
			continue
		}
		e := extension.DeliveryEdit{Key: lists.KeyFolder.Name(), Folder: f, Value: lists.KeyDefaults.Text(next)}
		if f == core.EntryFolder {
			e.Key, e.Folder = lists.KeyEntry.Name(), ""
		}
		reply.Edits = append(reply.Edits, e)
	}
	call.Reply(reply)
}

// deciding is the index of the item that decides for the extension's messages in the
// folder; -1 for none. Its replies are left aside: it answers what a session sent it.
func deciding(folder string, list []any, name string) int {
	return items.Read(folder, list, nil).Decides(items.Message{From: items.Sender{Extension: name}, Folder: folder})
}

// wayIn is how the extension's messages come into the folder now.
func wayIn(folder string, list []any, name string) extension.DeliveryWay {
	i := deciding(folder, list, name)
	if i < 0 {
		return extension.DeliveryWay{Way: items.Manual}
	}
	it := items.Read(folder, list, nil).Items[i]
	way := extension.DeliveryWay{Way: it.Way}
	if it.Way == items.Scheduled {
		t, _ := list[i].(map[string]any)
		timing, _ := t["timing"].(map[string]any)
		way.Every, _ = timing["every"].(string)
	}
	return way
}

// placed is the list with the extension's messages coming in as wanted, and whether it
// is another one. Each item for the extension alone is changed where it stands, its
// other fields kept; the extension is taken out of an item that names others too, which
// one of its own goes before. Where these leave some of its messages out, a new item goes
// before the first that would take them, since the first decides, into the session of
// that one. In a folder that it does not send to, and for manual where no other item
// would bring its messages in, it has none.
func placed(folder string, now []any, name string, sends bool, want extension.DeliveryWay, keep bool) (next []any, changed bool) {
	address := extension.Address(name)
	has := slices.ContainsFunc(now, func(it any) bool { names, _ := namesOnly(it, address); return names })
	if sends && (keep && has || wayIn(folder, now, name) == want) {
		return now, false
	}
	next = []any{}
	for _, it := range now {
		names, rest := namesOnly(it, address)
		if names && sends && want.Way != items.Manual {
			next = append(next, withWay(it, address, want))
		}
		if rest != nil {
			next = append(next, rest)
		}
	}
	if sends && wayIn(folder, next, name) != want {
		at, item := deciding(folder, next, name), deliveryItem(name, want)
		if at < 0 {
			at = len(next)
		} else if t, _ := next[at].(map[string]any); t["session"] != nil && want.Way != items.Manual {
			item["session"] = t["session"]
		}
		next = slices.Insert(next, at, any(item))
	}
	return next, !slices.EqualFunc(now, next, func(a, b any) bool { return lists.Text(a) == lists.Text(b) })
}

// The permission modes in which a turn of a session's own stops at a
// permission question, and in which Claude Code denies the question.
const (
	modeAsks   = "default"
	modeDenies = "dontAsk"
)

// withWay is a copy of the item, from only address, that brings what it matches in as
// way says; its other fields are kept where the way takes them.
func withWay(item any, address string, way extension.DeliveryWay) map[string]any {
	t := maps.Clone(item.(map[string]any))
	t["from"], t["way"] = address, way.Way
	delete(t, "timing")
	if way.Every != "" {
		t["timing"] = map[string]any{"every": way.Every}
	}
	if w, _ := items.WayOf(way.Way); !takes(w, "content") {
		delete(t, "content")
	}
	return t
}

func takes(w decl.DeliveryWay, field string) bool {
	_, ok := w.Takes(field)
	return ok
}
