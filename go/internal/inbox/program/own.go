package program

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/records"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/outgoing"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/store"
)

// statusOf is how a message stands that the extension sent or brought in.
func (s *Service) statusOf(a asker, b *envelope.StatusOf) (any, error) {
	var out *envelope.Status
	err := s.c.Tx(func(tx *store.Tx) error {
		id := b.MessageID
		none := refuse(envelope.NotFound, "%s wrote no message %s", a.name, short(cmp.Or(b.MessageID, b.SourceMsgID)))
		if id == "" {
			var err error
			if id, err = stored.ByOwnID(tx, a.name, b.SourceMsgID); err != nil {
				return err
			}
			if id == "" {
				return none
			}
		}
		r, err := stored.Get(tx, id)
		if errors.Is(err, stored.ErrNoMessage) || err == nil && outgoing.Writer(r) != a.name {
			return none
		}
		if err != nil {
			return err
		}
		shown, err := s.side.Shown(tx)
		if err != nil {
			return err
		}
		is, step := shown(r)
		out = &envelope.Status{MessageID: r.ID, SourceMsgID: r.SourceMsgID, State: is.State, StateChangedAt: at(is.StateChangedAt), Next: next(step)}
		if u := is.Unclaimed; is.State == form.StateUnread && u != nil {
			out.State, out.Reason, out.StateChangedAt = manifest.StateUnclaimed, u.Reason, at(u.Since)
		}
		if r.Answered {
			answers, err := answersTo(tx, r.ID)
			if len(answers) > 0 {
				out.ReplyID = answers[len(answers)-1].ID
			}
			return err
		}
		return nil
	})
	return out, err
}

func at(t time.Time) envelope.Time { return envelope.Time{Time: t.UTC()} }

// answersTo are the answers to a message, the earliest first.
func answersTo(tx *store.Tx, id string) ([]stored.Record, error) {
	return stored.Query(tx, "m.reply_to = ? AND m.kind = ?", id, manifest.TakesReply)
}

// forIt selects the messages that are for the extension of an address and a name.
const forIt = "(m.target_type = ? AND m.target_address = ? OR m.target_type = ? AND m.target_via = ?)"

func (a asker) forIt() []any {
	return []any{parties.TargetExtension, a.address(), parties.TargetPerson, a.name}
}

// teller makes of a message what the extension is told of it, as an item tells it: of one for
// a target neither the session nor the folder that it comes from, of a new state nobody.
type teller struct {
	tx     *store.Tx
	name   string
	hosts  []string
	titles map[string]string
	shown  func(stored.Record) (stored.Record, *extform.Next)
}

func (s *Service) teller(tx *store.Tx, a asker) (*teller, error) {
	shown, err := s.side.Shown(tx)
	if err != nil {
		return nil, err
	}
	_, titles := records.SessionNames(s.c, tx)
	return &teller{tx, a.name, records.Hosts(s.c, tx), titles, shown}, nil
}

func (t *teller) about(r stored.Record) (envelope.About, outgoing.Item, error) {
	var orig *stored.Record
	if r.ReplyTo != "" {
		o, err := stored.Get(t.tx, r.ReplyTo)
		if err == nil {
			orig = &o
		} else if !errors.Is(err, stored.ErrNoMessage) {
			return envelope.About{}, outgoing.Item{}, err
		}
	}
	it := outgoing.Of(r, orig, t.name, t.hosts, t.titles)
	is, step := t.shown(r)
	out := envelope.About{ID: r.ID, Kind: it.Kind, State: stateOf(is), StateChangedAt: at(is.StateChangedAt), CreatedAt: it.CreatedAt, From: it.From, FromTitle: it.FromTitle,
		Title: it.Title, To: it.To, Labels: it.Labels, ExpiresAt: it.ExpiresAt, ReplyTo: it.ReplyTo, SourceMsgID: it.SourceMsgID}
	if !r.HasEnded() {
		out.Next = next(step)
	}
	return out, it, nil
}

// stateOf is the word for the state of a message that is for the extension: that nobody has
// one is for those of sessions.
func stateOf(r stored.Record) string {
	if r.State == form.StateUnread {
		return form.StateUnread
	}
	return r.Shown()
}

