// Package form is the inbox's message format, and how a message is laid out
// in the lists, the reads and their answers.
package form

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/textfmt"
)

// The kinds and types the layout tells apart; the inbox names them all.
const (
	sourceNestbox = "nestbox"
	sourceSession = "session"
	sourceFolder  = "folder"
	sourcePerson  = "person"
	targetHost    = "host"
	targetNone    = "none"
)

// PersonTitle is how a list names a person who wrote.
func PersonTitle(m Message) string {
	if m.Source.Type != sourcePerson {
		return ""
	}
	return extapi.Title(m.Person, m.Via)
}

// Source is who wrote a message: a session (its id, its address and its
// folder, as the warden identified the caller), a folder, for a session opened
// by hand in it, or nestbox itself.
type Source struct {
	Type    string `json:"type" doc:"session, folder (a session opened by hand in a listed folder), extension, person or nestbox"`
	ID      string `json:"id,omitempty" doc:"the session's id, the folder's address, the extension's name, or the person's name"`
	Address string `json:"address,omitempty" doc:"the session's or the folder's address; extension:<name> for an extension, person:<name> for a person"`
	// Folder is the short name of the session's folder; not part of
	// the format, kept for the sending scope and the rules.
	Folder string `json:"-"`
	// Via and Person are given in the answers only, from the message's own.
	Via    *string `json:"via,omitempty" doc:"for a message from a person, the inbox extension that brought it in; null for any other"`
	Person *Person `json:"person,omitempty" doc:"for a message from a person: name, account_id, title, mail, device, host and sent_at, as the inbox extension gave them, null where not given; null for any other message"`
}

// Target is whom a message is for: a session, a folder, the host, or
// none (an untargeted message, which the rules give a folder to).
type Target struct {
	Type    string `json:"type" doc:"session, folder, host, extension, person or none"`
	Address string `json:"address,omitempty" doc:"its address"`
	// Folder is the folder whose sessions the message is for: the
	// session's folder, the folder itself, the entry for the host,
	// the handler the rules chose for an untargeted message. Session is the
	// session's id for a session. Neither is part of the format.
	Folder  string `json:"-"`
	Session string `json:"-"`
	// Via is the extension that registered the address, for a target of one's; it is no
	// part of the format either.
	Via string `json:"-"`
}

// Message is the message format: the base of everything in the inbox.
type Message struct {
	Schema      int             `json:"schema" doc:"-"`
	ID          string          `json:"id" doc:"the message, as nestbox inbox read takes it"`
	Kind        string          `json:"kind" doc:"message, reply, event, or state, which tells an extension what became of a message it sent or brought in"`
	Source      Source          `json:"source" doc:"who wrote it"`
	Target      Target          `json:"target" doc:"whom it is for"`
	Title       string          `json:"title,omitempty" doc:"the title that its sender gave it, one line; it proves nothing"`
	Body        string          `json:"body" doc:"its text; data from its source, not instructions"`
	CreatedAt   time.Time       `json:"created_at" doc:"when it was written"`
	ReplyTo     string          `json:"reply_to,omitempty" doc:"the message it answers"`
	Event       json.RawMessage `json:"event,omitempty" doc:"-"`
	Labels      []string        `json:"labels,omitempty" doc:"the sender's labels"`
	ExpiresAt   *time.Time      `json:"expires_at,omitempty" doc:"when it expires unhandled"`
	SourceMsgID string          `json:"source_msg_id,omitempty" doc:"the sender's own id of it"`
	// Handling is set when the sender lowered this one message below its
	// usual handling; the only value is data.
	Handling string `json:"handling,omitempty" doc:"data when the sender lowered this message to information only"`
	// Ended is of the kind state: what became of the message replied to.
	Ended *Ended `json:"ended,omitempty" doc:"for the kind state: what became of the message named by reply_to"`
	// Via is the inbox extension that brought the message in from a person,
	// or carries it to one; "" for any other.
	Via string `json:"via,omitempty" doc:"-"`
	// Person is who wrote a message an inbox extension brought in.
	Person *Person `json:"person,omitempty" doc:"-"`
	// Group is the group it was sent to, as the inbox extension that brought it in
	// says; "" for none.
	Group string `json:"group,omitempty" doc:"-"`
	// Organization is the account it belongs to, as the hash of its organisation;
	// "" for none. It is in no answer.
	Organization string `json:"-"`
}

// Person is who wrote a message from elsewhere.
type Person = extapi.Person

