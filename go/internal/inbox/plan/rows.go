package plan

import (
	"slices"
	"strings"
	"time"
)

// What was begun and has not ended: the rows, judged by what the sessions did
// since. A row that says nothing new stands on.

// asked is a session's one question.
type asked struct {
	stage    Stage
	at       time.Time
	messages []string
	named    map[string]bool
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

func folderOf(address string, sessions map[string]*Session) string {
	if s := sessions[address]; s != nil {
		return s.Folder
	}
	folder, _, _ := strings.Cut(address, "/")
	return folder
}

// judge looks at every row.
func (p *Planner) judge() {
	rows := slices.Clone(p.in.Rows)
	slices.SortStableFunc(rows, func(a, b Row) int { return a.At.Compare(b.At) })
	lost := map[string][]Row{} // by session: the rows of a line that was not taken
	for _, r := range rows {
		switch r.Kind {
		case KindDelivery:
			p.judgeDelivery(r, lost)
		case KindQuestion:
			q := p.asked[r.Session]
			if q == nil {
				q = &asked{named: map[string]bool{}}
				p.asked[r.Session] = q
			}
			q.stage, q.at = r.Stage, r.At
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
			at := p.deadline(gone[0])
			p.change(NotTaken, gone[0].Kind, r.Session, at, messages...)
			if s := p.sessions[r.Session]; s != nil && at.After(s.LineLost) {
				s.LineLost = at
			}
		}
	}
}

// deadline is when a line without its hook counts as not taken: counted from
// the end of the turn that ran when it was written; zero while that runs.
func (p *Planner) deadline(r Row) time.Time {
	from := r.At
	if s := p.sessions[r.Session]; s != nil && !s.Turn.Began.IsZero() && !s.Turn.Began.After(r.At) {
		switch {
		case s.Turn.Ended.IsZero():
			return time.Time{}
		case s.Turn.Ended.After(from):
			from = s.Turn.Ended
		}
	}
	return from.Add(p.in.Waits.Ack)
}

// sent judges a line that no hook has answered, and says whether one still can.
func (p *Planner) sent(r Row, lost map[string][]Row) bool {
	end := p.deadline(r)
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

func (p *Planner) judgeDelivery(r Row, lost map[string][]Row) {
	m := p.message(r.Message)
	if m == nil {
		return
	}
	s := p.sessions[r.Session]
	ack := r.At.Add(p.in.Waits.Ack)
	switch r.Stage {
	case Sent:
		if r.New && s == nil {
			if ack.After(p.in.Now) {
				p.look(ack)
				p.deliver[m.ID] = r
				return
			}
			m.Unclaimed = Unclaimed{OpenFailed, "", ack}
			p.change(NotOpened, KindDelivery, r.Session, ack, m.ID)
			return
		}
		if p.sent(r, lost) {
			p.deliver[m.ID] = r
		}
	case Handed:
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
	switch t := s.Turn; {
	case !t.Ended.IsZero() && !t.Ended.Before(r.At):
		return true, t.End != EndUsual, t.Ended
	case t.Began.After(r.At):
		return true, false, t.Began // another began since, so this one ended without a sign
	}
	switch window := s.Stopped.Add(p.in.Waits.Resume); {
	case s.Archived:
		return true, true, p.in.Now
	case s.Open:
		return false, false, time.Time{}
	case s.Opened:
		return true, true, s.Stopped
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
	if s == nil || s.Archived {
		end(Over, p.in.Now)
		return
	}
	over := !s.Turn.Ended.IsZero() && s.Turn.Ended.After(q.at)
	// lose: it is asked anew after a while. That is kept, since what the session
	// does next says nothing of this question any more.
	lose := func(at time.Time) {
		p.change(WasLost, KindQuestion, session, at, q.messages...)
		q.lost(p, at)
	}
	stopped := s.Stopped.Add(p.in.Waits.Resume)
	switch q.stage {
	case Lost:
		q.lost(p, q.at)
		return
	case Sent:
		stands := true
		for _, id := range q.messages {
			stands = p.sent(Row{Message: id, Session: session, Kind: KindQuestion, At: q.at}, lost)
		}
		if !stands {
			delete(p.asked, session)
		}
		return
	case Handed:
		switch {
		case over && s.Turn.End == EndFailed:
			lose(s.Turn.Ended)
		case !over && !s.Open && !p.resumes(s):
			lose(stopped)
		case over:
			if s.Turn.Ended.After(s.BoxLost) {
				s.BoxLost = s.Turn.Ended
			}
			end(NoBox, s.Turn.Ended)
		default:
			p.line[session] = true
			p.look(p.in.Now.Add(p.in.Waits.Retry))
		}
		return
	}
	switch {
	case over && s.Turn.End == EndInterrupt, s.Said.After(q.at):
		at := s.Said
		if !s.Said.After(q.at) {
			at = s.Turn.Ended
		}
		for _, id := range q.messages {
			if m := p.message(id); m != nil && !m.Read && m.Unclaimed.Reason == "" {
				m.Unclaimed = Unclaimed{PutOff, session, at}
			}
		}
		end(WasPutOff, at)
	case over && s.Turn.End == EndFailed:
		lose(s.Turn.Ended)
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
	}
}

// resumes says that Claude Code still resumes a session that does not run.
func (p *Planner) resumes(s *Session) bool {
	window := s.Stopped.Add(p.in.Waits.Resume)
	p.look(window)
	return window.After(p.in.Now) && !s.Opened
}

// lost notes that the box is gone since at, and when it is asked anew.
func (q *asked) lost(p *Planner, at time.Time) {
	q.again = at.Add(p.in.Waits.Lost)
	p.look(q.again)
}