// whole is a message whole.
func (t *teller) whole(r stored.Record) (*envelope.InboxMessage, error) {
	about, it, err := t.about(r)
	if err != nil {
		return nil, err
	}
	out := &envelope.InboxMessage{Message: envelope.Message{About: about, Text: it.Text, Event: it.Event}}
	answers, err := answersTo(t.tx, r.ID)
	for _, x := range answers {
		out.Message.Replies = append(out.Message.Replies, envelope.ReplyID{ID: x.ID})
	}
	return out, err
}

// excerptMax is how many characters of a text a list gives.
const excerptMax = stored.TextChars

// list lists the messages that are for the extension, in the order of the inbox's list: the
// oldest first, and with the ended ones the newest first.
func (s *Service) list(a asker, b *envelope.InboxList) (any, error) {
	out := &envelope.InboxListed{}
	limit := 0 // those that wait are all listed
	if b.All || b.State != "" && b.State != form.StateUnread && b.State != form.StateFailed {
		limit = coredecl.ListRows
	}
	if b.Limit != nil {
		limit = *b.Limit
	}
	now := s.c.Now()
	err := s.c.Tx(func(tx *store.Tx) error {
		states := []string{form.StateUnread, form.StateFailed}
		switch {
		case b.State == form.ShownAnswered:
			states = []string{form.StateRead}
		case b.State != "":
			states = []string{b.State}
		case b.All:
			states = []string{form.StateUnread, form.StateRead, form.StateExpired, form.StateFailed}
		}
		where, args := tables.InStates(states...)
		where += tables.Listed + " AND " + forIt
		args = append(args, a.forIt()...)
		for _, x := range []struct {
			of  *envelope.Ago
			cmp string
		}{{b.Since, ">="}, {b.Until, "<="}} {
			if x.of != nil {
				t := x.of.At.Time
				if t.IsZero() {
					t = now.Add(-time.Duration(x.of.Before))
				}
				where += " AND m.created_at " + x.cmp + " ?"
				args = append(args, tables.MS(t))
			}
		}
		list, err := stored.Query(tx, where, args...)
		if err != nil {
			return err
		}
		t, err := s.teller(tx, a)
		if err != nil {
			return err
		}
		for _, r := range slices.Backward(list) { // the newest first
			about, it, err := t.about(r)
			switch {
			case err != nil:
				return err
			case b.State != "" && about.State != b.State:
				continue
			case b.From != "" && (about.From == "" || !slices.Contains(it.Senders, b.From)): // whom it is not told of, it cannot ask for
				continue
			}
			if out.Total++; limit > 0 && len(out.Rows) == limit {
				out.Truncated = true
				continue
			}
			out.Rows = append(out.Rows, envelope.Row{About: about, Excerpt: form.FirstWords(it.Text, excerptMax)})
		}
		if !b.All {
			slices.Reverse(out.Rows)
		}
		return nil
	})
	return out, err
}

// read gives a message whole, which changes nothing of it.
func (s *Service) read(a asker, b *envelope.InboxOne) (any, error) {
	return s.whole(a, b.MessageID, func(*store.Tx, *stored.Record) error { return nil })
}

// whole gives a message that is for the extension once do did something with it.
func (s *Service) whole(a asker, id string, do func(tx *store.Tx, r *stored.Record) error) (out *envelope.InboxMessage, err error) {
	err = s.c.Tx(func(tx *store.Tx) error {
		r, why, err := mine(tx, a, id)
		if err != nil {
			return err
		}
		if why != nil {
			return why
		}
		if err := do(tx, &r); err != nil {
			return err
		}
		t, err := s.teller(tx, a)
		if err != nil {
			return err
		}
		out, err = t.whole(r)
		return err
	})
	return out, err
}

// claim takes a message, so that it is not handed over, and gives it whole.
func (s *Service) claim(a asker, b *envelope.InboxOne) (any, error) {
	var was *stored.Record
	out, err := s.whole(a, b.MessageID, func(tx *store.Tx, r *stored.Record) error {
		switch r.State {
		case form.StateRead: // by the first of two requests, or handed over: it has it
			return nil
		case form.StateUnread:
		default:
			return refuse(envelope.NotAllowed, "%s is %s, so it cannot be claimed", r.ID, r.State)
		}
		before := *r
		was = &before
		r.SetState(form.StateRead, a.address(), s.c.Now(), "claimed")
		return s.side.Ends(tx, *r, a.name)
	})
	if err == nil && was != nil {
		s.side.Settled(*was)
	}
	return out, err
}

