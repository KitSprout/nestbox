package messaging

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/extform"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// ErrNone is a Inbox's answer for a message it does not hold.
var ErrNone = errors.New("no such message")

// Sender is the session a call comes from, as the warden identified it.
type Sender struct {
	ID, Address, Folder string
	Hand                bool // opened by hand: the folder stands for it, its address is the ID
}

// Out is a message to write: a send, or a reply when ReplyTo is set.
type Out struct {
	From    Sender
	To      string
	Title   string // "" for none
	Body    string
	Labels  []string
	Expires time.Time // zero: valid until handled
	ReplyTo string
	Outside bool // a reply from a session that is not the message's handler: the sending scope applies
}

// Sent is the answer of a write: the message's id, whether the receiver
// subscribes ("subscribed") or the message waits for a query ("waits"), and
// whether the target is on another host, where it is kept and not carried.
type Sent struct {
	ID       string `json:"id"`
	Delivery string `json:"delivery"`
	// Next is what nestbox does next with it; nil when nothing is planned as
	// things stand.
	Next *extform.Next `json:"next"`
	// ReplyNext is the step of an answer from there; nil where it would wait until
	// somebody takes it, and for a reply.
	ReplyNext    *extform.Next `json:"reply_next"`
	NotSupported bool          `json:"not_supported,omitempty"`
	// Each are the answers of a send to several targets, in their order.
	Each []Sent `json:"each,omitempty"`
}

// Remote is how far a message to a person has come, as the inbox extension
// that carries it last said.
type Remote struct {
	State string    `json:"state" doc:"held, delivered, unclaimed, read, done, answered or failed"`
	At    time.Time `json:"at" doc:"when the extension said so"`
	Note  string    `json:"note,omitempty" doc:"what it said with it"`
}

// The reasons of an unread message that no session gets by itself any more, as they
// are stored.
const (
	BrokenOff = "broken_off" // the turn in which a session had it was broken off
	PutOff    = "put_off"    // the user put it off at the question
	// MaybeReceived: a session was given it and did not say that it got it.
	MaybeReceived = "maybe_received"
)

// Reason is why nobody has an unread message: the word that a list has for it, what that
// means and what the user can do, as they are told it; and both for the session that sent it.
type Reason struct{ Word, Means, Todo, sender string }

// Reasons are the reasons in words, by the word that JSON has.
var Reasons = map[string]Reason{
	"needs_session": {"needs session", "no session is named for it.", "Ask for it in the session that should take it.",
		"no session is named for it; the user can ask for it in the session that should take it"},
	"session_gone": {"session gone", "its session is archived or has ended.", "Ask for it in another session.",
		"its session%s is archived or has ended; the user can ask for it in another session"},
	PutOff: {"put off", "you chose Later.", "Ask for it in its session.",
		"the user chose Later when asked about it; they can ask for it in its session%s"},
	"open_failed": {"open failed", "no new session could be opened.", "Ask for it in any session.",
		"no new session could be opened for it; the user can ask for it in any session"},
	BrokenOff: {"broken off", "its turn ended early; part of it may be done.", "Ask in its session, or in another if it is archived or has ended.",
		"the turn that had it ended early, so part of it may be done; the user can ask in its session%s, or in another if that is archived or has ended"},
	MaybeReceived: {"maybe received", "it was sent, but its session did not report it.", "Ask there.",
		"it was given to its session%s, which did not report it; the user can ask there"},
	reasonWaiting: {"waiting for long", "", "", ""},
}

const reasonWaiting = "waiting"

// The codes of these reasons.
const (
	ExtensionRemoved = "extension_removed"
	NoLongerTaken    = "no_longer_taken" // no entry of the extension's manifest takes it
)

// failures are the reasons of nestbox's own for which an extension was not given a
// message, by their codes, in words.
var failures = map[string]string{
	ExtensionRemoved: "the extension was removed",
	NoLongerTaken:    "the extension takes no such message any more",
}

// FailedText is why a message failed in words: that of a code, or what the extension said.
func FailedText(reason string) string { return cmp.Or(failures[reason], reason) }

// FailedCode is the code of a reason that an earlier version wrote in words; any other is
// as it is.
func FailedCode(reason string) string {
	for code, text := range failures {
		if reason == text {
			return code
		}
	}
	if reason == "the extension takes no messages any more" {
		return NoLongerTaken
	}
	return reason
}

