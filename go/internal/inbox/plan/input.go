// Package plan computes what nestbox does next with the inbox's messages: which
// come into which session, how and when, what is asked about, which new session
// opens, what an extension is handed, what the user is told of, and when to look
// again. Everything it goes by stands in Input, and it does nothing but answer:
// it has no clock, no file, no table and no socket. So the list, the answer to a
// sender and what a hook gives say the same, and after a restart of the warden
// the same input gives the same plan.
package plan

import (
	"slices"
	"time"

	"nestbox/internal/core/turns"
	"nestbox/internal/inbox/items"
	"nestbox/internal/schedule"
)

// Input is all that a plan goes by.
type Input struct {
	Now   time.Time
	Zone  *time.Location
	Waits Waits
	// Account is the account in use; "" while none is known, and then every
	// message and session counts as its own.
	Account string

	// Messages are the unread ones, and the read ones of which a row stands.
	Messages []Message
	// Rows are how far what was begun with them is.
	Rows []Row

	// Lists are the folders' own lists, and Default the host's.
	Lists   map[string]List
	Default List

	Folders map[string]Folder // the listed folders and the entry, by short name
	// Sessions are those that nestbox brings something into: of the folders'
	// services and those it opened itself, the ended ones too. One opened by
	// hand is none of them.
	Sessions []Session
	Records  Records
	Limit    Limit
	// Versions are the versions of Claude Code of which something is known; a
	// session goes by the one it runs.
	Versions map[string]Version

	// Jobs says that nestbox does something that may not be cut short, such as a switch
	// of versions: no notice begins a turn meanwhile.
	Jobs bool

	// Opening are the addresses of the new sessions that are being opened, whatever became of
	// their messages.
	Opening []string
	// Heard is since when the hooks that ran while no warden did are read, as far as this
	// one waited for them: before that no new session counts as one that did not open.
	Heard time.Time
	// NewSessions is how many new sessions work on their messages at a time.
	NewSessions int
	// WaitingAfter is how long a message waits for its session until it counts
	// as unclaimed; 0 is never.
	WaitingAfter time.Duration

	Handing Handing
	Notices Notices
	// Tried are the lines and openings that were begun for a message and did not end what
	// they were for, as far as is known.
	Tried []Tried
}

// Tried says how often in a row something was begun for a message, or for what a notice
// tells of, and when last. Session is where, "" for new sessions.
type Tried struct {
	Kind          Kind
	What, Session string
	Times         int
	At            time.Time
}

// Waits are the fixed times and numbers a plan goes by.
type Waits struct {
	Ack      time.Duration // a text not reported by then may have been received, a line without its hook was not taken
	Retry    time.Duration // how soon what waits for a session is looked at again
	Wake     time.Duration // how long a session is without a hook that waits before its line goes to its socket
	Lost     time.Duration // a question that was lost is asked again no sooner
	Limit    time.Duration // how long a usage limit holds whose end is not known
	PassOver time.Duration // how long a session that did not take a line is passed over
	Settle   time.Duration // how long after a sign of a session Claude Code's record of it can still have the state before
	Resume   time.Duration // how long after its end Claude Code still resumes a session
}

// Message is a message that waits or whose row stands.
type Message struct {
	items.Message
	ID string
	// Session, of items.Message, is also the new session that was opened for it,
	// from the moment that session is known; the folder stays the message's own.

	// Arrived is when it was received or, where that is later, when it was
	// reassigned or marked unread.
	Arrived time.Time
	Expires time.Time // zero: never
	Account string    // the account it belongs to; "" for none
	// Extension is the extension it is for; nothing else of its delivery counts
	// then.
	Extension string
	Read      bool
	Answered  bool
	// Unclaimed is why it is not sent by itself, as it was stored: BrokenOff,
	// MaybeReceived, PutOff or OpenFailed. The other reasons are the plan's.
	Unclaimed Unclaimed
	// LineGiven says that a session had its one line of it already.
	LineGiven bool
}

// Reason is why a message is unclaimed.
type Reason string