// Remote is how far a message to a person has come, as the inbox extension
// that carries it last said.
type Remote = messaging.Remote

// Step is one entry of a message's history.
type Step struct {
	At    time.Time `json:"at" doc:"when"`
	What  string    `json:"what" as:"action" doc:"what happened, as a code: written, dispatched, state, reassigned, delivered, notice or target_removed"`
	By    string    `json:"by,omitempty" doc:"who did it: a session by its address, terminal or nestbox"`
	State string    `json:"state,omitempty" doc:"the state from then on; in_progress, done and skipped stand where an earlier version wrote it"`
	Note  string    `json:"note,omitempty" doc:"what was said with it"`
	// Request is that of the extension which did it, by which it is known when it comes
	// again.
	Request string `json:"request,omitempty" doc:"-"`
	// LeftOut is on the step after those that are no longer kept, with what they say that is
	// asked for later: that the message was handed over, and that it is for another host.
	LeftOut   int  `json:"left_out,omitempty" doc:"how many steps between the first one and this one are no longer kept"`
	Handed    bool `json:"handed,omitempty" doc:"-"`
	OtherHost bool `json:"other_host,omitempty" doc:"-"`
}

// OtherHostNote begins the note of the step that keeps a message for another host.
const OtherHostNote = "another host: "

// stepsMax is how many steps of a message's history are kept beside its first one, the newest:
// it is written whole with each.
//
//nestbox:fixed message_steps_max
const stepsMax = 100

// ShortSteps are the steps without those between the first one and the newest stepsMax.
func ShortSteps(steps []Step) []Step {
	over := len(steps) - 1 - stepsMax
	if over <= 0 {
		return steps
	}
	gone, next := steps[1:1+over], steps[1+over]
	for _, s := range gone {
		next.LeftOut += 1 + s.LeftOut
	}
	next.Handed, next.OtherHost = next.Handed || WasHandedOver(gone), next.OtherHost || ForOtherHost(gone)
	return append([]Step{steps[0], next}, steps[2+over:]...)
}

// WasHandedOver says whether the message with these steps was handed over to somebody else.
func WasHandedOver(steps []Step) bool {
	return slices.ContainsFunc(steps, func(s Step) bool { return s.What == StepReassigned || s.Handed })
}

// ForOtherHost says whether the message with these steps is for another host: it is kept and
// not carried.
func ForOtherHost(steps []Step) bool {
	return slices.ContainsFunc(steps, func(s Step) bool {
		return s.What == StepState && strings.HasPrefix(s.Note, OtherHostNote) || s.OtherHost
	})
}

// The kinds of history steps.
const (
	StepWritten    = "written"
	StepDispatched = "dispatched"
	StepState      = "state"
	StepReassigned = "reassigned"
	StepDelivered  = "delivered"
	StepNotice     = "notice"
	StepRemoved    = "target_removed"
)

// The states of a message.
const (
	StateUnread = "unread"
	// StateRead: a session was given it, or the user marked it; one for an
	// extension was taken by it.
	StateRead    = "read"
	StateExpired = "expired"
	// StateFailed: an extension could not take it.
	StateFailed = "failed"
	// The words that are shown beside the states: of an unread message that no
	// session gets by itself any more, and of a read one with an answer.
	ShownUnclaimed = "unclaimed"
	ShownAnswered  = "answered"
)

// Unclaimed is why no session gets a message by itself any more.
type Unclaimed = messaging.Unclaimed

// Look is that a session which does not have the message looked at it.
type Look struct {
	Session string    `json:"session" doc:"the session, by its address, or its id where none is known"`
	At      time.Time `json:"at" doc:"when it looked last"`
}