// Unclaimed is why no session gets a message by itself any more, the session that
// this is about, and since when.
type Unclaimed struct {
	Reason  string    `json:"reason" doc:"needs_session: no session is certain for it; session_gone: its session is archived or has ended; open_failed: no new session could be opened for it; put_off: you chose Later at the question; broken_off: the turn in which a session had it ended early; maybe_received: a session was given it and did not report it; waiting: it has waited for longer than inbox.unread_warn_after and still comes in as next says"`
	Session string    `json:"session,omitempty" doc:"the session it was with, by its address, or its id where none is known"`
	Since   time.Time `json:"since" doc:"since when"`
}

// forSender says it to the session that sent the message, session naming the one it is about.
func (u Unclaimed) forSender(session string) string {
	if u.Session == "" || session == "" {
		session = ""
	} else {
		session = " (" + session + ")"
	}
	return strings.Replace(Reasons[u.Reason].sender, "%s", session, 1)
}

// Tells says it to the user: the word, what it means, the session and since when, and what
// can be done.
func (u Unclaimed) Tells(session string, zone *time.Location) string {
	r, about := Reasons[u.Reason], "since "+textfmt.Time(u.Since, zone)
	if u.Reason == reasonWaiting {
		return r.Word + ", so unclaimed " + about + "."
	}
	if u.Session != "" && session != "" {
		about = session + ", " + about
	}
	return r.Word + ": " + strings.TrimSuffix(r.Means, ".") + " (" + about + "). " + r.Todo
}

// Entry is what the inbox keeps of a message, as far as sending, replying and
// the sender's view need it.
type Entry struct {
	ID, Kind string
	// State is the word that the list shows.
	State     string
	From, To  string
	Title     string
	Excerpt   string
	CreatedAt time.Time
	ChangedAt time.Time
	// Next is what nestbox does next with it.
	Next *extform.Next
	// SenderID is what a reply is sent to: the sending session's id, or an
	// extension's address; empty for nestbox.
	SenderID string
	// Extension is the one that sent it or brought it in; "" for none.
	Extension string
	// Target of the message: its type, folder and session.
	TargetType, TargetFolder, TargetSession string
	// Session is the session that has the message, Looked those that looked at it,
	// Unclaimed why no session gets it by itself any more.
	Session string
	// For is the session that it waits for while nobody has it, or that it was with.
	For           string
	Looked        []string
	Unclaimed     *Unclaimed
	Replies       []string
	TargetRemoved bool
	NotSupported  bool
	// Reason is why an extension could not take a failed message.
	Reason string
	// Remote is the progress of a message to a person; nil for any other.
	Remote *Remote
	// Addresses maps the ids of these sessions to their addresses, when known.
	Addresses map[string]string
}

// sessionName names a session: its address, which stands for one opened by hand
// as it is, or "session <id>" when none is known.
func (e Entry) sessionName(id string) string {
	if a := e.Addresses[id]; a != "" {
		return a
	}
	if strings.Contains(id, "/") {
		return id
	}
	return "session " + id
}

// Inbox is what the inbox gives the tools: its write path, its source of a
// call, and the records of messages.
type Inbox interface {
	// Sender is the session of a tool call; refused for any other caller.
	Sender(call *core.Call) (Sender, error)
	Send(Out) (Sent, error)
	// SendAll writes one message to each target of several, or none.
	SendAll([]Out) ([]Sent, error)
	// Lookup is the message with its status; ErrNone when there is none.
	Lookup(id string) (Entry, error)
	// SentBy lists the messages the session sent since a time, newest first.
	SentBy(session string, since time.Time, limit int) (list []Entry, total int, err error)
}

// StatusReply lists the sender's messages and the refusals recorded for it.
type StatusReply struct {
	Schema    int       `json:"schema"`
	Host      string    `json:"host"`
	Total     int       `json:"total"`
	Truncated bool      `json:"truncated"`
	Rows      []SentRow `json:"rows"`
	Refused   []Refused `json:"refused"`
	refused   int       // of all of them
	counted   int       // refused beyond those that are recorded one by one
	entries   []Entry
}