// mark marks a message read, so that it is not handed over, or unread, so that it is, anew.
func (s *Service) mark(a asker, request string, b *envelope.InboxMark) (any, error) {
	var was *stored.Record
	err := s.c.Tx(func(tx *store.Tx) error {
		r, why, err := mine(tx, a, b.MessageID)
		switch {
		case err != nil:
			return err
		case why != nil:
			return why
		case did(r, a, request): // its answer was lost: marked unread twice it would be handed over twice
			return nil
		case r.State == form.StateExpired:
			return refuse(envelope.NotAllowed, "%s expired, so it cannot be marked", r.ID)
		case r.State == b.State:
			return nil
		}
		if b.State == form.StateUnread {
			over, err := outgoing.Over(context.Background(), tx, s.c.Events(), r)
			if err != nil {
				return err
			}
			if over {
				return refuse(envelope.NotAllowed, "%s tells %s of an event that has ended since, so it is not handed over again", r.ID, a.name)
			}
		}
		before := r
		was = &before
		now := s.c.Now()
		r.SetState(b.State, a.address(), now, "")
		r.Steps[len(r.Steps)-1].Request = request
		if b.State == form.StateRead {
			return s.side.Ends(tx, r, a.name)
		}
		own := r.ExpiresAt
		if own != nil && !own.Before(r.CreatedAt.Add(outgoing.Expiry)) {
			own = nil // the week was nestbox's, and begins anew
		}
		r.ExpiresAt = outgoing.LastDay(own, now)
		return s.side.Anew(tx, r, a.name)
	})
	if err == nil && was != nil {
		s.side.Settled(*was)
	}
	return &envelope.InboxMarked{MessageID: b.MessageID, State: b.State}, err
}

// reassign gives a message to a folder or a session that the extension may write to.
func (s *Service) reassign(a asker, request string, b *envelope.InboxReassign) (any, error) {
	to, why, err := s.reach(a, b.To)
	if err != nil {
		return nil, err
	}
	var out Written
	var was *stored.Record
	err = s.c.Tx(func(tx *store.Tx) error {
		if r, err := stored.Get(tx, b.MessageID); err == nil && did(r, a, request) {
			out, err = s.side.Standing(tx, r.ID)
			return err // its answer was lost, and it is somebody else's by now
		}
		r, none, err := mine(tx, a, b.MessageID)
		switch {
		case err != nil:
			return err
		case none != nil:
			return none
		case why != nil:
			return why
		case r.Kind == manifest.TakesEvent:
			return refuse(envelope.NotAllowed, "%s tells %s of an event; it is handed to no other", r.ID, a.name)
		case r.Kind == manifest.TakesState || r.Source.Type == parties.SourceNestbox:
			return refuse(envelope.NotAllowed, "%s tells %s of a message of its own; it is handed to no other", r.ID, a.name)
		case r.State == form.StateExpired:
			return refuse(envelope.NotAllowed, "%s expired, so it cannot be reassigned", r.ID)
		}
		was = &r
		out, err = s.side.HandOver(tx, r, to, a.address(), request)
		return err
	})
	if err == nil && was != nil {
		s.side.Settled(*was)
	}
	return &envelope.InboxSent{MessageID: out.ID, Delivery: out.Delivery, Next: next(out.Next)}, err
}

// did says whether the very same request of the extension was carried out on the message.
func did(r stored.Record, a asker, request string) bool {
	return slices.ContainsFunc(r.Steps, func(st form.Step) bool {
		return st.By == a.address() && st.Request == request
	})
}

// reply answers a message, as a send with reply_to does.
func (s *Service) reply(a asker, request string, b *envelope.InboxReply) (any, error) {
	send := envelope.Send{ReplyTo: b.MessageID, Title: b.Title, Text: b.Text}
	of, err := s.send(a, request, send)
	if err != nil {
		return nil, err
	}
	out := of.(*envelope.Sent)
	return &envelope.InboxSent{MessageID: out.MessageID, Delivery: out.Delivery, Next: out.Next}, nil
}