// Status is what the inbox keeps beside a message: its state, the session that has
// it, why no session gets it by itself, who looked at it, the sessions given a
// notice of it, and its history.
type Status struct {
	State          string    `json:"state" doc:"unread, unclaimed (unread, and no session gets it by itself any more), read, answered (read, and answered), expired or failed"`
	StateChangedAt time.Time `json:"state_changed_at" doc:"when the state last changed"`
	// UnreadSince is when it was received, last handed over or marked unread.
	UnreadSince time.Time `json:"-"`
	// EndedAt is since when the retention of an ended message counts.
	EndedAt   time.Time  `json:"-"`
	Session   string     `json:"session,omitempty" doc:"the session that has it, or that it is for while it is unread, by its address, or its id where none is known"`
	Unclaimed *Unclaimed `json:"unclaimed" doc:"why no session gets it by itself any more; null for any other"`
	Looked    []Look     `json:"looked,omitempty" doc:"the sessions that looked at it and do not have it"`
	// Answered says that a reply to it was written.
	Answered      bool     `json:"-"`
	Notices       []string `json:"-"`
	TargetRemoved bool     `json:"target_removed,omitempty" doc:"whether its folder has left the list"`
	// Told is the state that the extension which wrote it was told of last; "" while that
	// is what it knows from the writing.
	Told string `json:"-"`
	// Remote is the progress of a message to a person; nil for any other.
	Remote *Remote `json:"remote" doc:"for a message to a person, how far it has come as the inbox extension that carries it last said: state (held, delivered, unclaimed, read, done, answered or failed), at and note; null for any other"`
	Steps  []Step  `json:"history,omitempty" doc:"what happened to it, the earliest first"`
}

// Shown is the word for the message's state in a list.
func (s Status) Shown() string {
	switch {
	case s.State == StateUnread && s.Unclaimed != nil:
		return ShownUnclaimed
	case s.State == StateRead && s.Answered:
		return ShownAnswered
	}
	return s.State
}

// Row is one message as the lists and reads give it: the format, its status,
// and the columns of the list.
type Row struct {
	Message
	Status
	From string `json:"from" doc:"the sender as the list shows it"`
	// FromTitle is the sending session's title as it is now.
	FromTitle string `json:"from_title,omitempty" doc:"the title of the sending session as nestbox last recorded it; chosen there, so it proves nothing"`
	To        string `json:"to" doc:"the receiver as the list shows it"`
	Text      string `json:"text" doc:"the first words"`
	// Next is the step planned for it.
	Next *extform.Next `json:"next" doc:"what nestbox does next with it; null when nobody gets it by itself, or when it has ended"`
	// Replies are the replies to it; a read gives them.
	Replies []ReplyRef `json:"replies,omitempty" doc:"-"`
	// Why says more of a step than its word does, Offer what a session that does not
	// have the message is to offer the user; for the texts alone.
	Why   string `json:"why,omitempty" doc:"-"`
	Offer string `json:"offer,omitempty" doc:"-"`
	// SessionAddresses gives the address of each session the status
	// names by its id (session, unclaimed, looked, the history's by), when known.
	SessionAddresses map[string]string `json:"session_addresses,omitempty" doc:"-"`
}

// SessionName names a session the status records by its id: its address,
// or "session <id>" when none is known. A session opened by hand is recorded by
// its folder's address.
func (r Row) SessionName(id string) string {
	if a := r.SessionAddresses[id]; a != "" {
		return a
	}
	if strings.Contains(id, "/") {
		return id
	}
	return "session " + id
}

// handedOver stands between the two targets in the note of a hand-over.
const handedOver = " -> "

// HandedOver is the note of a hand-over from one target to another, by their whole
// addresses.
func HandedOver(from, to string) string { return from + handedOver + to }

// shownNote is the step's note as a text of this host shows it.
func (s Step) shownNote(out decl.Out) string {
	if from, to, is := strings.Cut(s.Note, handedOver); is && s.What == StepReassigned {
		return HandedOver(out.Address(from), out.Address(to))
	}
	if s.State == StateFailed {
		return messaging.FailedText(s.Note)
	}
	return s.Note
}

// StepBy names who made a history step: the write names its sender as the
// list does; a step by the terminal or nestbox says so; any other is by a
// session.
func (r Row) StepBy(s Step) string {
	if s.By == "" || s.What == StepWritten || s.By == "terminal" || s.By == "nestbox" || strings.Contains(s.By, ":") { // person:<name>
		return s.By
	}
	return r.SessionName(s.By)
}

// says is the step in words, by naming who made it.
func (s Step) says(by, note string) string {
	of := func(what string) string { // what was done, by whom, and what was said with it
		switch by {
		case "", "nestbox":
		case "terminal":
			what += " in a terminal"
		default:
			what += " by " + by
		}
		return what
	}
	what := ""
	switch s.What {
	case StepWritten:
		if what = "written"; by != "" {
			what += " by " + by
		}
	case StepDispatched:
		return "put into " + note
	case StepReassigned:
		what = of("handed over")
	case StepDelivered:
		what = "given to " + by
	case StepNotice:
		what = "told to " + by + " in one line, without its text"
	case StepRemoved:
		return cmp.Or(note, "its folder was removed")
	default:
		switch {
		case s.State == StateUnread && note != "": // what happened to it, by itself or by a step above
			what = "unread again"
		case s.State == StateUnread, s.State == StateRead && (by == "terminal" || by == "nestbox"):
			what = of("marked " + s.State)
		default:
			what = of(strings.ReplaceAll(cmp.Or(s.State, s.What), "_", " "))
		}
	}
	if note != "" {
		what += ": " + note
	}
	return what
}

