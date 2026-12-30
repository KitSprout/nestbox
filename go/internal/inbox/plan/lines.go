package plan

import (
	"maps"
	"nestbox/internal/core/reach"
	"slices"
	"strconv"
	"time"

	"nestbox/internal/inbox/items"
)

// What starts a turn: the lines to sessions, and the new sessions.

// status is what the session does now. A question that stands before the user
// is something it waits for, whatever the record says.
func (p *Planner) status(s *Session) Status {
	if p.boxStands(s.Address) {
		return StatusWait
	}
	if p.in.Records != RecordsRead {
		return ""
	}
	return s.Status
}

// can asks whether a turn of the kind can be begun in the session.
func (p *Planner) can(s *Session, kind Kind) reach.Answer {
	return p.ask(s, reach.Ask{Kind: kind, Missed: s.LineLost, NoBox: s.BoxLost, Started: s.ServiceStarted, Shut: s.Shut && p.heldBack(s)})
}

func (p *Planner) ask(s *Session, a reach.Ask) reach.Answer {
	if s.Can == nil {
		return reach.Answer{Why: reach.NoWay}
	}
	a.Now = p.in.Now
	out := s.Can(a)
	p.look(out.Look)
	return out
}

// heldBack says that a line could not be given to the session and the next is not tried yet. It
// holds up nothing of the other sessions.
func (p *Planner) heldBack(s *Session) bool {
	if s.NotGiven.IsZero() || s.ServiceStarted.After(s.NotGiven) || s.Signalled.After(s.NotGiven) || !s.Again.After(p.in.Now) {
		return false
	}
	p.look(s.Again)
	return true
}

// now says that the session can be asked for a turn of the kind at this moment, where the
// answer a says that it can be at all.
func (p *Planner) now(s *Session, kind Kind, a reach.Answer) bool {
	if limited, _ := p.limited(s.Limit); limited || !s.Open || p.in.Folders[s.Folder].Disabled || p.line[s.Address] {
		return false
	}
	if p.heldBack(s) {
		return false
	}
	if kind == KindNotice && p.in.Jobs {
		return false // told once it has ended, of which the module hears
	}
	if p.in.Records == RecordsUnread {
		p.plan.NeedRecords = true
		return false
	}
	st := p.status(s)
	if st != StatusIdle && (st != StatusBusy || kind != KindDelivery) {
		p.soon(s, st, p.in.Now.Add(p.in.Waits.Retry))
		return false
	}
	if !a.Ready {
		p.soon(s, st, a.At)
	}
	return a.Ready
}

// soon has the plan look again at the time, or sooner where the session opened or its turn
// ended just now: the tool's record of it comes a moment after.
func (p *Planner) soon(s *Session, does Status, at time.Time) {
	p.look(at)
	if does != StatusWait && (s.Turn.Began.IsZero() || !s.Turn.Runs()) && s.Signalled.Add(p.in.Waits.Settle).After(p.in.Now) {
		p.look(p.in.Now.Add(p.in.Waits.Settle / 10))
	}
}

// lines plans the lines: for a session at most one, a delivery before a
// question before a notice.
func (p *Planner) lines() {
	written := map[string]bool{}
	tried := map[string]bool{} // by version
	line := func(l Line) bool {
		s := p.sessions[l.Session]
		if s == nil || written[l.Session] || p.inVain(l) {
			return false
		}
		a := p.can(s, l.Kind)
		if !a.May || a.Trial && tried[a.Version] || !p.now(s, l.Kind, a) {
			return false
		}
		tried[a.Version] = tried[a.Version] || a.Trial
		written[l.Session] = true
		l.Unseen = a.Unseen
		p.plan.Lines = append(p.plan.Lines, l)
		return true
	}
	p.firsts()
	sessions := p.withDue()
	for _, session := range sessions {
		if due := ids(p.ForLine(session)); len(due) > 0 {
			line(Line{Kind: KindDelivery, Session: session, What: due})
		}
	}
	for _, session := range sessions {
		if p.mayAsk(session) {
			line(Line{Kind: KindQuestion, Session: session, What: ids(p.ForAnswer(session))})
		}
	}
	p.notices(line)
}

// firsts plans the lines that begin the first turns of the sessions that were opened for
// messages.
func (p *Planner) firsts() {
	for _, address := range slices.Sorted(maps.Keys(p.fresh)) {
		s, rows := p.sessions[address], p.fresh[address]
		p.line[address] = true
		a := p.ask(s, reach.Ask{Kind: KindDelivery, First: true, Since: rows[0].At, Again: !rows[0].Next.IsZero()})
		switch {
		case !s.Open || !a.May:
			continue
		case !a.Blind && p.in.Records == RecordsUnread:
			p.plan.NeedRecords = true
			continue
		case !a.Ready:
			p.look(a.At)
			continue
		}
		l := Line{Kind: KindDelivery, Session: address, Unseen: a.Unseen, New: true, Began: rows[0].At}
		for _, r := range rows {
			l.What = append(l.What, r.Message)
		}
		p.plan.Lines = append(p.plan.Lines, l)
	}
}

// withDue are the sessions something waits for, by their oldest message.
func (p *Planner) withDue() []string {
	var out []string
	for _, m := range p.msgs {
		d := p.decisions[m.ID]
		if list := p.bySession[d.Session]; len(list) > 0 && list[0] == m.ID {
			out = append(out, d.Session)
		}
	}
	return out
}

