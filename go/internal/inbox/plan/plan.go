package plan

import (
	"slices"
	"strings"
	"time"

	"nestbox/internal/core/reach"
	"nestbox/internal/inbox/items"
)

// Action is the next step with a message, by the word that JSON has for it.
type Action string

// The actions.
const (
	NextTurn     Action = "next_turn"
	Now          Action = "automatic"
	At           Action = "scheduled"
	Ask          Action = "ask"
	NewSession   Action = "new_session"
	Expires      Action = "expires"
	Retry        Action = "retry"
	Queued       Action = "queued"
	OtherAccount Action = "other_account"
	NeedsRestart Action = "needs_restart"
	YourAnswer   Action = "your_answer"
	WhenOpen     Action = "when_open"
	Manual       Action = "manual"
	KeptOut      Action = "kept_out"
)

// Why says more of a step than its word does, for whoever reads the message
// alone.
type Why = reach.Why

// The reasons beside a step.
const (
	WhyHeld  Why = "held"        // its item is of another version or written wrongly
	WhyLimit Why = "usage_limit" // the usage limit is met
	WhyTold  Why = "told"        // its one line was given
	WhyVain  Why = "in_vain"     // the turns begun for it did not bring it in
)

// Step is what nestbox does next with a message.
type Step struct {
	Action Action
	At     time.Time // zero where no time is known
	Why    Why
	// Behind are the new sessions that all wait for the user while the message
	// waits for its own.
	Behind []string
}

// ComesIn says that the message comes into a session, or is told of there,
// without anybody asking for it.
func (s *Step) ComesIn() bool {
	return s != nil && s.Action != Manual && s.Action != Expires && s.Action != KeptOut
}

// Decision is what a plan says of one message.
type Decision struct {
	// Item is the index of the item that decides for it, -1 for none, in the
	// list of the folder List, "" for the host's default.
	List string
	Item int
	// Session is the one it waits for, or the one its reason is about.
	Session string
	// Unclaimed is why nobody has it; "" where it has a step and has not waited
	// for long.
	Unclaimed Reason
	Next      *Step
	// Unsure says that the tools' records of the sessions, which nobody read
	// for this plan, can make the step another.
	Unsure bool

	way     string
	due     bool // its moment has come
	oneLine bool
	folder  string // of a new session
	batch   string // the messages that go into one new session together
}

// Folder is the folder in whose sessions it waits to come in, or that of a new one; "" for none.
func (d Decision) Folder() string {
	if d.folder != "" {
		return d.folder
	}
	folder, _, _ := strings.Cut(d.Session, "/")
	return folder
}

// comes says that the message is one that a turn can bring in.
func (d Decision) comes() bool {
	return d.Next != nil && d.due && (d.Unclaimed == "" || d.Unclaimed == Waiting) && d.Next.Action != Manual &&
		d.Next.Action != OtherAccount && d.Next.Action != NeedsRestart && d.folder == ""
}

// Outcome is how something that was begun has ended.
type Outcome string

// The outcomes.
const (
	Settled       Outcome = "settled"
	WasBrokenOff  Outcome = "broken_off"
	WasUnreported Outcome = "maybe_received"
	WasPutOff     Outcome = "put_off"
	HasExpired    Outcome = "expired"
	NotOpened     Outcome = "open_failed"
	NotTaken      Outcome = "not_taken" // no hook answered the line; the messages are due as before
	NoBox         Outcome = "no_box"    // the line was taken and no question shown; the same
	WasLost       Outcome = "lost"      // a question's box is gone unanswered; its rows stay, as Lost since then
	Over          Outcome = "over"      // a question of which nothing waits any more
	TimePassed    Outcome = "time_passed"
	WaitsAgain    Outcome = "waits_again" // an item brings in by another way what no session could be opened for
	TimeWaits     Outcome = "time_waits"  // a notice's time came, and its session is at work
)

// Change is something the plan found to have ended. Whoever acts on the plan
// stores it first; the plan has counted it already, and says it again until it
// is stored.
type Change struct {
	Outcome Outcome
	Kind    Kind
	Session string
	// Messages are those it is about, and of TimePassed the notice's name.
	Messages []string
	At       time.Time // when it was so
	// Ran, of NotTaken and NoBox, says that the session ran all the while in a mode that
	// does what was asked: a stop of it, or of its service, loses a line that it had, and
	// says nothing of its version.
	Ran bool
	// Unseen, of NotTaken, says that the line went a way that the user does not see. Ran says
	// then that no turn ran as it did: one that is kept for a question is lost with it.
	Unseen bool
}

