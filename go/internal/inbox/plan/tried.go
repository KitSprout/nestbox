package plan

import (
	"strconv"
	"time"
)

// What was begun for a message is not begun again and again. A turn that nestbox begins
// spends usage and reads the session's whole context, so whatever leads to the same line
// once more, two places here that do not agree on what waits among it, has to end by
// itself: the second one comes no sooner than Waits.Retry after the first, each further one
// after four times as long, and none once that is as long as Waits.PassOver. A try is taken
// back only where nothing was written or there was no room; what is given needs no other.
// It begins anew where the user acts: by a list that is changed, or by a mark or a hand-over
// at a terminal, and a notice once it was told, whose own record says when it comes again.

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
