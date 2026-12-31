package inbox

// The inbox as the messaging tools see it: the write path and the records of
// messages, in the messaging package's own terms.

import (
	"errors"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/outgoing"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/reading"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/store"
)

// host is the messaging package's view of the module.
type inboxSide struct{ m *Module }

func (h inboxSide) Sender(call *core.Call) (messaging.Sender, error) {
	s, err := h.m.SourceOf(call)
	return messaging.Sender{ID: s.ID, Address: s.Address, Folder: s.Folder, Hand: s.Type == SourceFolder}, err
}

func sourceOf(s messaging.Sender) Source {
	src := Source{Type: SourceSession, ID: s.ID, Address: s.Address, Folder: s.Folder}
	if s.Hand {
		src.Type = SourceFolder
	}
	return src
}

// Send writes a message, or a reply when it names the message replied to.
func (h inboxSide) Send(o messaging.Out) (messaging.Sent, error) {
	d := Draft{Source: sourceOf(o.From),
		To: o.To, Title: o.Title, Body: o.Body, Labels: o.Labels, ExpiresAt: o.Expires, ReplyTo: o.ReplyTo}
	write := h.m.Write
	switch {
	case o.ReplyTo != "" && o.Outside:
		write = h.m.WriteScopedReply
	case o.ReplyTo != "":
		write = h.m.WriteReply
	}
	r, err := write(d)
	return messaging.Sent{ID: r.ID, Delivery: r.Delivery, Next: r.Next, ReplyNext: r.ReplyNext, NotSupported: r.NotSupported}, err
}

// SendAll writes one message to each target, or none.
func (h inboxSide) SendAll(outs []messaging.Out) ([]messaging.Sent, error) {
	ds := make([]Draft, len(outs))
	for i, o := range outs {
		ds[i] = Draft{Source: sourceOf(o.From),
			To: o.To, Title: o.Title, Body: o.Body, Labels: o.Labels, ExpiresAt: o.Expires}
	}
	rs, err := h.m.WriteAll(ds)
	if err != nil {
		return nil, err
	}
	out := make([]messaging.Sent, len(rs))
	for i, r := range rs {
		out[i] = messaging.Sent{ID: r.ID, Delivery: r.Delivery, Next: r.Next, ReplyNext: r.ReplyNext, NotSupported: r.NotSupported}
	}
	return out, nil
}

func (h inboxSide) Lookup(id string) (messaging.Entry, error) {
	var e messaging.Entry
	err := h.m.c.Tx(func(tx *store.Tx) error {
		r, err := h.m.getShown(tx, id)
		if err == nil {
			var decided map[string]plan.Decision
			var v *view
			if decided, v, err = h.m.decisions(tx); err == nil {
				e, err = entryOf(h.m.c, tx, r, v, decided)
			}
		}
		return err
	})
	switch {
	case errors.Is(err, stored.ErrNoMessage):
		return e, messaging.ErrNone
	case errors.Is(err, errOtherAccount):
		return e, &api.Error{Code: api.CodeNotFound, Exit: api.ExitError, Message: otherAccount(id)}
	}
	return e, err
}

func (h inboxSide) SentBy(session string, since time.Time, limit int) (out []messaging.Entry, total int, _ error) {
	err := h.m.c.Tx(func(tx *store.Tx) error {
		rs, err := stored.Query(tx, "m.source_type IN (?, ?) AND m.created_at >= ? AND m.source_id = ?", SourceSession, SourceFolder, tables.MS(since), session)
		if err != nil {
			return err
		}
		decided, v, err := h.m.decisions(tx)
		if err != nil {
			return err
		}
		rs = h.m.ofAccount(rs)
		total = len(rs)
		for _, r := range slices.Backward(rs) {
			if len(out) == limit {
				return nil
			}
			e, err := entryOf(h.m.c, tx, r, v, decided)
			if err != nil {
				return err
			}
			out = append(out, e)
		}
		return nil
	})
	return out, total, err
}

// notSupported says whether a message is for another host, which its history has:
// it is kept and not carried.
func notSupported(steps []Step) bool {
	return slices.ContainsFunc(steps, func(s Step) bool { return s.What == stepState && strings.HasPrefix(s.Note, noteOtherHost) })
}

// entryOf is a record as the messaging tools read it, with the replies
// linked to it.
func entryOf(c core.Core, tx *store.Tx, r stored.Record, v *view, decided map[string]plan.Decision) (messaging.Entry, error) {
	d, ok := decided[r.ID]
	target := r.Target.Session
	r = v.Shown(r, d)
	e := messaging.Entry{ID: r.ID, Kind: r.Kind, State: r.Shown(), From: form.FromText(r.Message), To: form.ToText(r.Message),
		CreatedAt: r.CreatedAt, TargetType: r.Target.Type, TargetFolder: r.Target.Folder, TargetSession: target, Title: r.Title, Excerpt: form.FirstWords(r.Body, stored.TextChars), ChangedAt: r.StateChangedAt, Next: reading.NextOf(d, ok),
		Session: r.Session, Unclaimed: r.Unclaimed, TargetRemoved: r.TargetRemoved, Remote: r.Remote}
	if row := stored.RowOf(r); r.State == StateUnread {
		e.For = row.Session
	}
	for _, l := range r.Looked {
		e.Looked = append(e.Looked, l.Session)
	}
	e.Addresses = Row{Status: r.Status}.WithAddresses(records.SessionAddresses(c, tx)).SessionAddresses
	switch r.Source.Type {
	case SourceSession, SourceFolder:
		e.SenderID = r.Source.ID
	case SourceExtension, SourcePerson:
		e.SenderID, e.Extension = r.Source.Address, outgoing.Writer(r)
	}
	e.NotSupported = notSupported(r.Steps)
	for _, s := range r.Steps {
		if r.State == StateFailed && s.What == stepState && s.State == StateFailed {
			e.Reason = messaging.FailedCode(s.Note)
		}
	}
	replies, err := stored.Query(tx, "m.reply_to = ? AND m.kind = ?", r.ID, KindReply)
	for _, rep := range replies {
		e.Replies = append(e.Replies, rep.ID)
	}
	return e, err
}