// Line is a line to write to a session now.
type Line struct {
	Kind    Kind // KindDelivery, KindQuestion or KindNotice
	Session string
	// Unseen says that the user sees nothing of it.
	Unseen bool
	// New says that it begins the first turn of a session that was opened for the messages,
	// since Began, by which its id is made.
	New   bool
	Began time.Time
	// What are the messages that the turn is for: that a delivery brings in,
	// that a question names, or that a notice tells of; of the notice of events
	// the events.
	What   []string
	Notice string // NoticeInbox or NoticeEvents
	For    time.Time
}

// Opening is a new session to open now.
type Opening struct {
	Folder   string
	Messages []string
	// OneLine says that it is told only how many they are and from whom.
	OneLine bool
}

// Plan is what to do now and when to look again.
type Plan struct {
	Decisions map[string]Decision // of every message that is shown and waits
	Changes   []Change
	Lines     []Line
	Openings  []Opening
	// Stops are the new sessions to end now, since they are for nothing.
	Stops []string
	// Hand are the messages to hand to their extensions now, and Asked, by extension, those
	// that its program is given when it asks, what it was given before among them.
	Hand  []string
	Asked map[string][]string
	// NeedRecords says that the tools' records of the sessions are needed to
	// go on; the plan is to be asked again with them.
	NeedRecords bool
	// Look is when to look again if nothing changes before; zero: never.
	Look time.Time
}

// Planner answers from one input.
type Planner struct {
	in        Input
	zone      *time.Location
	sessions  map[string]*Session
	deliver   map[string]Row    // by message: its delivery
	line      map[string]bool   // sessions with a line, or a text, on its way
	asked     map[string]*asked // by session
	putOff    map[string]bool   // sessions where something put off waits
	msgs      []Message         // by arrival, the changes counted
	at        map[string]int    // by id, in msgs
	decisions map[string]Decision
	bySession map[string][]string // the messages that a turn of the session can bring in, by arrival
	fresh     map[string][]Row    // the sessions opened for messages that wait for the line of their first turn
	begun     map[string]bool     // the new sessions whose first turn runs and whose hook has not asked for its text yet
	tried     map[tryOf]Tried
	free      int      // how many new sessions may open
	working   int      // the new sessions in the turn of their messages
	behind    []string // the new sessions, where all of them wait for the user
	plan      Plan
}

// New reads the input. It keeps nothing of it but for the answers.
func New(in Input) *Planner {
	p := &Planner{in: in, zone: in.Zone, sessions: map[string]*Session{}, deliver: map[string]Row{}, line: map[string]bool{},
		asked: map[string]*asked{}, begun: map[string]bool{}, fresh: map[string][]Row{}, tried: map[tryOf]Tried{}, putOff: map[string]bool{}, at: map[string]int{}, decisions: map[string]Decision{}, bySession: map[string][]string{}}
	if p.zone == nil {
		p.zone = time.UTC
	}
	for _, s := range in.Sessions {
		p.sessions[s.Address] = &s
	}
	p.msgs = slices.Clone(in.Messages)
	slices.SortStableFunc(p.msgs, func(a, b Message) int { return a.Arrived.Compare(b.Arrived) })
	for i, m := range p.msgs {
		p.at[m.ID] = i
	}
	for _, t := range in.Tried {
		p.tried[tryOf{t.Kind, t.What, t.Session}] = t
	}
	p.expire()
	p.takeUp()
	p.judge()
	p.takeUp() // what just failed too, so that every place sees the same
	p.countNew()
	for _, m := range p.msgs {
		if m.Extension == "" && p.waits(m) && m.Unclaimed.Reason == PutOff {
			p.putOff[m.Unclaimed.Session] = true
		}
	}
	for i := range p.msgs {
		p.settle(&p.msgs[i])
	}
	return p
}

// takeUp takes the reason off each message for which no session could be opened, once an item
// brings it in by another way or was set anew: from then on it waits like any other, for
// whatever asks. Nowhere else is it asked whether such a message still waits.
func (p *Planner) takeUp() {
	for i := range p.msgs {
		m := &p.msgs[i]
		if m.Unclaimed.Reason != OpenFailed || m.Extension != "" || !p.waits(*m) {
			continue
		}
		if d := p.decide(*m); d.Unclaimed != "" && d.Unclaimed != Waiting || !d.Next.ComesIn() {
			continue
		}
		m.Unclaimed = Unclaimed{}
		p.change(WaitsAgain, "", "", p.in.Now, m.ID)
	}
}

