package handover

import (
	"maps"
	"slices"

	"nestbox/internal/core/installed"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/outgoing"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// By which way an item goes, and the way over a channel.

// Handing is what a plan goes by of what the extensions have now; the room of each comes
// with Way.
func (s *Service) Handing() plan.Handing {
	h := plan.Handing{With: map[plan.Item]plan.Way{}, Room: map[string]int{}, Parallel: Parallel}
	for i, g := range s.with {
		h.With[i] = g.way
	}
	return h
}

// Way is how the message r, which is for the extension, goes to it now, and how many it may
// have at once over its channel.
func (s *Service) Way(tx *store.Tx, r stored.Record, extension string, hosts []string) (way plan.Way, room int, err error) {
	x, known := s.side.Taking(extension)
	switch {
	case !known:
		return plan.ByProgram, 0, nil
	case x.Channel:
		return plan.ByChannel, x.Room, nil
	case !slices.ContainsFunc(x.Subscribe, func(t manifest.Take) bool { return len(t.Run) == 0 }):
		return plan.ByProgram, 0, nil
	}
	is, err := outgoing.ThingOf(tx, r, extension, hosts)
	return wayOf(x, is), 0, err
}

func wayOf(x installed.Taking, is manifest.Thing) plan.Way {
	switch take, ok := manifest.TakeFor(x.Subscribe, is); {
	case x.Channel:
		return plan.ByChannel
	case !ok, len(take.Run) > 0: // one that no entry takes is found out where a program would be run
		return plan.ByProgram
	case x.Off:
		return plan.NoWay
	}
	return plan.WhenAsked
}

// carry hands an item over the channel of the extension's background service.
func (s *Service) carry(t Task, x installed.Taking) {
	s.give(t, given{way: plan.ByChannel})
	done := func(o extform.Outcome) {
		if o.Never {
			s.desk.Drop(t.Extension, t.ID)
		} else {
			s.desk.End(t.Extension, t.ID, o)
		}
		s.over(t, s.lookSoon)
	}
	if _, ok := manifest.TakeFor(x.Subscribe, t.Item.Thing(manifest.Interface)); !ok {
		done(extform.Outcome{End: extform.Refused, Reason: messaging.NoLongerTaken})
		return
	}
	if !s.side.Carry(t, done) {
		done(extform.Outcome{Never: true})
	}
}

// unheard takes what an extension says of an item that it does not have as far as this
// nestbox knows: the one before gave it, its service ended meanwhile, or it is to come again
// and did not yet. known is false while one that was tried waits, on which another word
// counted; the same word again, also on one that ended, changes nothing. An id that it was
// never given is not told from these. judged is false for an item that a program is run for:
// once that has ended nothing waits for a word any more.
func (s *Service) unheard(name, id string, o extform.Outcome) (known, judged bool, err error) {
	var t Task
	takes := false
	err = s.c.Tx(func(tx *store.Tx) error {
		var there bool
		if t, there, err = s.side.Task(tx, id); err != nil || !there || t.Extension != name {
			return err
		}
		x, ok := s.side.Taking(name)
		if !ok || !x.Channel && !x.Off && wayOf(x, t.Item.Thing(manifest.Interface)) != plan.WhenAsked {
			return nil
		}
		judged = true
		switch t.State {
		case form.StateRead:
			known = o.End == extform.Done
		case form.StateFailed:
			known = o.End == extform.Fault
		case form.StateExpired:
			takes = o.End == extform.Done
		case form.StateUnread:
			all, err := readProgress(tx)
			if err != nil {
				return err
			}
			p := all[id]
			if takes = !p.Next.After(s.c.Now()); !takes {
				known = o.End == extform.Later && p.Tries > p.Faults || o.End == extform.Fault && p.Faults > 0
			}
		}
		return nil
	})
	if err != nil {
		return true, true, err
	}
	if !takes {
		return known, judged, nil
	}
	return true, true, s.finish(t, o)
}

// asked are the items that programs asked for and have.
func (s *Service) asked(name string) []plan.Item {
	var out []plan.Item
	for i := range maps.Keys(s.with) {
		if i.Extension == name && s.with[i].way == plan.WhenAsked {
			out = append(out, i)
		}
	}
	return out
}
