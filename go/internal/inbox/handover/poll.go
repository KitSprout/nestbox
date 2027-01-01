package handover

import (
	"errors"
	"slices"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/plan"
	"nestbox/internal/logx"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/store"
)

// The items that an extension's own program asks for. Each is given again to whoever asks
// after it was given, until it is acknowledged; two that ask at the same time are not given
// the same.

// pollBytes is how much the items of one answer have together, but that one item is given
// however long it is.
const pollBytes = 4 * envelope.ChannelLineMax

// poll is one program that asks.
type poll struct {
	installed.Poll
	count int // what was given before has a lower number
	done  func([]envelope.Envelope, error)
	late  *core.Timer
}

var errUnplanned = errors.New("the inbox could not be read")

// Poll gives done the items that the extension asks for, at once or, where there are none,
// once there are, at the latest after the time that it waits.
func (s *Service) Poll(name string, asks installed.Poll, done func([]envelope.Envelope, error)) {
	s.count++
	asks.Extension = name
	p := &poll{Poll: asks, count: s.count, done: done}
	s.polls = append(s.polls, p)
	s.side.Look() // which serves it
	switch {
	case !slices.Contains(s.polls, p):
	case s.unplanned:
		s.answer(p, nil, errUnplanned)
	case p.Wait <= 0:
		s.answer(p, nil, nil)
	default:
		p.late = s.c.At(s.c.Now().Add(p.Wait), core.Act, "handover.poll", func() { s.answer(p, nil, nil) })
	}
}

func (s *Service) answer(p *poll, items []envelope.Envelope, err error) {
	s.polls = slices.DeleteFunc(s.polls, func(o *poll) bool { return o == p })
	p.late.Stop()
	p.done(items, err)
}

// serve gives those who ask what there is for them, by asked, the one who asked first first.
func (s *Service) serve(asked map[string][]string) {
	s.unplanned = asked == nil
	for _, p := range slices.Clone(s.polls) {
		if len(asked[p.Extension]) == 0 {
			continue
		}
		if p.Gone != nil && p.Gone() {
			s.answer(p, nil, nil)
			continue
		}
		if items := s.take(p, asked[p.Extension]); len(items) > 0 {
			s.answer(p, items, nil)
		}
	}
}

// overlaps says whether the item was given to another while p asked already.
func (s *Service) overlaps(p *poll, i plan.Item) bool {
	g, has := s.with[i]
	if !has || g.way != plan.WhenAsked {
		return false
	}
	now := clock.Calendar(s.c.Now())
	return g.count > p.count || !p.Began.IsZero() && !p.Began.After(g.at) && !g.at.After(now) // else the clock was set back
}

// take are the items that p is given of ids, noted as given to it.
func (s *Service) take(p *poll, ids []string) (out []envelope.Envelope) {
	var tasks []Task
	err := s.c.Tx(func(tx *store.Tx) error {
		for _, i := range s.asked(p.Extension) {
			if slices.Contains(ids, i.Message) {
				continue
			}
			if _, ok, err := s.waits(tx, i.Message); err != nil {
				return err
			} else if !ok { // it ended without a word
				delete(s.with, i)
				s.desk.Drop(i.Extension, i.Message)
			}
		}
		for _, id := range ids {
			if s.overlaps(p, plan.Item{Extension: p.Extension, Message: id}) {
				continue
			}
			if t, ok, err := s.waits(tx, id); err != nil {
				return err
			} else if ok {
				tasks = append(tasks, t)
			}
			if len(tasks) == p.Limit {
				break
			}
		}
		return nil
	})
	if err != nil {
		s.c.Log().WarnErr("inbox.handover", logx.Code(err, "db_read"), "the messages that an extension asks for could not be read", "extension", p.Extension)
		s.unplanned = true
		return nil
	}
	room := pollBytes
	for _, t := range tasks {
		line, err := envelope.Encode(t.Item.Envelope())
		if err != nil {
			_ = s.finish(t, extform.Outcome{End: extform.Fault, Reason: err.Error()})
			s.lookSoon()
			break
		}
		if room -= len(line); room < 0 && len(out) > 0 {
			break
		}
		s.count++
		s.with[t.at()] = given{way: plan.WhenAsked, at: clock.Calendar(s.c.Now()), count: s.count}
		s.desk.Give(t.Extension, t.ID, func(o extform.Outcome) error {
			err := s.finish(t, o)
			delete(s.unrecorded, t.at()) // it is with it still, and can be acknowledged again
			if err == nil {
				delete(s.with, t.at())
				s.desk.Drop(t.Extension, t.ID)
			}
			return err
		})
		out = append(out, t.Item.Envelope())
	}
	return out
}