// settle decides for one message and notes what follows for the others.
func (p *Planner) settle(m *Message) {
	if m.Extension != "" || !p.waits(*m) {
		return
	}
	d := p.decide(*m)
	if p.putsOff(m.ID, d) {
		m.Unclaimed = Unclaimed{PutOff, d.Session, p.in.Now}
		p.change(WasPutOff, KindQuestion, d.Session, p.in.Now, m.ID)
		d = p.decide(*m)
	}
	p.decisions[m.ID] = d
	if d.comes() {
		p.bySession[d.Session] = append(p.bySession[d.Session], m.ID)
	}
}

// putsOff says that the message is put off as it comes, with one that waits so
// in its session.
func (p *Planner) putsOff(id string, d Decision) bool {
	return d.way == items.AskFirst && d.comes() && p.putOff[d.Session] && !p.standsFor(d.Session, id)
}

// Plan is what to do now.
func (p *Planner) Plan() Plan {
	out := p.plan
	p.plan = Plan{Changes: slices.Clone(out.Changes), Look: out.Look, NeedRecords: out.NeedRecords}
	p.plan.Decisions = p.decisions
	p.lines()
	p.open()
	p.stops()
	p.hand()
	out, p.plan = p.plan, out
	return out
}

// Next is what the plan says of a message that is being written, for the one
// who sends it; also of the answer that its receiver would write.
func (p *Planner) Next(m Message) Decision {
	if m.Arrived.IsZero() {
		m.Arrived = p.in.Now
	}
	q := *p // asking changes nothing
	if m.Extension != "" {
		return q.waitedItem(m, &Step{Action: Queued})
	}
	d := q.decide(m)
	if q.putsOff(m.ID, d) {
		m.Unclaimed = Unclaimed{PutOff, d.Session, p.in.Now}
		d = q.decide(m)
	}
	return d
}

// Hidden is what comes of an unread message that belongs to another account than the one in
// use, for the extension that wrote it: a plan has no decision for it, since it is shown to
// nobody. What would bring it in does so once that account is in use. False for any other.
func (p *Planner) Hidden(id string) (Decision, bool) {
	m := p.message(id)
	if m == nil || m.Read || m.Extension != "" || !p.other(m.Account) {
		return Decision{}, false
	}
	q := *p // asking changes nothing
	d := q.decide(*m)
	if d.Next.ComesIn() {
		d.Next = &Step{Action: OtherAccount}
	}
	return d, true
}

// waits says that the message is unread and shown under the account in use.
func (p *Planner) waits(m Message) bool { return !m.Read && !p.other(m.Account) }

// other says that the account is known not to be the one in use.
func (p *Planner) other(account string) bool {
	return account != "" && p.in.Account != "" && account != p.in.Account
}

// look notes a time to look again.
func (p *Planner) look(t time.Time) {
	if t.After(p.in.Now) && (p.plan.Look.IsZero() || t.Before(p.plan.Look)) {
		p.plan.Look = t
	}
}

func (p *Planner) change(o Outcome, k Kind, session string, at time.Time, messages ...string) {
	p.plan.Changes = append(p.plan.Changes, Change{Outcome: o, Kind: k, Session: session, Messages: messages, At: at})
}

func (p *Planner) message(id string) *Message {
	i, ok := p.at[id]
	if !ok {
		return nil
	}
	return &p.msgs[i]
}

// expire takes out what is no longer valid. One that a session was given, or is
// being given, goes on.
func (p *Planner) expire() {
	given := map[string]bool{}
	for _, r := range p.in.Rows {
		given[r.Message] = given[r.Message] || r.Kind == KindDelivery && r.Stage != Sent
	}
	p.msgs = slices.DeleteFunc(p.msgs, func(m Message) bool {
		if m.Read || m.Expires.IsZero() || given[m.ID] {
			return false
		}
		if m.Expires.After(p.in.Now) {
			p.look(m.Expires)
			return false
		}
		p.change(HasExpired, "", "", m.Expires, m.ID)
		return true
	})
	clear(p.at)
	for i, m := range p.msgs {
		p.at[m.ID] = i
	}
}

