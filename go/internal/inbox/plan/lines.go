package plan

import (
	"maps"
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

// byHook says that a line reaches the session by the hook that waits there, or will in a
// moment: one that woke its session is followed by another, and none counts as missing for
// a while. Else its line goes to its socket.
func (p *Planner) byHook(s *Session) (is, now bool) {
	if v := p.in.Versions[s.Version].Wake; v.No && !p.tries(v) {
		return false, true
	}
	if s.Hook {
		return true, true
	}
	if end := s.HookGone.Add(p.in.Waits.Wake); end.After(p.in.Now) {
		return true, false
	}
	return false, true
}

// refuses says why no line of the kind is written to the session, whatever it
// does now; "" where one can be. What it would bring comes in at the user's next
// turn there.
func (p *Planner) refuses(s *Session, kind Kind) Why {
	if p.lacks(s, kind) {
		return WhyVersion
	}
	return p.refusesNow(s, kind)
}

// lacks says that the session's version does not take the kind of line.
func (p *Planner) lacks(s *Session, kind Kind) bool {
	v := p.in.Versions[s.Version]
	hook, _ := p.byHook(s)
	return v.Line.No && !hook || kind == KindQuestion && v.Question.No
}

// refusesNow is refuses but for the version.
func (p *Planner) refusesNow(s *Session, kind Kind) Why {
	passed := func(lost time.Time) bool {
		end := lost.Add(p.in.Waits.PassOver)
		if lost.IsZero() || s.ServiceStarted.After(lost) || !end.After(p.in.Now) {
			return false
		}
		p.look(end)
		return true
	}
	hook, _ := p.byHook(s)
	switch {
	case kind == KindQuestion && s.DontAsk:
		return WhyDenied
	case s.Closed:
		return WhyClosed
	case !s.Takes && !hook:
		return WhyLine
	case !hook && (s.Shut && p.heldBack(s) || passed(s.LineLost)), kind == KindQuestion && passed(s.BoxLost):
		return WhyPassed
	case p.in.Records == RecordsUnreadable || s.NoRecord:
		return WhyRecord
	}
	return ""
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

// tries says that a version that takes no line, or shows no question, may be
// tried once more now.
func (p *Planner) tries(a Ability) bool {
	if !a.No {
		return true
	}
	next := a.Tried.Add(p.in.Waits.PassOver)
	p.look(next)
	return !next.After(p.in.Now)
}

// able says that a line of the kind can be written to the session now, but for
// its version.
func (p *Planner) able(s *Session, kind Kind) bool {
	if p.refusesNow(s, kind) != "" {
		return false
	}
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
	hook, now := p.byHook(s)
	if st := p.status(s); !hook && s.Socket == "" || st != StatusIdle && (st != StatusBusy || kind != KindDelivery) {
		wait := p.in.Waits.Retry
		if st != StatusWait && (s.Turn.Began.IsZero() || !s.Turn.Runs()) && s.Signalled.Add(p.in.Waits.Settle).After(p.in.Now) {
			wait = p.in.Waits.Settle / 10 // it opened, or its turn ended, just now
		}
		p.look(p.in.Now.Add(wait))
		return false
	}
	if !now {
		p.look(s.HookGone.Add(p.in.Waits.Wake))
	}
	return now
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
		hook, _ := p.byHook(s)
		v, trial := p.in.Versions[s.Version], p.lacks(s, l.Kind)
		if trial && (tried[s.Version] || !hook && !p.tries(v.Line) || l.Kind == KindQuestion && !p.tries(v.Question)) || !p.able(s, l.Kind) {
			return false
		}
		if hook && v.Wake.No {
			if tried[s.Version] {
				return false
			}
			trial = true
		}
		tried[s.Version] = tried[s.Version] || trial
		written[l.Session] = true
		l.Socket, l.Woke = s.Socket, hook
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
// messages. Such a one is idle until then, so where its hook waits nothing else is asked.
func (p *Planner) firsts() {
	for _, address := range slices.Sorted(maps.Keys(p.fresh)) {
		s, rows := p.sessions[address], p.fresh[address]
		p.line[address] = true
		// Its hook comes a moment after the session.
		for _, at := range []time.Time{rows[0].At, s.Signalled} {
			if at.After(s.HookGone) {
				s.HookGone = at
			}
		}
		hook, now := p.byHook(s)
		if !rows[0].Next.IsZero() { // its wake was lost
			hook, now = false, true
		}
		switch {
		case !s.Open || s.Closed:
			continue
		case !now:
			p.look(s.HookGone.Add(p.in.Waits.Wake))
			continue
		case hook:
		case p.in.Records == RecordsUnread:
			p.plan.NeedRecords = true
			continue
		case s.Socket == "":
			p.look(p.in.Now.Add(p.in.Waits.Ack / 10)) // its record comes in a moment
			continue
		}
		l := Line{Kind: KindDelivery, Session: address, Socket: s.Socket, Woke: hook, New: true, Began: rows[0].At}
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
		d.Next = &Step{Action: KeptOut, Why: WhyClosed}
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
// and Claude Code's own record has it idle.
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
