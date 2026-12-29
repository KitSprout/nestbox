package inbox

// The inbox as the messaging tools see it: the write path and the records of
// messages, in the messaging package's own terms.

import (
	"errors"
	"slices"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/store"
)

// host is the messaging package's view of the module.
type inboxSide struct{ m *Module }

func (h inboxSide) Sender(call *core.Call) (messaging.Sender, error) {
	s, err := h.m.SourceOf(call)
	return messaging.Sender{ID: s.ID, Address: s.Address, Folder: s.Folder}, err
}

// Send writes a message, or a reply when it names the message replied to.
func (h inboxSide) Send(o messaging.Out) (messaging.Sent, error) {
	d := Draft{Source: Source{Type: SourceSession, ID: o.From.ID, Address: o.From.Address, Folder: o.From.Folder},
		To: o.To, Body: o.Body, Labels: o.Labels, ExpiresAt: o.Expires, ReplyTo: o.ReplyTo}
	write := h.m.Write
	switch {
	case o.ReplyTo != "" && o.Outside:
		write = h.m.WriteScopedReply
	case o.ReplyTo != "":
		write = h.m.WriteReply
	}
	r, err := write(d)
	return messaging.Sent{ID: r.ID, Delivery: r.Delivery, Next: r.Next, NotSupported: r.NotSupported}, err
}

// SendAll writes one message to each target, or none.
func (h inboxSide) SendAll(outs []messaging.Out) ([]messaging.Sent, error) {
	ds := make([]Draft, len(outs))
	for i, o := range outs {
		ds[i] = Draft{Source: Source{Type: SourceSession, ID: o.From.ID, Address: o.From.Address, Folder: o.From.Folder},
			To: o.To, Body: o.Body, Labels: o.Labels, ExpiresAt: o.Expires}
	}
	rs, err := h.m.WriteAll(ds)
	if err != nil {
		return nil, err
	}
	out := make([]messaging.Sent, len(rs))
	for i, r := range rs {
		out[i] = messaging.Sent{ID: r.ID, Delivery: r.Delivery, Next: r.Next, NotSupported: r.NotSupported}
	}
	return out, nil
}

func (h inboxSide) Lookup(id string) (messaging.Entry, error) {
	var e messaging.Entry
	err := h.m.c.Tx(func(tx *store.Tx) error {
		r, err := get(tx, id)
		if err == nil {
			e, err = entryOf(h.m.c, tx, r)
		}
		return err
	})
	if errors.Is(err, errNoMessage) {
		return e, messaging.ErrNone
	}
	return e, err
}

func (h inboxSide) SentBy(session string, since time.Time, limit int) ([]messaging.Entry, error) {
	var out []messaging.Entry
	err := h.m.c.Tx(func(tx *store.Tx) error {
		rs, err := query(tx, "m.source_type = ? AND m.created_at >= ? AND (m.source_id = ? OR m.source_address = '' AND ? || '/' || m.source_folder = ?)",
			SourceSession, tables.MS(since), session, h.m.c.Host(), session)
		if err != nil {
			return err
		}
		for _, r := range slices.Backward(rs) {
			e, err := entryOf(h.m.c, tx, r)
			if err != nil || len(out) == limit {
				return err
			}
			if e.SenderID == session {
				out = append(out, e)
			}
		}
		return nil
	})
	return out, err
}

// entryOf is a record as the messaging tools read it, with the replies
// linked to it.
func entryOf(c core.Core, tx *store.Tx, r record) (messaging.Entry, error) {
	e := messaging.Entry{ID: r.ID, Kind: r.Kind, State: r.State, From: form.FromText(r.Message), To: form.ToText(r.Message),
		CreatedAt: r.CreatedAt, TargetType: r.Target.Type, TargetFolder: r.Target.Folder, TargetSession: r.Target.Session,
		ReadBy: r.ReadBy, ClaimedBy: r.ClaimedBy, TargetRemoved: r.TargetRemoved, Remote: r.Remote}
	addresses := core.SessionAddresses(c, tx)
	e.Addresses = Row{Status: r.Status}.WithAddresses(addresses).SessionAddresses
	if r.Target.Type == TargetSession && r.Target.Address == "" { // opened by hand (forSession)
		e.TargetType = TargetFolder
	}
	switch r.Source.Type {
	case SourceSession:
		e.SenderID = r.Source.ID
		if r.Source.Address == "" && r.Source.Folder != "" && addresses[r.Source.ID] == "" { // opened by hand, as an earlier version kept it
			e.SenderID = c.Host() + "/" + r.Source.Folder
		}
	case SourceExtension, SourcePerson:
		e.SenderID = r.Source.Address
	}
	for _, s := range r.Steps {
		if s.What == stepState && s.State == StateSkipped && strings.HasPrefix(s.Note, noteOtherHost) {
			e.NotSupported = true
		}
		if r.State == StateFailed && s.What == stepState && s.State == StateFailed {
			e.Reason = s.Note
		}
	}
	replies, err := query(tx, "m.reply_to = ? AND m.kind = ?", r.ID, KindReply)
	for _, rep := range replies {
		e.Replies = append(e.Replies, rep.ID)
	}
	return e, err
}