// decide says what is next with one message.
func (p *Planner) decide(m Message) Decision {
	d := Decision{Item: -1}
	row, under := p.deliver[m.ID]
	if under && m.Session == "" {
		m.Session = row.Session // its folder, and with that its list, stays its own
		m.Opened = row.New || p.sessions[row.Session] != nil && p.sessions[row.Session].Opened
	}
	list, ok := p.in.Lists[m.Folder]
	if !ok {
		list = p.in.Default
	}
	d.List, d.Item = list.Folder, list.Decides(m.Message)
	it := items.Item{Way: items.Manual}
	if d.Item >= 0 {
		it = list.Items[d.Item]
	}
	since := list.since(d.Item)

	if m.Unclaimed.Reason == OpenFailed && since.After(m.Unclaimed.Since) {
		p.look(since) // the clock was set back since: from then on the item counts as set anew
	}
	switch u := m.Unclaimed; {
	case u.Reason == PutOff && p.gone(u.Session):
		d.Session, d.Unclaimed = u.Session, SessionGone
		return d
	case u.Reason == BrokenOff, u.Reason == MaybeReceived, u.Reason == PutOff,
		u.Reason == OpenFailed && (d.Item < 0 || it.Session.New && !(since.After(u.Since) && !since.After(p.in.Now))):
		d.Session, d.Unclaimed = u.Session, u.Reason
		return d
	}
	if under && row.New && row.Stage == Sent {
		d.Session, d.Next = row.Session, &Step{Action: NewSession}
		return p.waited(m, d)
	}

	d.way = it.Way
	d.Session = m.Session
	if d.Session == "" {
		d.Session = it.Session.Address
		if d.Session != "" && p.sessions[d.Session] == nil {
			d.Session = "" // it never was: the item keeps the message as Manual
		}
	}
	if d.Session == "" {
		folder := it.Session.Folder
		if folder == "" {
			folder = m.Folder
		}
		if _, listed := p.in.Folders[folder]; !listed || !it.Session.New || it.Way == items.Manual {
			d.Unclaimed = NeedsSession
			return d
		}
		if held, until := p.held(KindNew, m.ID, ""); held && until.IsZero() {
			d.Unclaimed = OpenFailed
			return d
		}
		d.folder = folder
		return p.waited(m, p.anew(m, d, it, since))
	}
	if p.gone(d.Session) {
		d.Unclaimed = SessionGone
		return d
	}
	return p.waited(m, p.into(m, d, it, since))
}

// waited puts the end of the validity in place of a later step, and marks what
// has waited for long.
func (p *Planner) waited(m Message, d Decision) Decision {
	if n := d.Next; !n.At.IsZero() && !m.Expires.IsZero() && !m.Expires.After(n.At) {
		d.Next = &Step{Action: Expires, At: m.Expires}
	}
	if p.in.WaitingAfter > 0 {
		if long := m.Arrived.Add(p.in.WaitingAfter); long.After(p.in.Now) {
			p.look(long)
		} else {
			d.Unclaimed = Waiting
		}
	}
	return d
}

// gone says that nothing brings the session back.
func (p *Planner) gone(address string) bool {
	s := p.sessions[address]
	switch {
	case s == nil || s.Archived:
		return true
	case s.Open:
		return false
	case s.Opened:
		return true
	case p.other(s.Account):
		return false // that it ended by the time alone counts for nothing meanwhile
	case s.Awaited:
		if s.AwaitedUntil.IsZero() || s.AwaitedUntil.After(p.in.Now) {
			p.look(s.AwaitedUntil)
			return false
		}
		return true
	}
	return s.Ended
}

// moment is when the message is due by the item's way; zero for at once, also
// where the clock was set back before its arrival.
func (p *Planner) moment(m Message, it items.Item, since time.Time) time.Time {
	if it.Way != items.Scheduled {
		return time.Time{}
	}
	from := m.Arrived
	if since.After(from) {
		from = since
	}
	return it.Timing.First(from, p.zone)
}

