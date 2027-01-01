// Package reach is what stands between the inbox and the tool whose sessions it brings
// messages into. The inbox has what a message is, whom it is for and what became of it; a Way
// has what one tool can do: begin a turn, give a text to a session, show the user something,
// ask them. Each is asked by the other in the words of this package, which name no tool.
package reach

import (
	"context"
	"errors"
	"strconv"
	"time"

	"nestbox/internal/core/records"
)

// Kind is what nestbox begins a turn for.
type Kind string

// The kinds.
const (
	Delivery Kind = "delivery" // messages come in by themselves
	Question Kind = "question" // the session asks the user whether messages come in
	Notice   Kind = "notice"   // the session tells the user of what nobody has
)

const (
	// Retry is how soon what waits for a session is looked at again.
	//
	//nestbox:fixed question_retry
	Retry = time.Minute
	// PassOver is how long a session that did not do what it was asked to is passed over.
	//
	//nestbox:fixed inbox_pass_over
	PassOver = 24 * time.Hour
)

// ID is the id of the turn that is begun at t, by which it is known again.
func ID(t time.Time) string { return strconv.FormatInt(t.UnixMilli(), 36) }

// Status is what an open session does, by the tool's own record.
type Status string

// The statuses; "" where the record does not say.
const (
	Idle    Status = "idle"
	Busy    Status = "busy"
	Waiting Status = "waiting" // for the user
)

// ErrNotNow is what a Way gives where a session was in another state by then: its next change
// or a short while brings another.
var ErrNotNow = errors.New("the session is no longer in a state in which it takes the line")

// Way is a tool as the inbox reaches its sessions.
type Way interface {
	// Has says whether the sessions of the folder's service are the tool's.
	Has(folder string) bool
	// Read reads the tool's own records of its open sessions. It runs in a worker.
	Read(ctx context.Context) (State, error)
	// Reading gives how the sessions can be reached, all by one reading; state is what Read
	// gave, nil while nobody looked.
	Reading(state State) func(Session) Here
	// Closed says that settings keep out of the folder's sessions what comes from outside.
	Closed(folder string) bool
	// Opens says whether the tool can open a session for messages, as far as is known.
	Opens() bool
	// Limited says that a turn that failed with the class met a usage limit.
	Limited(class string) bool
	// Begin has a session begin a turn, or take the messages into the one that runs. done
	// gets, in the loop, why it was not asked to, or nil; it can be called before Begin returns.
	// false: not now, and done is not called.
	Begin(b Begin, done func(error)) bool
	// Missed tells that a session did not do what it was asked to.
	Missed(m Missed)
	// Mode is a session's permission mode by the tool's word for it, for "" the one that the
	// folder's sessions start in.
	Mode(folder, word string) Mode
	// Begins says whether nestbox can begin turns in the session now, and whether it can from
	// the next start of its service on.
	Begins(s Session) (now, later bool)
	// LetsOthersIn says that a service of the folder that lets nestbox begin turns lets in what
	// other sessions send by the tool's own means too, where permission questions are skipped.
	LetsOthersIn(folder string) bool
	// Text is a text for the session.
	Text(w Words) string
	// Says is a reason in words, for the user.
	Says(why Why) string
}

// Mode is a permission mode, in the tool's Word for it.
type Mode struct {
	Word   string
	Stops  bool // a turn stops at each permission question
	Skips  bool // it asks none
	Denies bool // it denies a question to the user, nestbox's too
}

// State is what a tool keeps of its open sessions, as Read found it; only the Way reads it.
type State any

// Session is a session that a Way is asked about.
type Session struct {
	Record records.SessionRecord
	Talk   records.Talk
	// Own is the number of one that nestbox opened, 0 for a session of the service.
	Own int
}

// Here is how a session can be reached.
type Here struct {
	Status Status
	// Grace is how long after its first sign a session that was opened for messages can take
	// until it is asked to begin its first turn.
	Grace time.Duration
	Can   func(Ask) Answer
}

// Ask asks whether a session can be asked for something now.
type Ask struct {
	Now  time.Time
	Kind Kind
	// Missed is when it last did not begin a turn that it was asked for in a way that the
	// user sees, NoBox when it last began one and asked the user nothing. A start of its
	// service since, at Started, ends both.
	Missed, NoBox, Started time.Time
	// Shut: it could not be reached in a way that the user sees, a while ago, and is not tried
	// that way now.
	Shut bool
	// First: it was opened for messages, Since, and had no turn yet. Again: it was asked
	// before, in a way that the user does not see, and did not begin.
	First, Again bool
	Since        time.Time
}