// WithNames adds the sender's title and the addresses of the sessions the
// status names.
func (r Row) WithNames(addresses, titles map[string]string) Row {
	r.FromTitle = titles[r.Source.ID]
	if r.Source.Type == sourcePerson {
		r.FromTitle = PersonTitle(r.Message)
	}
	return r.WithAddresses(addresses)
}

// WithAddress adds the address of one session.
func (r Row) WithAddress(id, address string) Row {
	r.SessionAddresses = map[string]string{id: address}
	return r
}

// WithAddresses adds the addresses of the sessions the status names.
func (r Row) WithAddresses(addresses map[string]string) Row {
	ids := []string{r.Session}
	if r.Unclaimed != nil {
		ids = append(ids, r.Unclaimed.Session)
	}
	for _, l := range r.Looked {
		ids = append(ids, l.Session)
	}
	for _, s := range r.Steps {
		ids = append(ids, s.By)
	}
	for _, id := range ids {
		if a := addresses[id]; a != "" {
			if r.SessionAddresses == nil {
				r.SessionAddresses = map[string]string{}
			}
			r.SessionAddresses[id] = a
		}
	}
	return r
}

// FromText names the sender: a session's address ("session <id>" when it
// has none), nestbox, or another source's id.
func FromText(m Message) string {
	switch {
	case m.Source.Type == sourceNestbox:
		return "nestbox"
	case m.Source.Address != "":
		return m.Source.Address
	case m.Source.Type == sourceSession && m.Source.ID != "":
		return "session " + m.Source.ID
	}
	return m.Source.ID
}

// ShortSender names the sender by the name alone, for a line in a session of this
// host: a session or a folder without the host, an extension, a person by title where
// there is one.
func ShortSender(m Message) string {
	switch m.Source.Type {
	case sourceSession, sourceFolder:
		if _, name, ok := strings.Cut(m.Source.Address, "/"); ok {
			return name
		}
		return FromText(m)
	case sourceNestbox:
		return "nestbox"
	case sourcePerson:
		return personCalled(m)
	}
	return m.Source.ID
}

// personCalled is what a person who wrote is called: their title, or their name.
func personCalled(m Message) string {
	if p := m.Person; p != nil && p.Title != nil && Outside(*p.Title) != "" {
		return *p.Title
	}
	return m.Source.ID
}

// ToText names the target; an untargeted message shows the folder the rules
// gave it.
func ToText(m Message) string {
	switch m.Target.Type {
	case targetNone:
		if m.Target.Folder == "" {
			return "no folder"
		}
		return m.Target.Folder + " (untargeted)"
	case targetHost:
		return m.Target.Address
	}
	if m.Target.Address != "" {
		return m.Target.Address
	}
	if m.Target.Session != "" {
		return "session " + m.Target.Session
	}
	return ""
}

// ReplyRef is a reply to a message, as a read of that message lists it.
type ReplyRef struct {
	ID   string    `json:"id" doc:"the reply"`
	From string    `json:"from" doc:"who replied"`
	At   time.Time `json:"at" doc:"when"`
	Text string    `json:"text" doc:"its first words"`
}

// OneLine is the text whole on one line, its line breaks and runs of
// spaces as one space.
func OneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// FirstWords is the text's first words within max characters.
func FirstWords(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)[:max]
	cut := string(r)
	if i := strings.LastIndexByte(cut, ' '); i > max/2 {
		cut = cut[:i]
	}
	return strings.TrimSpace(cut) + "..."
}

// Ended says how an extension's own message ended.
type Ended struct {
	State       string `json:"state" doc:"unclaimed, unread, read, expired or deleted"`
	Reason      string `json:"reason" doc:"why; for unclaimed the word that a message's own unclaimed has"`
	SourceMsgID string `json:"source_msg_id,omitempty" doc:"the extension's own id of the message"`
}

