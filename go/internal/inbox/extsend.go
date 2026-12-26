package inbox

// Messages from extensions. An installed extension whose manifest has
// messages sends through nestbox api send with the credential it was given at
// install: who it is comes from the credential, never from its own claim. It
// reaches the folders the user chose for it and their sessions, the session
// whose reply it answers, and an open session that called one of its tools.

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/store"
)

// The operations and their forms are the extension package's, which the
// command line shares.
const (
	OpAPISend     = extension.OpAPISend
	OpDelivery    = extension.OpDelivery
	OpAPIPeople   = extension.OpAPIPeople
	OpAPIProgress = extension.OpAPIProgress
)

type (
	APISendArgs   = extension.APISendArgs
	APISendReply  = extension.APISendReply
	DeliveryArgs  = extension.DeliveryArgs
	DeliveryEdit  = extension.DeliveryEdit
	DeliveryReply = extension.DeliveryReply
	DeliveryWay   = extension.DeliveryWay
)

// refusedSend is a refusal as an extension's program gets it: exit 3, or 7
// when it may try again later.
func refusedSend(r *Refusal) *api.Error {
	e := &api.Error{Code: "message_" + r.Reason, Message: r.Message, Exit: api.ExitNotAllowed}
	if r.Reason == ReasonRate || r.Reason == ReasonCapacity {
		e.Exit = extension.ExitLater
	}
	return e
}

func (m *Module) onExtensionCalled(data any) {
	c, ok := data.(core.ExtensionCalled)
	if !ok || c.Extension == "" || c.Session == "" || slices.Contains(m.called[c.Extension], c.Session) {
		return
	}
	m.called[c.Extension] = append(m.called[c.Extension], c.Session)
}