// into decides for a message with a session that is there.
func (p *Planner) into(m Message, d Decision, it items.Item, since time.Time) Decision {
	s := p.sessions[d.Session]
	d.oneLine = it.OneLine || p.in.Folders[s.Folder].SenderOnly
	switch {
	case it.Way == items.Manual:
		d.Next = &Step{Action: Manual}
		if it.Held != "" {
			d.Next.Why = WhyHeld
		}
		return d
	case d.oneLine && m.LineGiven:
		d.Next = &Step{Action: Manual, Why: WhyTold}
		return d
	case p.other(s.Account):
		d.Next = &Step{Action: OtherAccount}
		return d
	case p.in.Folders[s.Folder].OtherAccount:
		d.Next = &Step{Action: NeedsRestart}
		return d
	}
	if at := p.moment(m, it, since); at.After(p.in.Now) {
		p.look(at)
		d.Next = &Step{Action: At, At: at}
		return d
	}
	d.due = true
	if it.Way == items.NextTurn {
		d.Next = &Step{Action: NextTurn}
		return d
	}
	kind := KindDelivery
	if it.Way == items.AskFirst {
		kind = KindQuestion
	}
	if why := p.can(s, kind).Why; why != "" {
		d.Next = &Step{Action: NextTurn, Why: why}
		return d
	}
	_, under := p.deliver[m.ID]
	held, again := p.held(kind, m.ID, s.Address)
	if held = held && !under && p.asked[s.Address] == nil; held && again.IsZero() {
		d.Next = &Step{Action: NextTurn, Why: WhyVain}
		return d
	}
	if kind == KindQuestion {
		if held {
			d.Next = &Step{Action: At, At: again, Why: WhyVain}
			return d
		}
		d.Next = &Step{Action: Ask}
		if p.boxStands(s.Address) {
			d.Next.Action = YourAnswer
		}
		return d
	}
	switch limited, until := p.limited(s.Limit); {
	case !s.Open || p.in.Folders[s.Folder].Disabled:
		d.Next = &Step{Action: WhenOpen}
	case limited && !until.IsZero():
		d.Next = &Step{Action: At, At: until, Why: WhyLimit}
	case limited:
		d.Next = &Step{Action: Now, Why: WhyLimit}
	case p.status(s) == StatusWait:
		d.Next = &Step{Action: YourAnswer}
	case held:
		d.Next = &Step{Action: At, At: again, Why: WhyVain}
	default:
		d.Next, d.Unsure = &Step{Action: Now}, p.in.Records == RecordsUnread
	}
	return d
}

// limited says that the usage limit holds everything that starts a turn, and
// until when where that is known. own is what a session met by itself.
func (p *Planner) limited(own Limit) (is bool, until time.Time) {
	for _, l := range []Limit{p.in.Limit, own} {
		end := l.Reset
		if end.IsZero() {
			end = l.Since.Add(p.in.Waits.Limit)
		}
		if !l.Met || !end.After(p.in.Now) {
			continue
		}
		p.look(end)
		if is = true; l.Reset.After(until) {
			until = l.Reset
		}
	}
	return is, until
}

// ForTurn are the messages that a turn the user begins in the session brings in
// now, by arrival, and which of them as one line.
func (p *Planner) ForTurn(session string) []Bring {
	return p.bring(session, func(id string, d Decision) bool {
		return d.way != items.AskFirst || !p.standsFor(session, id)
	})
}

// ForLine are those that the turn of a delivery's line brings in now.
func (p *Planner) ForLine(session string) []Bring {
	return p.bring(session, func(_ string, d Decision) bool { return d.way == items.Automatic || d.way == items.Scheduled })
}

// ForAnswer are those that the answer to bring them in gives: all that a turn of
// the user's would, what the question named among them, whatever the list says of
// that by now. The question's text counts these.
func (p *Planner) ForAnswer(session string, named ...string) []Bring {
	out := p.bring(session, func(string, Decision) bool { return true })
	s := p.sessions[session]
	if s == nil || p.other(s.Account) || p.in.Folders[s.Folder].OtherAccount {
		return out
	}
	for _, m := range p.msgs {
		_, under := p.deliver[m.ID]
		if !slices.Contains(named, m.ID) || under || !p.waits(m) || m.Unclaimed.Reason != "" ||
			slices.ContainsFunc(out, func(b Bring) bool { return b.Message == m.ID }) {
			continue
		}
		out = append(out, Bring{m.ID, p.in.Folders[s.Folder].SenderOnly})
	}
	slices.SortStableFunc(out, func(a, b Bring) int { return p.at[a.Message] - p.at[b.Message] })
	return out
}

// Bring is a message that comes in.
type Bring struct {
	Message string
	OneLine bool
}

func (p *Planner) bring(session string, takes func(string, Decision) bool) []Bring {
	var out []Bring
	for _, id := range p.bySession[session] {
		d := p.decisions[id]
		if r, under := p.deliver[id]; under && r.Stage != Sent || !takes(id, d) {
			continue
		}
		out = append(out, Bring{id, d.oneLine})
	}
	return out
}

func ids(list []Bring) []string {
	out := make([]string, 0, len(list))
	for _, b := range list {
		out = append(out, b.Message)
	}
	return out
}

// Asked says that the item which decides for a message has the user asked about it.
func (p *Planner) Asked(id string) bool { return p.decisions[id].way == items.AskFirst }
