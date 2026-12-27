package extapi

import (
	"maps"
	"slices"

	"nestbox/internal/core"
	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
)

// wordMessages is the short subscription word for every message sent to a
// folder, as the inbox takes it.
const wordMessages = "messages"

// deliveryItem is the subscription item that brings an extension's messages
// into a folder's conversations as when and every say: at their next turn
// when is "" or turn.
func deliveryItem(name, when, every string) map[string]any {
	item := map[string]any{"from": extension.Address(name)}
	if when != "" && when != events.WhenTurn {
		item["when"] = when
	}
	if every != "" {
		item["every"] = every
	}
	return item
}

// namesOnly says whether a subscription item's from names address, and gives
// the item without it: nil when it named nothing else.
func namesOnly(item any, address string) (names bool, without any) {
	t, ok := item.(map[string]any)
	if !ok {
		return false, item
	}
	switch from := t["from"].(type) {
	case string:
		return from == address, nil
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

// deliveryOp answers where an extension's messages come in and which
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
	if !wantable(a.When, a.Every) {
		badArgs(call, "when %q with every %q is not a way for messages to come in.", a.When, a.Every)
		return
	}
	set := s.c.Settings()
	want := extension.DeliveryWay{When: a.When, Every: a.Every}
	if want.When == "" {
		want.When = events.WhenTurn
	}
	item := deliveryItem(a.Extension, want.When, want.Every)
	reply := extension.DeliveryReply{Into: []string{}, Covered: []string{}, Edits: []extension.DeliveryEdit{}, Ways: map[string]extension.DeliveryWay{},
		Halts: []string{}, Refuses: []string{}}
	for _, f := range append([]string{core.EntryFolder}, set.Folders()...) {
		if f == core.EntryFolder && len(reply.Into)+len(reply.Covered)+len(reply.Edits) > 0 {
			continue // the entry listed among the folders
		}
		switch core.StartMode(s.c, f) {
		case modeAsks:
			reply.Halts = append(reply.Halts, f)
		case modeDenies:
			reply.Refuses = append(reply.Refuses, f)
		}
		items, _, err := events.EffectiveSubscriptions(set, f, core.EntryFolder)
		if err != nil {
			continue
		}
		// The extension's items are found by their from, whatever else the
		// user gave them. One that brings the messages in another way than
		// asked takes the way asked, its other fields kept; the extension is
		// taken out of one that names others too, and comes back in a copy.
		has, fits := false, true
		var next, moved []any
		for _, it := range items {
			names, rest := namesOnly(it, extension.Address(a.Extension))
			if names {
				when, every := timing(it)
				if !has {
					reply.Ways[f] = extension.DeliveryWay{When: when, Every: every}
				}
				has = true
				fits = fits && (a.Keep || when == want.When && every == want.Every)
				moved = append(moved, withWay(it, extension.Address(a.Extension), want))
			}
			if !names || rest != nil {
				next = append(next, rest)
			}
		}
		if has {
			reply.Into = append(reply.Into, f)
		}
		if slices.ContainsFunc(items, func(it any) bool { return it == wordMessages }) {
			reply.Covered = append(reply.Covered, f)
		}
		wanted := slices.Contains(a.Folders, f)
		if wanted == has && (!wanted || fits) {
			continue
		}
		switch {
		case wanted && has:
			next = append(next, moved...)
		case wanted:
			next = append(next, item)
		}
		e := extension.DeliveryEdit{Key: events.KeyFolder.Name(), Folder: f, Value: events.KeyDefaults.Text(next)}
		if f == core.EntryFolder {
			e.Key, e.Folder = events.KeyEntry.Name(), ""
		}
		reply.Edits = append(reply.Edits, e)
	}
	call.Reply(reply)
}

// The permission modes in which a turn of a session's own stops at a
// permission question, and in which Claude Code denies the question.
const (
	modeAsks   = "default"
	modeDenies = "dontAsk"
)

// wantable says whether when and every, as the delivery question takes
// them, ask for a way messages come in.
func wantable(when, every string) bool {
	switch when {
	case "", events.WhenTurn:
		return every == ""
	case events.WhenAuto, events.WhenAsk:
		return every == "" || events.ValidEvery(every)
	}
	return false
}

// withWay is a copy of the subscription table item, from only address, that
// brings what it matches in as way says; its other fields are kept, but for
// the word that has it give a notice alone.
func withWay(item any, address string, way extension.DeliveryWay) map[string]any {
	t := maps.Clone(item.(map[string]any))
	t["from"] = address
	delete(t, "when")
	delete(t, "every")
	if t["do"] == events.DoNotice {
		delete(t, "do")
	}
	if way.When != events.WhenTurn {
		t["when"] = way.When
	}
	if way.Every != "" {
		t["every"] = way.Every
	}
	return t
}

// timing is the when of a subscription item, turn when it has none, and its
// every, as written; notice, whatever its when, for an item that gives only
// a notice line, which brings no message in.
func timing(item any) (when, every string) {
	t, _ := item.(map[string]any)
	if t["do"] == events.DoNotice {
		return events.DoNotice, ""
	}
	when, _ = t["when"].(string)
	every, _ = t["every"].(string)
	if when == "" {
		when = events.WhenTurn
	}
	return when, every
}