// apiSend takes an extension's message.
func (m *Module) apiSend(call *core.Call) {
	var a APISendArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	now := m.c.Now()
	src := Source{Type: SourceExtension, ID: a.From, Address: extension.Address(a.From)}
	d := Draft{Kind: KindMessage, Source: src, To: a.To, Body: a.Text, Labels: a.Labels, ReplyTo: a.ReplyTo, SourceMsgID: a.ID,
		Handling: a.Handling}
	sending, ok := extension.SendingOf(m.c.Layout(), a.From)
	if !ok || !sending.Holds(a.Credential) {
		r := &Refusal{Reason: ReasonSource, Message: fmt.Sprintf("No installed extension %q sends messages with this "+
			"credential; nothing was sent.", a.From)}
		m.refuse(d, r, now)
		call.Fail(refusedSend(r))
		return
	}
	if strings.TrimSpace(a.Text) == "" {
		badArgs(call, "A message needs text.")
		return
	}
	if a.Handling != "" && a.Handling != extension.HandlingData {
		badArgs(call, "handling: a message can only be lowered to data, information only.")
		return
	}
	if a.Person != nil {
		if sending.Inbox == nil {
			r := &Refusal{Reason: ReasonNotAllowed, Message: fmt.Sprintf("Extension %s is no inbox extension, so it cannot "+
				"write a person's message; nothing was sent.", a.From)}
			m.refuse(d, r, now)
			call.Fail(refusedSend(r))
			return
		}
		if err := extension.CheckPersonName(a.Person.Name); err != nil {
			badArgs(call, "person: name: %v.", err)
			return
		}
		d.Source = Source{Type: SourcePerson, ID: a.Person.Name, Address: extension.PersonAddress(a.Person.Name, "")}
		d.Via, d.Person = a.From, personOf(a.Person)
	}
	if a.Expires != "" {
		t, err := messaging.ParseTime(a.Expires, now, false)
		if err != nil {
			badArgs(call, "expires: %v", err)
			return
		}
		d.ExpiresAt = t
	}
	d.MayReach = func(t Target) bool {
		if slices.Contains(sending.Folders, t.Folder) {
			return true
		}
		// A session that called one of its tools hears from it while open.
		_, open := m.c.Facts().Session(t.Session)
		return t.Type == TargetSession && open && slices.Contains(m.called[a.From], t.Session)
	}
	if a.Person != nil && a.ReplyTo == "" {
		// A person writes to a folder of this host, or the inbox's rules
		// choose one.
		d.MayReach = func(t Target) bool {
			return t.Type == TargetFolder || t.Type == TargetHost || t.Type == TargetNone
		}
	}
	switch {
	case a.ReplyTo != "" && a.Person != nil:
		var orig record
		err := m.c.Tx(func(tx *store.Tx) (err error) { orig, err = get(tx, a.ReplyTo); return })
		if err != nil || orig.Target.Type != TargetPerson || orig.Via != a.From || orig.Source.Type != SourceSession {
			r := &Refusal{Reason: ReasonNotAllowed, Message: fmt.Sprintf("Message %s was not carried by extension %s, so a "+
				"person's answer cannot reply to it.", a.ReplyTo, a.From)}
			m.refuse(d, r, now)
			call.Fail(refusedSend(r))
			return
		}
		d.Kind, d.To = KindReply, orig.Source.ID
		d.MayReach = func(Target) bool { return true }
	case a.Person != nil:
	case a.ReplyTo != "":
		var orig record
		err := m.c.Tx(func(tx *store.Tx) (err error) { orig, err = get(tx, a.ReplyTo); return })
		if err != nil || orig.Target.Type != TargetExtension || orig.Target.Address != src.Address || orig.Source.Type != SourceSession {
			r := &Refusal{Reason: ReasonNotAllowed, Message: fmt.Sprintf("Message %s was not sent to extension %s, so it "+
				"cannot reply to it.", a.ReplyTo, a.From)}
			m.refuse(d, r, now)
			call.Fail(refusedSend(r))
			return
		}
		d.Kind, d.To = KindReply, orig.Source.ID
		d.MayReach = func(Target) bool { return true }
	case a.To == "" && len(sending.Folders) == 1:
		d.To = sending.Folders[0]
	case a.To == "":
		badArgs(call, "Name the folder or session with --to: %s sends to %d folders.", a.From, len(sending.Folders))
		return
	}
	out, err := m.write(d, true)
	if err != nil {
		if r, ok := err.(*Refusal); ok {
			call.Fail(refusedSend(r))
			return
		}
		call.FailErr(err)
		return
	}
	call.Reply(APISendReply{ID: out.ID, Delivery: out.Delivery, Next: out.Next, Duplicate: out.Duplicate})
}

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
func (m *Module) deliveryOp(call *core.Call) {
	var a DeliveryArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if extension.CheckName(a.Extension) != nil {
		badArgs(call, "%q is not an extension's name.", a.Extension)
		return
	}
	if !wantable(a.When, a.Every) {
		badArgs(call, "when %q with every %q is not a way for messages to come in.", a.When, a.Every)
		return
	}
	set := m.c.Settings()
	want := DeliveryWay{When: a.When, Every: a.Every}
	if want.When == "" {
		want.When = events.WhenTurn
	}
	item := deliveryItem(a.Extension, want.When, want.Every)
	reply := DeliveryReply{Into: []string{}, Covered: []string{}, Edits: []DeliveryEdit{}, Ways: map[string]DeliveryWay{},
		Halts: []string{}, Refuses: []string{}}
	for _, f := range append([]string{core.EntryFolder}, set.Folders()...) {
		if f == core.EntryFolder && len(reply.Into)+len(reply.Covered)+len(reply.Edits) > 0 {
			continue // the entry listed among the folders
		}
		switch core.StartMode(m.c, f) {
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
					reply.Ways[f] = DeliveryWay{When: when, Every: every}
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
		e := DeliveryEdit{Key: events.KeyFolder.Name(), Folder: f, Value: events.KeyDefaults.Text(next)}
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
// brings what it matches in as way says; its other fields are kept.
func withWay(item any, address string, way DeliveryWay) map[string]any {
	t := maps.Clone(item.(map[string]any))
	t["from"] = address
	delete(t, "when")
	delete(t, "every")
	if way.When != events.WhenTurn {
		t["when"] = way.When
	}
	if way.Every != "" {
		t["every"] = way.Every
	}
	return t
}

// timing is the when of a subscription item, turn when it has none, and its
// every, as written.
func timing(item any) (when, every string) {
	t, _ := item.(map[string]any)
	when, _ = t["when"].(string)
	every, _ = t["every"].(string)
	if when == "" {
		when = events.WhenTurn
	}
	return when, every
}