// Answer is the answer to it.
type Answer struct {
	// Why is why it takes none, whatever it does now; "" where it can.
	Why Why
	// May: it can be asked once what it does allows it: where Why is "", or for a try.
	May bool
	// Trial: its version of the tool counts as not doing it, and this would be a try. Version
	// names that; one session at a time tries for all of a version.
	Trial   bool
	Version string
	// Ready: it can be asked at this moment, else maybe At. Blind: what it does needs no look.
	Ready, Blind bool
	At           time.Time
	// Unseen: the user sees nothing of what asks it. Denied: its mode denies the question that
	// was asked about, whatever else is so.
	Unseen, Denied bool
	// Look is when the answer can be another; zero for no certain time.
	Look time.Time
}

// Why is a reason of a tool's.
type Why string

// The reasons.
const (
	NoWay     Why = "no_line"      // nothing begins a turn there, or not before a start of its service
	KeptOut   Why = "closed"       // settings keep out what comes from outside
	PassedBy  Why = "line_lost"    // it did not do what it was asked last
	NoVersion Why = "version"      // its version of the tool does not do it
	NoRecord  Why = "no_record"    // what it does cannot be read
	Denied    Why = "question_off" // its mode denies the question
)

// Begin asks for a turn.
type Begin struct {
	Session, Folder string // the session's id and its folder
	Kind            Kind
	ID              string // of the turn (ID)
	Messages        int
	Unseen          bool // as the answer had it
	First           bool // the session's first
}

// Missed is what a session did not do: begin the turn, or with NoBox ask the user in it.
type Missed struct {
	Session, Folder string
	NoBox, Unseen   bool
}

// Words says which text a session is given, and what of it is not the same each time.
type Words struct {
	Case Case
	// Of an Asking: how many messages, the senders in words, and whether the session is told
	// only this of them.
	Messages int
	Senders  string
	OnlyTold bool
}

// Case is which text.
type Case int

// The texts. The first three stand above messages.
const (
	Delivered  Case = iota // messages came in, in a turn of nestbox's
	OpenedFor              // the session was opened for them
	Joined                 // they came into a turn that ran
	NoDelivery             // nothing is to be brought in any more
	Elsewhere              // the user wants them, and none is left
	Asking                 // the user is to be asked
	NoQuestion             // there is nothing to ask about any more
)

// Inbox is what a Way tells the inbox of its sessions, and asks it. All of it is called in the
// loop.
type Inbox interface {
	// Asked says whether a question of nestbox's stands in the session or was answered in
	// this turn.
	Asked(session string) bool
	// Began: a turn began, or one that ran was given something.
	Began(t Turn)
	// Ended: a turn is over.
	Ended(e End)
	// Boxed: a question stands before the user. It says whether that counted for nestbox's.
	Boxed(b Box) bool
	// Answered: the user answered one.
	Answered(a Answered)
	// Give is what the session is given now.
	Give(m Moment) Gift
	// Arrived: the text of that id reached the session. Look is called after it.
	Arrived(session, id string)
	// Show is what the user is to be shown now.
	Show(p Place) Shown
	// Seen: what was given for that id was shown.
	Seen(session, id string)
	// Look: more can be reached than before.
	Look()
}

// Turn is one that began.
type Turn struct {
	Session, Folder string
	At              time.Time
	User            bool // the user's own words began it
	// Kind and ID are of the one that nestbox began, "" for any other.
	Kind Kind
	ID   string
}

// End is how a turn ended.
type End struct {
	Session, Folder string
	At              time.Time
	// Usual: neither failed nor broken off. BrokenOff: by the user.
	Usual, BrokenOff bool
}

// Box is a question before the user.
type Box struct {
	Session string
	At      time.Time
	Ours    bool // its words are nestbox's; else nothing says that it is not
}

// Answered is an answer of the user's.
type Answered struct {
	Session string
	At      time.Time
	// Ours says that the question was nestbox's, Other that it was one of the session's own;
	// neither where the answer does not tell.
	Ours, Other bool
	Brings      bool // the messages are to come in; any other answer puts them off
}

// Moment is one at which a session can be given a text: at the beginning of a turn, or with
// After after an answer.
type Moment struct {
	Session, Folder string
	ID              string // of this text
	After           bool
	Login           bool // the login was read for it
}

// Gift is the text: Fill makes it, of so many characters at most, and what it holds counts as
// given then. nil for none. Login: the login is to be read first.
type Gift struct {
	Login bool
	Fill  func(room int) string
}

// Place is where the user can be shown something: with End once a turn has ended, else at a
// text of the session's.
type Place struct {
	Session, Folder string
	ID              string // of what is shown
	End             bool
	Above, Below    bool // of a text: what can stand there
	EndOnly         bool // the user is shown nothing at this session's texts
}

// Shown is that: the messages that came in, each as text, a line for those left out, and the
// notices.
type Shown struct {
	Messages     []string
	More, Notice string
}
