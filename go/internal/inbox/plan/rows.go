package plan

import (
	"slices"
	"time"

	"nestbox/internal/core/turns"
)

// What was begun and has not ended: the rows, judged by what the sessions did
// since. A row that says nothing new stands on.

// asked is a session's one question.
type asked struct {
	stage    Stage
	at       time.Time
	messages []string
	named    map[string]bool
	unseen   bool      // of one that was sent: in a way that the user does not see
	again    time.Time // of one that was lost: when it may be asked anew
}

// standsFor says that a question that was taken names the message.
func (p *Planner) standsFor(session, message string) bool {
	q := p.asked[session]
	return q != nil && q.again.IsZero() && q.stage != Sent && q.named[message]
}

// boxStands says that the session's question is before the user.
func (p *Planner) boxStands(session string) bool {
	q := p.asked[session]
	return q != nil && q.again.IsZero() && q.stage == Shown
}

// judge looks at every row.
func (p *Planner) judge() {
	rows := slices.Clone(p.in.Rows)
	slices.SortStableFunc(rows, func(a, b Row) int { return a.At.Compare(b.At) })
	lost := map[string][]Row{} // by session: the rows of a line that was not taken
	taken := map[string]bool{} // the new sessions whose first turn has begun
	for _, r := range rows {
		s := p.sessions[r.Session]
		switch {
		case r.Kind != KindDelivery:
		case r.Stage != Sent:
			taken[r.Session] = true
			delete(p.begun, r.Session)
		case r.New && s != nil && !s.Turn.Began.IsZero() && !s.Turn.Began.Before(r.At):
			if end := s.Turn.Began.Add(p.in.Waits.Ack); !taken[r.Session] && s.Open && end.After(p.in.Now) {
				p.look(end)
				p.begun[r.Session] = true
			}
			taken[r.Session] = true
		}
	}
	for _, r := range rows {
		switch r.Kind {
		case KindDelivery:
			p.judgeDelivery(r, lost, taken)
		case KindQuestion:
			q := p.asked[r.Session]
			if q == nil {
				q = &asked{named: map[string]bool{}}
				p.asked[r.Session] = q
			}
			q.stage, q.at, q.unseen = r.Stage, r.At, r.Unseen
			q.messages, q.named[r.Message] = append(q.messages, r.Message), true
		case KindNotice:
			if r.Stage == Sent {
				p.sent(r, lost)
			}
		}
	}
	for _, r := range rows {
		if q := p.asked[r.Session]; r.Kind == KindQuestion && q != nil && q.messages[0] == r.Message {
			p.judgeQuestion(r.Session, q, lost)
		}
	}
	for _, r := range rows {
		if gone := lost[r.Session]; len(gone) > 0 {
			delete(lost, r.Session)
			var messages []string
			for _, g := range gone {
				if g.Message != "" {
					messages = append(messages, g.Message)
				}
			}
			at := gone[0].At // a start of its service after this ends what follows
			p.change(NotTaken, gone[0].Kind, r.Session, at, messages...)
			change := &p.plan.Changes[len(p.plan.Changes)-1]
			change.Unseen = gone[0].Unseen
			if s := p.sessions[r.Session]; s != nil {
				change.Ran = s.Open && !s.ServiceStarted.After(at)
				if change.Unseen {
					t, ran := append(slices.Clone(s.Before), s.Turn).At(at)
					change.Ran = change.Ran && (t.Began.IsZero() || !ran)
				} else {
					s.LineLost = at
				}
			}
		}
	}
}

// deadline is when a line without its hook counts as not taken: in a session at
// work it is taken up after the turn that runs, and one that stopped or whose
// service started again has lost it. Zero while a turn runs.
func (p *Planner) deadline(r Row) time.Time {
	s, from := p.sessions[r.Session], r.At
	if s == nil {
		return from.Add(p.in.Waits.Ack)
	}
	says := Status("")
	if p.in.Records == RecordsRead {
		says = s.Status
	}
	switch {
	case p.gone(r.Session):
		return p.in.Now
	case s.ServiceStarted.After(from):
		return s.ServiceStarted
	case s.Open && (says == StatusBusy || says == StatusWait):
		return time.Time{} // at work, also where no hook told of a turn
	case says == StatusIdle && s.Turn.Runs(): // its end was not told
	case !s.Open:
		if s.Stopped.After(from) {
			from = s.Stopped
		}
	case s.Turn.Began.IsZero():
	case s.Turn.Ended.IsZero():
		return time.Time{}
	case s.Turn.Ended.After(from):
		from = s.Turn.Ended
	}
	return from.Add(p.in.Waits.Ack)
}

// sent judges a line that no hook has answered, and says whether one still can.
func (p *Planner) sent(r Row, lost map[string][]Row) bool {
	end := p.deadline(r)
	if s := p.sessions[r.Session]; s != nil && s.Open && p.in.Records == RecordsUnread && !r.At.Add(p.in.Waits.Ack).After(p.in.Now) &&
		(end.IsZero() || !end.After(p.in.Now)) {
		p.plan.NeedRecords = true // the tool's own record says whether it is still at work
		end = time.Time{}
	}
	if !end.IsZero() && !end.After(p.in.Now) {
		lost[r.Session] = append(lost[r.Session], r)
		return false
	}
	if end.IsZero() {
		end = p.in.Now.Add(p.in.Waits.Retry)
	}
	p.look(end)
	p.line[r.Session] = true
	return true
}

