// Package asking has an idle conversation ask the user whether to bring
// waiting messages in, once they have been silent for the time they set. What
// to ask now, in which session, and when to look again is computed apart from
// acting on it, from the waiting messages, the sessions, the questions asked
// before and the time, so a restart of the warden comes to the same plan. The
// package knows the inbox only through the Side the inbox gives it.
package asking

import (
	"slices"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
)

const (
	// retry (fixed.question_retry) is how soon a question that is due is
	// looked at again while no session is idle.
	retry = time.Minute
	// ackWait is how long a line waits for its hook before it counts as not
	// taken.
	ackWait = 30 * time.Second
	// resumeWindow is how long after its end Claude Code may resume a session,
	// with the box that stood in it.
	resumeWindow = 4 * time.Hour
	// standingLook is how often a box that stands is looked at.
	standingLook = time.Hour
)

// Taker is a session into which a waiting message comes in full at the user's
// next turn.
type Taker struct {
	Session string
	Own     bool      // by an item of its own, not only its folder's
	From    time.Time // a time of day holds it back until then
}

// Message is a message that waits.
type Message struct {
	ID      string
	Session string // the session it is for; "" for its folder's
	Takers  []Taker
}

func (m Message) taker(session string) (Taker, bool) {
	for _, t := range m.Takers {
		if t.Session == session {
			return t, true
		}
	}
	return Taker{}, false
}

// How far a question is.
const (
	stageSent     = "" // its line was sent
	stageShown    = "shown"
	stageAnswered = "answered"
)

// row is what is kept of a question for one message it named.
type row struct {
	message, session string
	at               time.Time // when the line was sent
	stage            string
}

// folderPlan is what a plan for one folder rests on.
type folderPlan struct {
	name     string
	messages []Message // oldest first
	talks    []core.Talk
	rows     []row // of these messages
}

func (f folderPlan) talk(session string) (core.Talk, bool) {
	for _, t := range f.talks {
		if t.ID == session {
			return t, true
		}
	}
	return core.Talk{}, false
}

// answered: a question that named the message was answered.
func (f folderPlan) answered(message string) bool {
	return slices.ContainsFunc(f.rows, func(r row) bool { return r.message == message && r.stage == stageAnswered })
}

// said is the user's last word among the sessions that count for a message:
// its session, or every one of the folder. Where none is recorded it is the
// newest prompt, else the first start.
func (f folderPlan) said(session string) time.Time {
	var said, prompted, started time.Time
	for _, t := range f.talks {
		if session != "" && t.ID != session {
			continue
		}
		if t.Said.After(said) {
			said = t.Said
		}
		if t.Prompted.After(prompted) {
			prompted = t.Prompted
		}
		if started.IsZero() || t.Started.Before(started) {
			started = t.Started
		}
	}
	switch {
	case !said.IsZero():
		return said
	case !prompted.IsZero():
		return prompted
	}
	return started
}

// comesIn are the messages that an answer in session would bring in now.
func (f folderPlan) comesIn(session string, now time.Time) []string {
	var out []string
	for _, m := range f.messages {
		if t, ok := m.taker(session); ok && !t.From.After(now) {
			out = append(out, m.ID)
		}
	}
	return out
}

// due are the messages to ask about now in session: they would come in, no
// question that named them was answered, and the user has been silent.
func (f folderPlan) due(session string, after time.Duration, now time.Time) (since time.Time, ok bool) {
	for _, id := range f.comesIn(session, now) {
		m := f.messages[slices.IndexFunc(f.messages, func(m Message) bool { return m.ID == id })]
		if said := f.said(m.Session); !f.answered(id) && !said.Add(after).After(now) {
			return said, true
		}
	}
	return time.Time{}, false
}

// question is one to ask: its line goes to the session.
type question struct {
	folder, session, socket string
	messages                []string
}

// world is what the plan asks of the host.
type world struct {
	now   time.Time
	after time.Duration
	retry time.Duration
	// open are Claude Code's own records of the sessions, by local id; nil when
	// they were not read, and the plan then says whether it needs them.
	open map[string]claudecli.OpenSession
	// takes: a session of the folder in the mode takes a line and can ask.
	takes func(folder, mode string) bool
}

// plan says what to ask in the folder now (nil: nothing), when to look again
// (zero: when something changes) and whether the sessions' records are needed
// to tell.
func (w world) plan(f folderPlan) (q *question, look time.Time, needs bool) {
	at := func(t time.Time) {
		if look.IsZero() || t.Before(look) {
			look = t
		}
	}
	// One question for a folder: while one stands, or until the set time has
	// passed since the line of one that is lost.
	lost := map[string]bool{} // the sessions whose box is gone: idle, whatever nestbox still takes them for
	for _, r := range f.rows {
		if r.stage == stageAnswered {
			continue
		}
		again := r.at.Add(w.after)
		if again.After(w.now) {
			return nil, again, false
		}
		if r.stage != stageShown {
			continue
		}
		t, known := f.talk(r.session)
		switch {
		case !known || t.Archived:
		case !t.Open:
			if end := t.Ended.Add(resumeWindow); end.After(w.now) {
				return nil, end, false
			}
		case w.open == nil:
			return nil, time.Time{}, true
		case w.now.Sub(t.Signalled) < w.retry:
			return nil, w.now.Add(w.retry), false // just resumed: its box may not be back yet
		case w.open[t.LocalID].Status != claudecli.SessionIdle:
			return nil, w.now.Add(standingLook), false
		}
		lost[r.session] = true
	}
	for _, m := range f.messages {
		if f.answered(m.ID) || len(m.Takers) == 0 {
			continue
		}
		when := f.said(m.Session).Add(w.after)
		first := slices.MinFunc(m.Takers, func(a, b Taker) int { return a.From.Compare(b.From) }).From
		if first.After(when) {
			when = first
		}
		if when.After(w.now) {
			at(when)
			continue
		}
		var able []core.Talk
		for _, t := range f.talks {
			tk, ok := m.taker(t.ID)
			if !ok || !t.Open || !w.takes(f.name, t.Mode) {
				continue
			}
			if tk.From.After(w.now) {
				at(tk.From)
				continue
			}
			able = append(able, t)
		}
		if len(able) == 0 {
			continue
		}
		if w.open == nil {
			return nil, time.Time{}, true
		}
		able = slices.DeleteFunc(able, func(t core.Talk) bool {
			o := w.open[t.LocalID]
			return !t.Idle && !lost[t.ID] || o.Status != claudecli.SessionIdle || o.Socket == ""
		})
		if len(able) == 0 {
			at(w.now.Add(w.retry))
			continue
		}
		best := slices.MinFunc(able, func(a, b core.Talk) int {
			x, _ := m.taker(a.ID)
			y, _ := m.taker(b.ID)
			switch {
			case x.Own && !y.Own:
				return -1
			case y.Own && !x.Own:
				return 1
			}
			return int(min(max(a.Tokens-b.Tokens, -1), 1))
		})
		return &question{folder: f.name, session: best.ID, socket: w.open[best.LocalID].Socket,
			messages: f.comesIn(best.ID, w.now)}, time.Time{}, false
	}
	return nil, look, false
}
