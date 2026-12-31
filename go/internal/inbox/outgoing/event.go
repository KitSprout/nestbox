package outgoing

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"nestbox/internal/core/installed"
	"nestbox/internal/events"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// HandOut writes an item for each extension that is given what is due of nestbox's events,
// their openings and their ends, and marks it as handed out in the same transaction, also what
// nobody asks for: an extension that is added later is given nothing of before. running are the
// items that are with an extension, by its name. changed says that an item was written or
// deleted, and known is false while it cannot be said which extensions there are: then nothing
// is marked, and it has to be asked again.
func HandOut(ctx context.Context, tx *store.Tx, now time.Time, ev *events.Store, x installed.Known, running map[string]string) (changed, known bool, err error) {
	due, err := ev.Due(ctx, tx)
	if err != nil || len(due) == 0 {
		return false, true, err
	}
	if !x.Read() {
		return false, false, nil
	}
	for _, v := range x.Versions() {
		s, ok := x.Sending(v.Name)
		if !ok {
			continue
		}
		for _, d := range due {
			state := manifest.StateOpen
			switch {
			case d.End && d.Opening && s.GivenEvent(d.Code, manifest.StateOpen):
				continue // it ended before the extension was told that it had opened
			case d.End:
				state = manifest.StateClosed
			}
			if !s.GivenEvent(d.Code, state) {
				continue
			}
			if err := stored.Insert(tx, eventItem(now, d.Event, state, v.Name)); err != nil {
				return false, true, err
			}
			changed = true
		}
	}
	if err := ev.HandedOut(ctx, tx, due); err != nil {
		return false, true, err
	}
	if !slices.ContainsFunc(due, func(d events.Due) bool { return d.End }) {
		return changed, true, nil
	}
	dropped, err := DropEnded(ctx, tx, ev, running)
	return changed || dropped, true, err
}

// DropEnded deletes the opening of an event that has ended while the opening still waits for
// its extension, and with it the end, which tells of nothing that the extension knows. What is
// with the extension just now is left: it may take it.
func DropEnded(ctx context.Context, tx *store.Tx, ev *events.Store, running map[string]string) (dropped bool, err error) {
	list, err := waitingEvents(tx)
	if err != nil {
		return false, err
	}
	var ids []int64
	for _, w := range list {
		if w.about.State == manifest.StateOpen {
			ids = append(ids, w.event)
		}
	}
	over, err := ev.Over(ctx, tx, ids)
	if err != nil {
		return false, err
	}
	for _, w := range list {
		if w.about.State != manifest.StateOpen || !over[w.event] || w.with(running) { // another extension's can wait
			continue
		}
		for _, o := range list {
			if o.extension == w.extension && o.event == w.event {
				if err := tables.Remove(tx, o.id); err != nil {
					return false, err
				}
				dropped = true
			}
		}
	}
	return dropped, nil
}

// Over says whether the message tells an extension that an event opened which has ended since.
func Over(ctx context.Context, tx *store.Tx, ev *events.Store, r stored.Record) (bool, error) {
	e := eventOf(r)
	if r.Kind != manifest.TakesEvent || !Is(r.Target) || e == nil || e.State != manifest.StateOpen {
		return false, nil
	}
	id, _ := events.ID(e.ID)
	over, err := ev.Over(ctx, tx, []int64{id})
	return over[id], err
}

// DropNotGiven deletes the events that wait for an extension which is not given them any more:
// the user turned them off, or no entry that was agreed to takes them.
func DropNotGiven(tx *store.Tx, x installed.Known) error {
	list, err := waitingEvents(tx)
	if err != nil {
		return err
	}
	for _, w := range list {
		// Of a manifest that this version does not serve nothing can be said yet.
		if s, ok := x.Sending(w.extension); ok && s.Interface > 0 && s.Interface <= manifest.Interface && !s.GivenEvent(w.about.Code, w.about.State) {
			if err := tables.Remove(tx, w.id); err != nil {
				return err
			}
		}
	}
	return nil
}

// waitingEvent is an item of the kind event that its extension has not taken yet.
type waitingEvent struct {
	id, extension string
	event         int64
	about         envelope.Event
}

func (w waitingEvent) with(running map[string]string) bool { return running[w.extension] == w.id }

func waitingEvents(tx *store.Tx) (out []waitingEvent, err error) {
	list, err := stored.Query(tx, "h.state = ? AND m.kind = ? AND m.target_type = ?", form.StateUnread, manifest.TakesEvent, parties.TargetExtension)
	if err != nil {
		return nil, err
	}
	for _, r := range list {
		w := waitingEvent{id: r.ID}
		w.extension, _ = extform.Named(r.Target.Address)
		if e := eventOf(r); e != nil {
			w.about = *e
			w.event, _ = events.ID(e.ID)
		}
		out = append(out, w)
	}
	return out, nil
}

// eventOf is the event that an item is about; nil where it does not read.
func eventOf(r stored.Record) *envelope.Event {
	var e envelope.Event
	if json.Unmarshal(r.Event, &e) != nil {
		return nil
	}
	return &e
}

// eventItem is the item that tells the extension that the event opened, or that it ended.
func eventItem(now time.Time, ev events.Event, state, extension string) stored.Record {
	about := envelope.Event{ID: events.Name(ev.ID), Code: ev.Code, Folder: ev.Folder, State: state, CreatedAt: envelope.Time{Time: ev.Started.UTC()}}
	if state == manifest.StateClosed {
		about.ClosedAt = &envelope.Time{Time: ev.Ended.UTC()}
	}
	b, _ := json.Marshal(about) // times and texts always encode
	r := forExtension(now, extension, manifest.TakesEvent, eventText(ev, state))
	r.Event = b
	return r
}

// eventText is an event in a sentence that stands on its own: where, and what happened, or that
// it is over and since when it had been open.
func eventText(ev events.Event, state string) string {
	where := ev.Host
	if ev.Folder != "" {
		where += ", folder " + ev.Folder
	}
	if state == manifest.StateClosed {
		return where + ": ended (" + ev.Brief + "). It had been open since " + textfmt.Time(ev.Started, time.Local) + "."
	}
	return where + ": " + ev.Text()
}

// forExtension is an item of nestbox's own for the extension, as it is written.
func forExtension(now time.Time, extension, kind, text string) stored.Record {
	r := stored.Record{Message: form.Message{Schema: 1, ID: "msg-" + logx.NewCID(now), Kind: kind, Source: form.Source{Type: parties.SourceNestbox},
		Target: form.Target{Type: parties.TargetExtension, Address: extform.Address(extension)}, CreatedAt: now, Body: text, ExpiresAt: LastDay(nil, now)}}
	r.State, r.StateChangedAt, r.UnreadSince = form.StateUnread, now, now
	r.Step(form.Step{At: now, What: form.StepWritten, By: "nestbox", State: form.StateUnread})
	return r
}

// Own says whether an item of the kind is nestbox's own word to an extension, which nobody wrote:
// it is deleted, and does not fail, where the extension is not given it any more.
func Own(kind string) bool {
	return slices.Contains([]string{manifest.TakesState, manifest.TakesEvent}, kind)
}