func (p *Planner) judgeDelivery(r Row, lost map[string][]Row, taken map[string]bool) {
	if r.Stage == Kept {
		if over, _, at := p.ended(r, p.sessions[r.Session]); over {
			p.change(Settled, KindDelivery, r.Session, at, r.Message)
		}
		return
	}
	m := p.message(r.Message)
	if r.New && r.Stage == Sent && taken[r.Session] && p.gone(r.Session) {
		// Its first turn began and it has ended, without this one: nothing gives it that any
		// more. A message that waits says itself which session it was for.
		if m != nil && !m.Read && m.Session == "" {
			m.Session, m.Opened = r.Session, true
		}
		p.change(Settled, KindDelivery, r.Session, p.in.Now, r.Message)
		return
	}
	if m == nil {
		if r.Stage == Sent && !r.New {
			p.sent(r, lost) // it expired or was deleted, and the line is still on its way
		}
		return
	}
	s := p.sessions[r.Session]
	ack := r.At.Add(p.in.Waits.Ack)
	switch r.Stage {
	case Sent:
		if r.New && taken[r.Session] {
			// The session has its first turn, whose hook asks for the text next, or whose
			// text this one did not fit into.
			m.Session, m.Opened = r.Session, true
			p.line[r.Session] = p.line[r.Session] || p.begun[r.Session]
			return
		}
		if r.New {
			again := false
			switch { // one that is there gets its line within its grace
			case s != nil && p.gone(r.Session):
				ack = p.in.Now
			case !r.Next.IsZero():
				ack = r.Next.Add(p.in.Waits.Ack)
				if r.Unseen { // one that is lost is followed by one that the user sees
					p.look(ack)
					again = !ack.After(p.in.Now)
					ack = ack.Add(p.in.Waits.Ack)
				}
			case s != nil:
				if s.Signalled.After(r.At) {
					ack = s.Signalled.Add(p.in.Waits.Ack)
				}
				ack = ack.Add(s.Grace)
			}
			heard := p.in.Heard // before which nothing is begun
			if s != nil && r.Next.IsZero() {
				heard = heard.Add(s.Grace)
			}
			if heard.After(ack) && !(s != nil && p.gone(r.Session)) {
				ack = heard
			}
			if ack.After(p.in.Now) {
				p.look(ack)
				p.deliver[m.ID] = r
				if s != nil && (r.Next.IsZero() || again) && !m.Read && !m.Answered {
					p.fresh[r.Session] = append(p.fresh[r.Session], r)
				}
				return
			}
			m.Session, m.Opened, m.Unclaimed = "", false, Unclaimed{OpenFailed, "", ack}
			p.change(NotOpened, KindDelivery, r.Session, ack, m.ID)
			return
		}
		if p.sent(r, lost) {
			p.deliver[m.ID] = r
		}
	case Handed:
		if m.Read || m.Answered {
			p.change(Settled, KindDelivery, r.Session, r.At, m.ID) // answered or marked, so it was received
			return
		}
		if ack.After(p.in.Now) {
			p.look(ack)
			p.line[r.Session] = true
			p.deliver[m.ID] = r
			return
		}
		p.back(m, MaybeReceived, r.Session, ack)
		p.change(WasUnreported, KindDelivery, r.Session, ack, m.ID)
	case Given:
		switch over, broken, at := p.ended(r, s); {
		case m.Answered || r.OneLine || over && !broken:
			m.LineGiven = m.LineGiven || r.OneLine
			if at.IsZero() {
				at = r.At
			}
			p.change(Settled, KindDelivery, r.Session, at, m.ID)
		case over:
			p.back(m, BrokenOff, r.Session, at)
			p.change(WasBrokenOff, KindDelivery, r.Session, at, m.ID)
		default:
			p.deliver[m.ID] = r
		}
	}
}

// back makes the message unread and unclaimed.
func (p *Planner) back(m *Message, why Reason, session string, at time.Time) {
	m.Read = false
	m.Unclaimed = Unclaimed{why, session, at}
}

// ended says whether the turn in which a text was given is over, and whether it
// was broken off. A turn that waits for the user is not over.
func (p *Planner) ended(r Row, s *Session) (over, broken bool, at time.Time) {
	if s == nil {
		return true, true, r.At
	}
	switch t, known := p.turnAt(s, r.At); {
	case known && !t.Runs():
		if told := t.Ended.Add(p.in.Waits.Ack); t.End == turns.Recorded && told.After(p.in.Now) {
			p.look(told) // the hook that says how it ended can still come
			return false, false, time.Time{}
		}
		return true, !well(t.End), t.Ended
	case s.Turn.Began.After(r.At):
		return true, false, s.Turn.Began // another began since, so this one ended without a sign
	}
	switch window := s.Stopped.Add(p.in.Waits.Resume); {
	case s.Archived:
		return true, true, p.in.Now
	case s.Open:
		return false, false, time.Time{}
	case s.Opened:
		return true, true, s.Stopped
	case p.other(s.Account):
		return false, false, time.Time{} // that it ended by the time alone counts for nothing meanwhile
	case window.After(p.in.Now):
		p.look(window)
		return false, false, time.Time{}
	default:
		return true, true, window
	}
}