// SentRow is a message as its sender sees it.
type SentRow struct {
	ID        string    `json:"id"`
	To        string    `json:"to"`
	Title     *string   `json:"title"`
	Excerpt   string    `json:"excerpt"`
	CreatedAt time.Time `json:"created_at"`
	// State is the word that the list shows, and Reason why it failed: a code of
	// nestbox's or what the extension said.
	State     string         `json:"state"`
	Reason    *string        `json:"reason"`
	Unclaimed *SentUnclaimed `json:"unclaimed"`
	Next      *extform.Next  `json:"next"`
	Session   *string        `json:"session"`
	Replies   []SentReply    `json:"replies"`
	Remote    *Remote        `json:"remote"`
	ChangedAt time.Time      `json:"state_changed_at"`
}

// SentUnclaimed is why nobody has a message, SentReply an answer to one.
type (
	SentUnclaimed struct {
		Reason string `json:"reason"`
	}
	SentReply struct {
		ID string `json:"id"`
	}
)

// The reasons of nestbox's own for which a message does not go on.
const (
	reasonNotSupported  = "not_supported"
	reasonTargetRemoved = "target_removed"
)

func (e Entry) row() SentRow {
	r := SentRow{ID: e.ID, To: e.To, Excerpt: e.Excerpt, CreatedAt: e.CreatedAt, State: e.State, Next: e.Next, Replies: []SentReply{}, Remote: e.Remote,
		ChangedAt: e.ChangedAt}
	text := func(s string) *string { return &s }
	if e.Title != "" {
		r.Title = text(e.Title)
	}
	switch {
	case e.NotSupported:
		r.Reason = text(reasonNotSupported)
	case e.TargetRemoved && (e.State == "unread" || e.State == "unclaimed"):
		r.Reason = text(reasonTargetRemoved)
	case e.Reason != "":
		r.Reason = text(e.Reason)
	}
	if e.Unclaimed != nil {
		r.Unclaimed = &SentUnclaimed{e.Unclaimed.Reason}
	}
	if of := cmp.Or(e.Session, e.For); of != "" {
		r.Session = text(e.sessionAddress(of))
	}
	for _, id := range e.Replies {
		r.Replies = append(r.Replies, SentReply{id})
	}
	return r
}

func (e Entry) sessionAddress(id string) string {
	if a := e.Addresses[id]; a != "" {
		return a
	}
	return id
}

// Refused is a message of the sender the inbox refused; the message is not in
// the inbox, its record is the event.
type Refused struct {
	At     time.Time `json:"at"`
	To     string    `json:"to"`
	Reason string    `json:"reason"`
}

// rejectedCode is the code of the event that records a refused message.
const rejectedCode = "message_rejected"

// Service holds the tools' handlers.
type Service struct {
	c core.Core
	h Inbox
}

// Start registers the handlers of send, reply and inbox_sent_status.
func Start(c core.Core, h Inbox) {
	s := &Service{c: c, h: h}
	c.Handle(OpSend, s.sendOp)
	c.Handle(OpReply, s.reply)
	c.Handle(OpSentStatus, s.sentStatus)
}

func fail(call *core.Call, code, format string, a ...any) {
	call.Fail(&api.Error{Code: code, Exit: api.ExitError, Message: fmt.Sprintf(format, a...)})
}

func badArgs(call *core.Call, format string, a ...any) {
	call.Fail(&api.Error{Code: api.CodeBadArgs, Exit: api.ExitUsage, Message: fmt.Sprintf(format, a...)})
}

// failWrite answers a failed write: a refusal gives its reason.
func failWrite(call *core.Call, err error) {
	var r interface{ APIError() *api.Error }
	if errors.As(err, &r) {
		call.Fail(r.APIError())
		return
	}
	call.FailErr(err)
}

// sender is the calling session, or the answer that only a session
// sends.
func (s *Service) sender(call *core.Call) (Sender, bool) {
	from, err := s.h.Sender(call)
	if err != nil {
		failWrite(call, err)
		return Sender{}, false
	}
	return from, true
}

// sendOp takes a session's message. Who the extensions are is read again for one
// that is written to an extension, or to a person that one carries to.
func (s *Service) sendOp(call *core.Call) {
	var a SendArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if !slices.ContainsFunc(a.Targets(), throughExtension) {
		records.WithLogin(s.c, call, func() { s.send(call, a) })
		return
	}
	call.Later()
	core.Extensions(s.c).Fresh("", func() { records.WithLogin(s.c, call, func() { s.send(call, a) }) })
}

