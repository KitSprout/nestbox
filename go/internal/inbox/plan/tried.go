package plan

import (
	"strconv"
	"time"
)

// What was begun for a message is not begun again and again. A turn that nestbox begins
// spends usage and reads the session's whole context, so whatever leads to the same line
// once more, two places here that do not agree on what waits among it, has to end by
// itself: the second one comes no sooner than Waits.Retry after the first, each further one
// after four times as long, and none once that is as long as Waits.PassOver. Whoever stores
// what became of a line takes a try back where it was none in vain.

// tryOf names what was tried: a line of a kind to a session, or with "" a new session.
type tryOf struct {
	kind          Kind
	what, session string
}

// held says that nothing of the kind is begun for the message now, and until when, zero for
// not again by itself.
func (p *Planner) held(kind Kind, what, session string) (is bool, until time.Time) {
	t := p.tried[tryOf{kind, what, session}]
	if t.Times == 0 {
		return false, time.Time{}
	}
	wait := p.in.Waits.Retry
	for range t.Times - 1 {
		if wait *= 4; wait >= p.in.Waits.PassOver {
			return true, time.Time{}
		}
	}
	if t.At.After(p.in.Now) { // the clock was set back since; the next one has the time of now
		return false, time.Time{}
	}
	until = t.At.Add(wait)
	return until.After(p.in.Now), until
}

// Over says that a try does not count any more. A notice of its own accord comes again
// after hours or days, which is no trying in vain: it is one only where it comes back about
// as soon as it may.
func (t Tried) Over(now time.Time, retry time.Duration) bool {
	if t.Kind != KindNotice {
		return false
	}
	wait := retry
	for range min(t.Times, 10) {
		wait *= 4
	}
	return now.Sub(t.At) > wait
}

// Tries are what a line is a try of: the messages, of a scheduled notice the time that it is
// for, each of which is another one, and of any other what it tells of.
func (l Line) Tries() []string {
	if l.Kind == KindNotice && !l.For.IsZero() {
		return []string{l.Notice + "@" + strconv.FormatInt(l.For.Unix(), 10)}
	}
	return l.What
}

// inVain says that all that a line is for was tried a short while ago or too often. What a
// question names beside that for which it is asked does not count.
func (p *Planner) inVain(l Line) bool {
	var next time.Time
	for _, id := range l.Tries() {
		if l.Kind == KindQuestion && !p.Asked(id) {
			continue
		}
		held, until := p.held(l.Kind, id, l.Session)
		if !held {
			return false
		}
		if next.IsZero() || !until.IsZero() && until.Before(next) {
			next = until
		}
	}
	p.look(next)
	return true
}