// judgeQuestion says whether the session's question still stands, is lost, or
// was answered by what the user did.
func (p *Planner) judgeQuestion(session string, q *asked, lost map[string][]Row) {
	end := func(o Outcome, at time.Time) {
		delete(p.asked, session)
		p.change(o, KindQuestion, session, at, q.messages...)
	}
	if !slices.ContainsFunc(q.messages, func(id string) bool {
		m := p.message(id)
		return m != nil && !m.Read && m.Unclaimed.Reason == ""
	}) {
		end(Over, p.in.Now)
		return
	}
	s := p.sessions[session]
	if p.gone(session) {
		end(Over, p.in.Now)
		return
	}
	// Of the question's own turn, unless another has begun since.
	own, over := p.turnAt(s, q.at)
	over = over && !own.Runs()
	another := !over && s.Turn.Began.After(q.at)
	// lose: it is asked anew after a while. That is kept, since what the session
	// does next says nothing of this question any more.
	lose := func(at time.Time) {
		p.change(WasLost, KindQuestion, session, at, q.messages...)
		q.lost(p, at)
	}
	putOff := func(at time.Time) {
		for _, id := range q.messages {
			if m := p.message(id); m != nil && !m.Read && m.Unclaimed.Reason == "" {
				m.Unclaimed = Unclaimed{PutOff, session, at}
			}
		}
		end(WasPutOff, at)
	}
	stopped := s.Stopped.Add(p.in.Waits.Resume)
	switch q.stage {
	case Lost:
		q.lost(p, q.at)
		return
	case Sent:
		stands := true
		for _, id := range q.messages {
			stands = p.sent(Row{Message: id, Session: session, Kind: KindQuestion, At: q.at, Unseen: q.unseen}, lost)
		}
		if !stands {
			delete(p.asked, session)
		}
		return
	case Handed:
		switch {
		case another:
			lose(s.Turn.Began)
		case over && own.End == turns.Interrupted:
			putOff(own.Ended) // closed before its hook told that it stands
		case over && !well(own.End):
			lose(own.Ended)
		case !over && !s.Open && !p.resumes(s):
			lose(stopped)
		case !over && s.Open && s.ServiceStarted.After(q.at):
			lose(s.ServiceStarted) // its service ended in the turn, before the box stood
		case over && own.End == turns.Recorded && own.Ended.Add(p.in.Waits.Ack).After(p.in.Now):
			p.line[session] = true
			p.look(own.Ended.Add(p.in.Waits.Ack)) // the hook that says how it ended can still come
		case over:
			if own.Ended.After(s.BoxLost) {
				s.BoxLost = own.Ended
			}
			end(NoBox, own.Ended)
			p.plan.Changes[len(p.plan.Changes)-1].Ran = !p.can(s, KindQuestion).Denied
		default:
			quiet := q.at
			if s.Signalled.After(quiet) {
				quiet = s.Signalled
			}
			if quiet = quiet.Add(p.in.Waits.Retry); s.Open && !quiet.After(p.in.Now) {
				if p.in.Records == RecordsRead && s.Status == StatusIdle {
					lose(quiet) // its turn is over, though nothing told so
					return
				}
				p.plan.NeedRecords = p.plan.NeedRecords || p.in.Records == RecordsUnread
			}
			p.line[session] = true
			p.look(p.in.Now.Add(p.in.Waits.Retry))
		}
		return
	}
	switch {
	case over && own.End == turns.Interrupted, s.Spoke.After(q.at):
		at := s.Spoke
		if !s.Spoke.After(q.at) {
			at = own.Ended
		}
		putOff(at)
	case another:
		lose(s.Turn.Began)
	case over && own.End == turns.Failed:
		lose(own.Ended)
	case !s.Open && !p.resumes(s):
		lose(stopped)
	case !s.Open:
	case p.in.Records == RecordsUnread:
		p.plan.NeedRecords = true
	case s.Status == StatusIdle:
		if quiet := s.Signalled.Add(p.in.Waits.Retry); quiet.After(p.in.Now) {
			p.look(quiet) // just resumed: its box may not be back yet
		} else {
			lose(quiet)
		}
	default:
		p.look(p.in.Now.Add(p.in.Waits.Retry)) // no hook tells of a box that is gone
	}
}

// resumes says that a session that does not run can still be resumed.
func (p *Planner) resumes(s *Session) bool {
	window := s.Stopped.Add(p.in.Waits.Resume)
	p.look(window)
	return window.After(p.in.Now)
}

// lost notes that the box is gone since at, and when it is asked anew.
func (q *asked) lost(p *Planner, at time.Time) {
	q.again = at.Add(p.in.Waits.Lost)
	p.look(q.again)
}