// throughExtension says whether what a message is written to is an extension's.
func throughExtension(to string) bool {
	_, ok := manifest.TargetOf(to) // extension:<name> has that form too
	return ok
}

func (s *Service) send(call *core.Call, a SendArgs) {
	if strings.TrimSpace(a.Text) == "" {
		badArgs(call, "A message needs text.")
		return
	}
	var exp time.Time
	if a.Expires != "" {
		t, err := textfmt.ReadTimeAhead(a.Expires, s.c.Now(), nil)
		if err != nil {
			badArgs(call, "expires: %v", err)
			return
		}
		exp = t
	}
	from, ok := s.sender(call)
	if !ok {
		return
	}
	if targets := a.Targets(); len(targets) != 1 {
		s.sendAll(call, from, targets, a, exp)
		return
	}
	r, err := s.h.Send(Out{From: from, To: a.To, Title: a.Title, Body: a.Text, Labels: a.Labels, Expires: exp})
	if err != nil {
		failWrite(call, err)
		return
	}
	switch {
	case call.Tool == "":
		call.Reply(r)
	case r.NotSupported:
		call.Reply(fmt.Sprintf("Not supported yet: %s is on another host, and nestbox carries messages on one host only. "+
			"The message was kept as %s and is not delivered.", a.To, r.ID))
	default:
		call.Reply(fmt.Sprintf("Message %s sent to %s: %s.", r.ID, orHost(a.To), r.Next.Says(time.Local)) + answerNote(r.ReplyNext, from.Hand))
	}
}