// The reasons.
const (
	NeedsSession  Reason = "needs_session"
	SessionGone   Reason = "session_gone"
	OpenFailed    Reason = "open_failed"
	MaybeReceived Reason = "maybe_received"
	BrokenOff     Reason = "broken_off"
	PutOff        Reason = "put_off"
	Waiting       Reason = "waiting" // it has a session and a next step, and waits for long
)

// Unclaimed is a reason with the session it is about.
type Unclaimed struct {
	Reason  Reason
	Session string
	Since   time.Time // of a stored one
}

// List is a delivery list, and since when each of its items stands in it.
type List struct {
	items.List
	Since []time.Time
}

func (l List) since(i int) time.Time {
	if i < 0 || i >= len(l.Since) {
		return time.Time{}
	}
	return l.Since[i]
}

// Kind is what a row is about.
type Kind string

// The kinds of row.
const (
	KindItem     Kind = "item" // a hand-over to an extension
	KindDelivery Kind = "delivery"
	KindQuestion Kind = "question"
	KindNotice   Kind = "notice"
	// KindNew is the opening of a session, of which no row is.
	KindNew Kind = "new"
)

// Stage is how far a row is.
type Stage string

// The stages. A delivery goes from Sent to Given, a question from Sent over
// Handed to Shown, or to Lost until it is asked anew. What has ended has no row.
const (
	Sent   Stage = "sent"   // the line is written, no hook has answered it
	Handed Stage = "handed" // the hook has the text
	Given  Stage = "given"  // the text was reported delivered
	Shown  Stage = "shown"  // the question's box was seen
	Lost   Stage = "lost"   // the question's box is gone without an answer
)

// Row is one row of progress: of a message, for one receiver and one kind.
type Row struct {
	Message string // "" of a notice
	Session string // the session's address
	Kind    Kind
	Stage   Stage
	At      time.Time // when it came to this stage
	// New says that the session was opened for it; the line begins its first turn.
	New     bool
	Woke    bool      // the line went by the hook that waits in the session
	OneLine bool      // of a delivery: one line was given, not the message
	Next    time.Time // of KindItem: when it is tried again; zero is at once. With New: when the line was given
}

// Folder is what a plan has to know of a folder or the entry.
type Folder struct {
	// OtherAccount says that its service runs under an account that is not in
	// use.
	OtherAccount bool
	Disabled     bool // nothing starts a turn there
	Closed       bool // Claude Code's settings keep out what comes from outside, so nestbox begins none either
	// NotBefore is when a new session can be tried there again, where the last one could not
	// be opened for now.
	NotBefore time.Time
	// SenderOnly says that its sessions are given only number and senders.
	SenderOnly bool
}

// Session is a session as a plan looks at it.
type Session struct {
	Address string // without the host: git/3
	Folder  string
	Account string
	Version string // of Claude Code
	Open    bool   // it runs
	// Archived and Ended say that nothing resumes it; Ended is said by the time
	// alone, and counts for nothing while its account is not in use.
	Archived, Ended bool
	Stopped         time.Time // when it stopped running, where it does not
	Opened          bool      // nestbox opened it for messages
	Waits           bool      // its hooks told that it waits for the user
	// Blank says that nestbox opened it for messages of which it was given none, and that the
	// user never wrote there.
	Blank bool
	// OfUser says that its newest turn is one that the user began.
	OfUser bool
	// Awaited says that its service was started with it, so that it opens by
	// itself; until AwaitedUntil, zero while that is not known yet.
	Awaited bool
	// AtStop says that it was open until its service stopped, or that it is open.
	AtStop       bool
	AwaitedUntil time.Time

	// Status and Socket are Claude Code's own record of an open session.
	Status Status
	Socket string
	// Takes says that it takes a line of nestbox's: by its mode, the settings
	// in force and the settings file its service runs with.
	Takes   bool
	DontAsk bool // its mode denies a question
	// Hook says that a hook of nestbox's waits there, by which it can be woken; where none
	// does, HookGone is since when. Closed says that settings keep out what comes from
	// outside, a wake too.
	Hook     bool
	HookGone time.Time
	Closed   bool

	// Turn is its newest turn, Before are those before it, the oldest first.
	Turn   Turn
	Before turns.List
	// Spoke is the user's last prompt there. An answer to a box is none: what it
	// was is stored with the question itself.
	Spoke     time.Time
	Signalled time.Time // its newest hook signal
	// NotGiven is when a line was last tried there that could not be given, and Again when
	// the next can be; a sign of the session or a start of its service since ends both. Shut
	// says that its socket did not take it, so it is passed over until then.
	NotGiven, Again time.Time
	Shut            bool
	// LineLost is when the last line was written that it did not take, BoxLost when it last took
	// one and showed no question; ServiceStarted ends both.
	LineLost, BoxLost, ServiceStarted time.Time
	// Looked says that the inbox was listed or read there in this turn.
	Looked bool
	// LookedAtEvents says that the events were listed there in this turn.
	LookedAtEvents bool
	// NoRecord says that its version of Claude Code keeps no record of it that can be read.
	NoRecord bool
	// Limit is a usage limit that its own newest turn met, whatever others do since.
	Limit Limit
}

