package inbox

// Messages from extensions. An installed extension whose manifest has
// messages sends through nestbox api send with the credential it was given at
// install: who it is comes from the credential, never from its own claim. It
// reaches the folders the user chose for it and their sessions, the session
// whose reply it answers, and an open session that called one of its tools.

import (
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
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
	c, ok := data.(installed.Called)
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
	call.Later()
	core.Extensions(m.c).Fresh(a.From, func() { m.apiSendKnown(call, a) })
}

// apiSendKnown takes the message once the extension that sends it was read again.
func (m *Module) apiSendKnown(call *core.Call, a APISendArgs) {
	now := m.c.Now()
	src := Source{Type: SourceExtension, ID: a.From, Address: extension.Address(a.From)}
	d := Draft{Kind: KindMessage, Source: src, To: a.To, Body: a.Text, Labels: a.Labels, ReplyTo: a.ReplyTo, SourceMsgID: a.ID,
		Handling: a.Handling}
	sending, ok := core.Extensions(m.c).Sending(a.From)
	if !ok || !sending.Holds(a.Credential) {
		r := &Refusal{Reason: ReasonSource, Message: fmt.Sprintf("No installed extension %q sends messages with this "+
			"credential; nothing was sent.", a.From)}
		m.refuse(d, r, now)
		call.Fail(refusedSend(r))
		return
	}
	if why := core.Extensions(m.c).Silent(a.From); why != "" {
		r := &Refusal{Reason: ReasonNotAllowed, Message: fmt.Sprintf("Extension %s cannot send now: %s; nothing was sent.", a.From, why)}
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
		if err := manifest.CheckPersonName(a.Person.Name); err != nil {
			badArgs(call, "person: name: %v.", err)
			return
		}
		d.Source = Source{Type: SourcePerson, ID: a.Person.Name, Address: manifest.PersonAddress(a.Person.Name, "")}
		d.Via, d.Person = a.From, extapi.PersonOf(a.Person)
	}
	if a.Expires != "" {
		t, err := textfmt.ReadTimeAhead(a.Expires, now, nil)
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