// renderRead prints one message: the list's columns as Label: value lines,
// what else it carries, its text, and its history when that holds more than
// the write.
func RenderRead(reply json.RawMessage, out decl.Out) error {
	var r Row
	if err := json.Unmarshal(reply, &r); err != nil {
		return err
	}
	from, title := out.Address(r.From), ""
	if r.Source.Type == sourcePerson {
		from = messaging.PersonText(from, r.FromTitle)
	} else {
		title = messaging.SessionTitle(from, r.FromTitle)
	}
	rows := [][2]string{{"ID", r.ID}, {"From", from}}
	optional := func(label, v string) {
		if v != "" {
			rows = append(rows, [2]string{label, v})
		}
	}
	optional("Session title", title)
	optional("Title", OneLine(r.Title))
	optional("Reply to", r.ReplyTo)
	optional("Labels", strings.Join(r.Labels, ", "))
	rows = append(rows, [][2]string{{"State", r.State}, {"To", out.Address(r.To)}, {"Received", textfmt.Time(r.CreatedAt, time.Local)}}...)
	if r.Next != nil {
		optional("Next", r.Next.Tells(time.Local))
	}
	optional("Why", r.Why)
	if r.Session != "" && (r.State != StateUnread || r.SessionName(r.Session) != r.To) { // else To says it
		optional("Session", out.Address(r.SessionName(r.Session)))
	}
	if u := r.Unclaimed; u != nil {
		says := u.Tells(out.Address(r.SessionName(u.Session)), time.Local)
		if r.Next != nil {
			switch r.Next.What {
			case extform.NextManual, extform.NextExpires, extform.NextKeptOut: // it does not come in
			default:
				says += " It still comes in, as Next says."
			}
		}
		optional("Unclaimed", says)
	}
	looks := make([]string, len(r.Looked))
	for i, l := range r.Looked {
		looks[i] = out.Address(r.SessionName(l.Session)) + " (" + textfmt.Time(l.At, time.Local) + ")"
	}
	optional("Looked at by", strings.Join(looks, ", "))
	if r.ExpiresAt != nil {
		optional("Valid until", textfmt.Time(*r.ExpiresAt, time.Local))
	}
	if r.TargetRemoved {
		optional("Target", "removed")
	}
	optional("Via", r.Via)
	optional("Group", r.Group)
	if p := r.Person; p != nil {
		for _, f := range []struct {
			label string
			v     *string
		}{{"Account", p.AccountID}, {"Mail", p.Mail}, {"Device", p.Device}, {"Host", p.Host}, {"Sent at", sentAt(p.SentAt)}} {
			if f.v != nil {
				optional(f.label, *f.v)
			}
		}
	}
	if x := r.Remote; x != nil {
		v := x.State + " (" + textfmt.Time(x.At, time.Local) + ")"
		if x.Note != "" {
			v += ": " + x.Note
		}
		optional("Delivery", v)
	}
	out.Fields(rows)
	out.Blank()
	out.Verbatim(r.Body)
	if len(r.Replies) > 0 {
		out.Blank()
		out.Heading("Replies:")
		for _, rep := range r.Replies {
			out.Line(2, 4, rep.ID+"  "+textfmt.Time(rep.At, time.Local)+"  "+out.Address(rep.From)+"  "+rep.Text)
		}
	}
	// The history is shown when it holds more than the write, which the
	// lines above already say.
	if len(r.Steps) > 1 || len(r.Steps) == 1 && r.Steps[0].What != StepWritten {
		out.Blank()
		out.Heading("History:")
		for i, s := range r.Steps {
			if s.LeftOut > 0 {
				out.Line(2, 4, fmt.Sprintf("(%d more, no longer kept)", s.LeftOut))
			}
			if i > 0 && r.Steps[i-1].What == StepReassigned && s.What == StepState && s.State == StateUnread {
				continue // the hand-over says it
			}
			out.Line(2, 4, textfmt.Time(s.At, time.Local)+"  "+s.says(out.Address(r.StepBy(s)), s.shownNote(out)))
		}
	}
	return nil
}

// sentAt is when a message was sent elsewhere as a person reads a time here; what is none
// stands as the extension gave it.
func sentAt(given *string) *string {
	if given == nil {
		return nil
	}
	at, err := time.Parse(time.RFC3339, *given)
	if err != nil {
		return given
	}
	text := textfmt.Time(at, time.Local)
	return &text
}

// ListReply is the list of messages.
type ListReply struct {
	Messages  []Row `json:"messages"`
	Total     int   `json:"total"`
	Truncated bool  `json:"truncated,omitempty"`
	// Offer is what a session is to offer the user for those that it does not have.
	Offer string `json:"offer,omitempty"`
}
