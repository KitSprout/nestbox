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
	"nestbox/internal/core/coredecl"
)

const (
	// retry (fixed.question_retry) is how soon a question that is due is
	// looked at again while no session is idle.
	retry = time.Minute
	// DeliveryAckWait is how long what nestbox brings to a session waits for
	// the hook that reports it: a message brought into a turn then counts as
	// unread again, and a line as not taken.
	//
	//nestbox:fixed delivery_ack_wait
	DeliveryAckWait = 30 * time.Second
	// standingLook is how often a box that stands is looked at.
	standingLook = time.Hour
	// TurnsPerHour (fixed.automatic_turns_per_hour) is how many turns that
	// bring messages in by themselves start in a folder in an hour, at most.
	TurnsPerHour = 20
	// hour is the span TurnsPerHour counts in.
	hour = time.Hour
)

// Taker is a session into which a waiting message comes in full at the user's
// next turn.
type Taker struct {
	Session string
	Own     bool      // by an item of its own, not only its folder's
	From    time.Time // a time of day holds it back until then
	// Auto and Ask are when an item with when auto, or ask, lets it in by
	// itself, From already counted; zero where no such item matches it.
	Auto, Ask time.Time
}

// Message is a message that waits.
type Message struct {
	ID      string
	Session string // the session it is for; "" for its folder's
	Takers  []Taker
	// Quiet: a reply, or one its sender lowered to information only; it
	// starts neither a turn nor a question and waits for the user's turn.
	Quiet bool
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

// worked is when the user was last at work in the folder, for a turn that
// starts by itself: their last word in any of its sessions, or the newest
// session's start, since opening one is work there too.
func (f folderPlan) worked() time.Time {
	at := f.said("")
	for _, t := range f.talks {
		if t.Started.After(at) {
			at = t.Started
		}
	}
	return at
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

// brought are the messages a turn that starts by itself brings into session
// now: what would come in, but those that wait for the user's turn.
func (f folderPlan) brought(session string, now time.Time) []string {
	var out []string
	for _, m := range f.messages {
		if t, ok := m.taker(session); ok && !m.Quiet && !t.From.After(now) {
			out = append(out, m.ID)
		}
	}
	return out
}

// due tells whether a question about the messages that would come into
// session is to be asked now: one of them no answered question named, and the
// user has been silent for the set time or an item with when ask lets it in.
// since is the user's last word that counts for it.
func (w world) due(f folderPlan, session string) (since time.Time, ok bool) {
	for _, id := range f.comesIn(session, w.now) {
		m := f.messages[slices.IndexFunc(f.messages, func(m Message) bool { return m.ID == id })]
		t, _ := m.taker(session)
		if at, asks := w.asks(f, m, t); !f.answered(id) && asks && !at.After(w.now) {
			return f.said(m.Session), true
		}
	}
	return time.Time{}, false
}

// asks is when a question about the message is due in the taker's session:
// once the user has been silent for the set time, while the setting is on, or
// when an item with when ask lets it in; false when neither holds. A message
// that an item with when auto lets in by itself is not asked about for the
// silence: it waits for its own turn, which a quiet one never gets.
func (w world) asks(f folderPlan, m Message, t Taker) (time.Time, bool) {
	var at time.Time
	if w.on && (t.Auto.IsZero() || m.Quiet) {
		at = f.said(m.Session).Add(w.after)
		if t.From.After(at) {
			at = t.From
		}
	}
	if !m.Quiet && !t.Ask.IsZero() && (at.IsZero() || t.Ask.Before(at)) {
		at = t.Ask
	}
	return at, !at.IsZero()
}

// again is how long after a question's line one that is lost is asked again:
// the set time, or standingLook while the setting is off.
func (w world) again() time.Duration {
	if w.on {
		return w.after
	}
	return standingLook
}

// question is one to ask: its line goes to the session.
type question struct {
	folder, session, socket string
	messages                []string
}

// delivery is a turn to start: its line goes to the session, which is given
// the messages in it.
type delivery struct {
	folder, session, socket string
	messages                []string
}

// runs is what the plan knows of a folder's turns that bring messages in by
// themselves.
type runs struct {
	// busy: one runs, or is to be tried again no sooner than until.
	busy  bool
	until time.Time
	// started are the starts of the last hour.
	started []time.Time
}

// world is what the plan asks of the host.
type world struct {
	now time.Time
	// on: inbox.waiting_notice_after is on, at after.
	on    bool
	after time.Duration
	// wait is inbox.automatic_after.
	wait  time.Duration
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
		again := r.at.Add(w.again())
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
			if end := t.Ended.Add(coredecl.ResumeWindow); end.After(w.now) {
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
		best, needs := w.pick(f, m, lost, at, w.asks)
		if needs {
			return nil, time.Time{}, true
		}
		if best != nil {
			return &question{folder: f.name, session: best.ID, socket: w.open[best.LocalID].Socket,
				messages: f.comesIn(best.ID, w.now)}, time.Time{}, false
		}
	}
	return nil, look, false
}

// pick is the session in which the message is to come in now by the moment
// when gives for a taker: of the open ones that take a line, idle by Claude
// Code's own record (or with a lost box), one whose own item takes it, else the
// one with the smallest context. Nil when none is due or able, with at told
// when to look again; needs when the sessions' records are needed to tell.
func (w world) pick(f folderPlan, m Message, lost map[string]bool, at func(time.Time),
	when func(folderPlan, Message, Taker) (time.Time, bool)) (best *core.Talk, needs bool) {
	var able []core.Talk
	for _, t := range f.talks {
		tk, ok := m.taker(t.ID)
		if !ok || !t.Open || !w.takes(f.name, t.Mode) {
			continue
		}
		due, ok := when(f, m, tk)
		if !ok {
			continue
		}
		if due.After(w.now) {
			at(due)
			continue
		}
		able = append(able, t)
	}
	if len(able) == 0 {
		return nil, false
	}
	if w.open == nil {
		return nil, true
	}
	able = slices.DeleteFunc(able, func(t core.Talk) bool {
		o := w.open[t.LocalID]
		return !t.Idle && !lost[t.ID] || o.Status != claudecli.SessionIdle || o.Socket == ""
	})
	if len(able) == 0 {
		at(w.now.Add(w.retry))
		return nil, false
	}
	b := slices.MinFunc(able, func(a, b core.Talk) int {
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
	return &b, false
}

// automatic says which turn to start in the folder now to bring messages in
// by themselves (nil: none), when to look again (zero: when something
// changes) and whether the sessions' records are needed to tell. One runs at a
// time in a folder and TurnsPerHour start in an hour; a message is due from
// its item's moment, once the user has been silent for the set wait.
func (w world) automatic(f folderPlan, r runs) (d *delivery, look time.Time, needs bool) {
	at := func(t time.Time) {
		if look.IsZero() || t.Before(look) {
			look = t
		}
	}
	if r.busy {
		if !r.until.IsZero() {
			at(r.until)
		}
		return nil, look, false
	}
	limited := Limited(r.started, w.now)
	when := func(f folderPlan, m Message, t Taker) (time.Time, bool) {
		if m.Quiet || t.Auto.IsZero() {
			return time.Time{}, false
		}
		due := f.worked().Add(w.wait)
		if t.Auto.After(due) {
			due = t.Auto
		}
		return due, true
	}
	for _, m := range f.messages {
		best, needs := w.pick(f, m, nil, at, when)
		if needs {
			return nil, time.Time{}, true
		}
		if best == nil {
			continue
		}
		if !limited.IsZero() {
			// Past the limit nothing starts until the hour has passed.
			return nil, limited, false
		}
		return &delivery{folder: f.name, session: best.ID, socket: w.open[best.LocalID].Socket,
			messages: f.brought(best.ID, w.now)}, time.Time{}, false
	}
	return nil, look, false
}

// Limited tells, from a folder's starts, until when the limit of turns in an
// hour holds it; zero when it does not.
func Limited(started []time.Time, now time.Time) time.Time {
	recent := slices.DeleteFunc(slices.Clone(started), func(t time.Time) bool { return !t.Add(hour).After(now) })
	if len(recent) < TurnsPerHour {
		return time.Time{}
	}
	return slices.MinFunc(recent, func(a, b time.Time) int { return a.Compare(b) }).Add(hour)
}
