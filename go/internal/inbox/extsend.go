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
	OpAPISend  = extension.OpAPISend
	OpDelivery = extension.OpDelivery
)

type (
	APISendArgs   = extension.APISendArgs
	APISendReply  = extension.APISendReply
	DeliveryArgs  = extension.DeliveryArgs
	DeliveryEdit  = extension.DeliveryEdit
	DeliveryReply = extension.DeliveryReply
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
		badArgs(call, "A message needs a text.")
		return
	}
	if a.Handling != "" && a.Handling != extension.HandlingData {
		badArgs(call, "handling: a message can only be lowered to data, information only.")
		return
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
	switch {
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
// into a folder's conversations at their next turn.
func deliveryItem(name string) map[string]any { return map[string]any{"from": extension.Address(name)} }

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
	set := m.c.Settings()
	item := deliveryItem(a.Extension)
	reply := DeliveryReply{Into: []string{}, Covered: []string{}, Edits: []DeliveryEdit{}}
	for _, f := range append([]string{core.EntryFolder}, set.Folders()...) {
		if f == core.EntryFolder && len(reply.Into)+len(reply.Covered)+len(reply.Edits) > 0 {
			continue // the entry listed among the folders
		}
		items, _, err := events.EffectiveSubscriptions(set, f, core.EntryFolder)
		if err != nil {
			continue
		}
		// The extension's items are found by their from, whatever else the
		// user gave them; one that stays is kept as it is.
		has := false
		var next []any
		for _, it := range items {
			names, rest := namesOnly(it, extension.Address(a.Extension))
			has = has || names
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
		want := slices.Contains(a.Folders, f)
		if want == has {
			continue
		}
		if want {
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