// turnAt is the turn in which the session was given something at the time; false where
// none is known. An interrupt can come while the hook that gives the text still runs.
func (p *Planner) turnAt(s *Session, at time.Time) (Turn, bool) {
	all := append(slices.Clone(s.Before), s.Turn)
	t, ok := all.At(at)
	return t, ok || !t.Runs() && !t.Began.IsZero() && at.Sub(t.Ended) <= p.in.Waits.Ack
}

// Status is what a session does, by Claude Code's own record; "" where the
// record does not say.
type Status string

// The statuses.
const (
	StatusIdle Status = "idle"
	StatusBusy Status = "busy"
	StatusWait Status = "waiting" // for the user
)

// Turn is a session's turn. One whose end no hook told is ended by what the session's
// transcript says, or by the time.
type Turn = turns.Turn

// The ends of a turn that say that it was not broken off.
func well(e turns.End) bool { return e == turns.Usual || e == turns.Recorded }

// Records says whether Claude Code's records of the open sessions are in the
// input.
type Records int

// The states of the records.
const (
	RecordsUnread     Records = iota // nobody looked; the plan says when it needs them
	RecordsRead                      //
	RecordsUnreadable                // no line is written
)

// Limit is a usage limit, of the account or of what a session runs with.
type Limit struct {
	Met   bool
	Since time.Time
	Reset time.Time // zero: not known
}

// Version is whether a version of Claude Code takes nestbox's line, by its socket and by the
// hook that waits, and shows the question it asks for.
type Version struct{ Line, Wake, Question Ability }

// Ability is what is known of a version's ability. No with Tried says when a
// message last tried it all the same.
type Ability struct {
	No    bool
	Tried time.Time
}

// Handing is what the hand-over to extensions goes by.
type Handing struct {
	Running  map[string]string // by extension: the message it has now
	Parallel int               // how many at a time, of all extensions
}

// Notices are the settings of the two notices and what they tell of.
type Notices struct {
	Inbox, Events Notice
	Open          []Event // the open events that need the user
	Told          []Told
}

// Notice is the setting of one notice.
type Notice struct {
	Turn, Automatic, Scheduled bool // its ways; none: off
	From                       items.Field[items.Sender]
	Codes                      items.Field[string]
	Folders                    []string // of Turn; none: all
	Timing                     schedule.Schedule
	ShowIn                     string    // the session that tells, without the host
	Repeat                     Repeat    // the zero value is each way's own
	Since                      time.Time // since when it is set so
	Done                       time.Time // the last time of Timing that is done with
	Untimed                    bool      // Scheduled is set and Timing is not
	Waits                      time.Time // the time of Timing that waits for its session to be idle
}

// On says that the notice is told in some way.
func (n Notice) On() bool { return n.Turn || n.Automatic || n.Scheduled }

// Repeat is when what was told is told again.
type Repeat struct {
	Always, Once bool
	Every        time.Duration
}

// Event is an open event.
type Event struct {
	ID, Code string
	Opened   time.Time
}

// Told is that something was told.
type Told struct {
	What    string // the message's or the event's id
	Way     string // items.NextTurn, items.Automatic or items.Scheduled
	Session string // of items.NextTurn: where; else ""
	At      time.Time
}