// mayAsk says that a question is due in the session: something is to be asked
// about, no question stands and nothing put off waits.
func (p *Planner) mayAsk(session string) bool {
	if q := p.asked[session]; q != nil && (q.again.IsZero() || q.again.After(p.in.Now)) || p.putOff[session] {
		return false
	}
	return slices.ContainsFunc(p.ForAnswer(session), func(b Bring) bool { return p.decisions[b.Message].way == items.AskFirst })
}

// countNew counts the new sessions that are in the turn of their messages: those that are
// being opened, and those in a turn that nestbox began, whatever became of its messages
// since, or in which a message came to them.
func (p *Planner) countNew() {
	at := map[string]bool{}
	for _, a := range p.in.Opening {
		at[a] = true
	}
	for a, s := range p.sessions {
		if s.Opened && s.Open && !s.OfUser && !s.Turn.Began.IsZero() && s.Turn.Runs() {
			at[a] = true
		}
	}
	for _, r := range p.in.Rows {
		if d, stands := p.deliver[r.Message]; stands && r.Kind == KindDelivery && d.Session == r.Session &&
			(r.New || p.sessions[r.Session] != nil && p.sessions[r.Session].Opened) {
			at[r.Session] = true
		}
	}
	for a := range at {
		if s := p.sessions[a]; s != nil && (p.status(s) == StatusWait || p.in.Records != RecordsRead && s.Waits) {
			p.behind = append(p.behind, a)
		}
	}
	p.working, p.free = len(at), max(p.in.NewSessions-len(at), 0)
	if p.free > 0 || len(p.behind) < len(at) {
		p.behind = nil
	}
	slices.Sort(p.behind)
}

// anew decides for a message that gets a new session.
func (p *Planner) anew(m Message, d Decision, it items.Item, since time.Time) Decision {
	if p.in.Folders[d.folder].OtherAccount {
		d.Next = &Step{Action: NeedsRestart}
		return d
	}
	if at := p.moment(m, it, since); at.After(p.in.Now) {
		p.look(at)
		d.Next = &Step{Action: At, At: at}
		return d
	}
	d.due, d.oneLine = true, it.OneLine || p.in.Folders[d.folder].SenderOnly
	// What had waited when the item was set goes into one session, as does what
	// gathers until a time.
	if it.Way == items.Scheduled || !m.Arrived.After(since) {
		d.batch = d.List + "|" + strconv.Itoa(d.Item) + "|" + d.folder
	}
	d.Next = &Step{Action: NewSession, Behind: p.behind}
	if held, until := p.held(KindNew, m.ID, ""); held {
		p.look(until)
		d.Next = &Step{Action: At, At: until, Why: WhyVain}
	}
	d.Unsure = p.free == 0 && p.in.Records == RecordsUnread
	if limited, until := p.limited(Limit{}); limited {
		d.Next = &Step{Action: Now, Why: WhyLimit}
		if !until.IsZero() {
			d.Next = &Step{Action: At, At: until, Why: WhyLimit}
		}
	}
	if p.in.Folders[d.folder].Closed {
		d.Next = &Step{Action: KeptOut, Why: reach.KeptOut}
	}
	return d
}

// open plans the new sessions, by the oldest message of each.
func (p *Planner) open() {
	at := map[string]int{}
	var all []Opening
	for _, m := range p.msgs {
		d := p.decisions[m.ID]
		if _, under := p.deliver[m.ID]; under || !d.due || d.folder == "" || d.Next.Action != NewSession || p.in.Folders[d.folder].Disabled {
			continue
		}
		if again := p.in.Folders[d.folder].NotBefore; again.After(p.in.Now) {
			p.look(again)
			continue
		}
		if i, ok := at[d.batch]; ok && d.batch != "" {
			all[i].Messages = append(all[i].Messages, m.ID)
			continue
		}
		at[d.batch] = len(all)
		all = append(all, Opening{d.folder, []string{m.ID}, d.oneLine})
	}
	p.plan.Openings = all[:min(len(all), p.free)]
}

// stops plans the end of the new sessions that were given nothing: each once its one turn
// is over for long enough that every hook of it was heard, where nothing is on its way there
// and the tool's own record has it idle.
func (p *Planner) stops() {
	busy := map[string]bool{}
	for _, r := range p.in.Rows {
		busy[r.Session] = true
	}
	for _, m := range p.msgs {
		busy[m.Session] = true
	}
	for a, s := range p.sessions {
		if !s.Blank || !s.Opened || !s.Open || busy[a] || p.line[a] || len(s.Before) > 0 || !s.Turn.Began.IsZero() && s.Turn.Runs() {
			continue
		}
		last := s.Turn.Ended
		if s.Turn.Began.IsZero() { // it never had a turn
			last = s.Signalled
		}
		switch over := last.Add(p.in.Waits.Ack); {
		case over.After(p.in.Now):
			p.look(over)
		case p.in.Records == RecordsUnread:
			p.plan.NeedRecords = true
		case p.in.Records == RecordsRead && p.status(s) == StatusIdle:
			p.plan.Stops = append(p.plan.Stops, a)
		default:
			p.look(p.in.Now.Add(p.in.Waits.Retry))
		}
	}
	slices.Sort(p.plan.Stops)
}