// sendAll sends one message to each of several targets.
func (s *Service) sendAll(call *core.Call, from Sender, targets []string, a SendArgs, exp time.Time) {
	if len(targets) == 0 {
		badArgs(call, "to: the list names no target.")
		return
	}
	outs := make([]Out, len(targets))
	for i, t := range targets {
		outs[i] = Out{From: from, To: t, Title: a.Title, Body: a.Text, Labels: a.Labels, Expires: exp}
	}
	each, err := s.h.SendAll(outs)
	if err != nil {
		failWrite(call, err)
		return
	}
	if call.Tool == "" {
		r := each[0]
		r.Each = each
		call.Reply(r)
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d messages sent, one to each target:\n", len(each))
	for i, r := range each {
		if r.NotSupported {
			fmt.Fprintf(&b, "%s to %s: not supported yet, kept and not delivered (another host)\n", r.ID, targets[i])
			continue
		}
		fmt.Fprintf(&b, "%s to %s: %s.\n", r.ID, orHost(targets[i]), r.Next.Says(time.Local))
	}
	// Whether an answer comes in here can differ by who gives it.
	notes := map[string][]string{}
	var order []string
	for i, r := range each {
		if note := answerNote(r.ReplyNext, from.Hand); !r.NotSupported {
			if notes[note] == nil {
				order = append(order, note)
			}
			notes[note] = append(notes[note], orHost(targets[i]))
		}
	}
	for _, note := range order {
		if len(order) > 1 {
			fmt.Fprintf(&b, "From %s:", strings.Join(notes[note], ", "))
		}
		b.WriteString(strings.TrimPrefix(note, map[bool]string{true: " "}[len(order) == 1]) + "\n")
	}
	call.Reply(b.String())
}

func orHost(to string) string {
	if strings.TrimSpace(to) == "" {
		return "the folder the inbox rules choose"
	}
	return to
}

// answerNote says whether an answer comes into the session that sent.
func answerNote(n *extform.Next, hand bool) string {
	if n != nil && hand {
		return " An answer goes to this folder and not into this session: " + n.Says(time.Local) + "."
	}
	if n != nil {
		at := ""
		if n.At != nil {
			at = " at " + textfmt.Time(*n.At, time.Local)
		}
		switch n.What {
		case extform.NextTurn:
			return " An answer comes in here with the user's next message."
		case extform.NextNow:
			return " An answer comes in here as soon as this session can take it."
		case extform.NextAt:
			return " An answer comes in here" + at + "."
		case extform.NextAsk:
			return " The user is asked here about an answer as soon as this session is idle."
		}
		return " For an answer: " + n.Says(time.Local) + "."
	}
	const waits = " An answer will wait in the inbox."
	if hand {
		return waits
	}
	return waits + ` Only if the user wants answers to come in here: inbox_subscribe with {"items": [{"kind": "reply", "way": "next_turn"}]}.`
}

// mayReply says whether a session may reply to a message: the
// session it was for, or one that has it or looked at it.
func mayReply(e Entry, from Sender) bool {
	return e.Session == from.ID || slices.Contains(e.Looked, from.ID) || isHandler(e, from)
}

// isHandler says whether the message is for the session: it is the
// target, or of the target folder. A reply from any other session that
// has the message or looked at it is limited by the sending scope.
func isHandler(e Entry, from Sender) bool {
	if e.TargetType == "session" {
		return e.TargetSession == from.ID
	}
	return e.TargetFolder != "" && e.TargetFolder == from.Folder
}

func (s *Service) reply(call *core.Call) {
	var a ReplyArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if strings.TrimSpace(a.Text) == "" {
		badArgs(call, "A reply needs text.")
		return
	}
	from, ok := s.sender(call)
	if !ok {
		return
	}
	records.WithLogin(s.c, call, func() { s.replyTo(call, a, from) })
}

func (s *Service) replyTo(call *core.Call, a ReplyArgs, from Sender) {
	e, err := s.h.Lookup(a.ID)
	switch {
	case errors.Is(err, ErrNone):
		fail(call, api.CodeNotFound, "The inbox has no message %s.", a.ID)
		return
	case err != nil:
		call.FailErr(err)
		return
	case !mayReply(e, from):
		fail(call, "reply_refused", "Message %s was not sent to this session and this session did not look at it or claim it, so it cannot reply.", a.ID)
		return
	case e.SenderID == "":
		fail(call, "reply_refused", "Message %s is from nestbox itself, which takes no reply.", a.ID)
		return
	}
	r, err := s.h.Send(Out{From: from, To: e.SenderID, Title: a.Title, Body: a.Text, ReplyTo: a.ID, Outside: !isHandler(e, from)})
	if err != nil {
		failWrite(call, err)
		return
	}
	if call.Tool == "" {
		call.Reply(r)
		return
	}
	if name := e.Extension; name != "" && r.Next == nil {
		call.Reply(fmt.Sprintf("Reply %s to %s, in reply to %s, is kept in the inbox; extension %s takes no such reply.", r.ID, core.Address(s.c, e.From), a.ID, name))
		return
	}
	call.Reply(fmt.Sprintf("Reply %s sent to %s, in reply to %s: %s.", r.ID, core.Address(s.c, e.From), a.ID, r.Next.Says(time.Local)))
}

func (s *Service) sentStatus(call *core.Call) {
	var a StatusArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	from, ok := s.sender(call)
	if !ok {
		return
	}
	records.WithLogin(s.c, call, func() { s.status(call, a, from) })
}

// status answers sentStatus once the account in use is known.
func (s *Service) status(call *core.Call, a StatusArgs, from Sender) {
	var reply StatusReply
	if a.ID != "" {
		e, err := s.h.Lookup(a.ID)
		switch {
		case errors.Is(err, ErrNone) || err == nil && e.SenderID != from.ID:
			fail(call, api.CodeNotFound, "This session has no sent message %s in the inbox; a refused message is not kept there, "+
				"its record is the %s event.", a.ID, rejectedCode)
			return
		case err != nil:
			call.FailErr(err)
			return
		}
		reply.entries, reply.Total = []Entry{e}, 1
	} else {
		since := s.c.Now().Add(-24 * time.Hour)
		if a.Since != "" {
			t, err := textfmt.ReadTime(a.Since, s.c.Now(), nil)
			if err != nil {
				badArgs(call, "since: %v", err)
				return
			}
			since = t
		}
		limit := 20
		if a.Limit != nil {
			if *a.Limit < 1 && call.Tool != "" {
				badArgs(call, "limit: must be at least 1")
				return
			}
			if *a.Limit > 0 {
				limit = *a.Limit
			}
		}
		var err error
		if reply.entries, reply.Total, err = s.h.SentBy(from.ID, since, limit); err != nil {
			call.FailErr(err)
			return
		}
		reply.Refused, reply.refused, reply.counted = s.refusals(from, since, limit)
	}
	if call.Tool != "" {
		call.Reply(statusText(reply, func(a string) string { return core.Address(s.c, a) }))
		return
	}
	reply.Schema, reply.Host = 1, s.c.Host()
	reply.Rows, reply.Truncated = []SentRow{}, reply.Total > len(reply.entries) || reply.refused > len(reply.Refused)
	for _, e := range reply.entries {
		reply.Rows = append(reply.Rows, e.row())
	}
	if reply.Refused == nil {
		reply.Refused = []Refused{}
	}
	call.Reply(reply)
}

// refusals are the messages of the sender the inbox refused since a time,
// read from the events that record them; counted are those of which only the number is.
func (s *Service) refusals(from Sender, since time.Time, limit int) (out []Refused, total, counted int) {
	evs, err := s.c.Events().List(context.Background(), true)
	if err != nil {
		return nil, 0, 0
	}
	for _, e := range slices.Backward(evs) {
		who := e.Fields["sender"]
		if e.Code != rejectedCode || who != from.Address && who != from.ID || e.Started.Before(since) {
			continue
		}
		if more, _ := strconv.Atoi(e.Fields["more"]); more > 0 {
			counted += more
			continue
		}
		if total++; len(out) < limit {
			out = append(out, Refused{At: e.Started, To: e.Fields["target"], Reason: e.Fields["reason"]})
		}
	}
	return out, total, counted
}

// statusWords is how many characters of a message the sender's view shows.
const statusWords = 40

// statusText is the sender's view as text.
func statusText(r StatusReply, address func(string) string) string {
	if len(r.entries) == 0 && len(r.Refused) == 0 && r.counted == 0 {
		return "No sent messages to show.\n"
	}
	var b strings.Builder
	for _, e := range r.entries {
		words := []rune(cmp.Or(strings.Join(strings.Fields(e.Title), " "), e.Excerpt))
		if len(words) > statusWords {
			words = append(words[:statusWords], []rune("...")...)
		}
		fmt.Fprintf(&b, "%s to %s at %s %q: %s\n", e.ID, address(e.To), e.CreatedAt.Local().Format("2006-01-02 15:04"), string(words), stateText(e, address))
	}
	if more := r.Total - len(r.entries); more > 0 {
		fmt.Fprintf(&b, "... %d more (a higher limit shows them)\n", more)
	}
	for _, x := range r.Refused {
		fmt.Fprintf(&b, "refused, to %s at %s: %s\n", orNone(address(x.To)), x.At.Local().Format("2006-01-02 15:04"), x.Reason)
	}
	if more := r.refused - len(r.Refused); more > 0 {
		fmt.Fprintf(&b, "... %d more refused (a higher limit shows them)\n", more)
	}
	if r.counted > 0 {
		fmt.Fprintf(&b, "... %d more refused, too many in a minute to be recorded one by one\n", r.counted)
	}
	return b.String()
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// stateText is what the sender sees of a message's state: never "read" for an
// unread message, and for an answered one the reply linked to it.
func stateText(e Entry, address func(string) string) string {
	var s string
	switch {
	case e.NotSupported:
		return "not supported yet (another host); kept, not delivered"
	case e.TargetRemoved && (e.State == "unread" || e.State == "unclaimed"):
		return "unread, target removed"
	}
	switch {
	case e.State == "read" && e.Session != "", e.State == "answered" && e.Session != "":
		s = "read by " + address(e.sessionName(e.Session))
	case e.State == "answered":
		s = "read"
	case e.State == "unclaimed" && e.Next == nil:
		s = "unread: " + e.Unclaimed.forSender(address(e.sessionName(e.Unclaimed.Session)))
	case e.State == "unclaimed":
		s = "unread, " + Reasons[e.Unclaimed.Reason].Word + "; " + e.Next.Says(time.Local)
	case e.State == "unread":
		s = "unread; " + e.Next.Says(time.Local)
	case e.State == "failed":
		s = "failed, the extension could not take it: " + FailedText(e.Reason)
	default:
		s = e.State
	}
	if e.Remote != nil {
		s += "; delivery: " + e.Remote.State
		if e.Remote.Note != "" {
			s += " (" + e.Remote.Note + ")"
		}
	}
	if len(e.Replies) > 0 {
		s += "; reply " + strings.Join(e.Replies, ", ")
	}
	return s
}
