package inbox

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/messaging"
)

// Source is who wrote a message: a session (its id, its address and its
// folder, as the warden identified the caller) or nestbox itself.
type Source struct {
	Type    string `json:"type" doc:"session, extension, person or nestbox"`
	ID      string `json:"id,omitempty" doc:"the session's id, the extension's name, or the person's name"`
	Address string `json:"address,omitempty" doc:"the session's address; extension:<name> for an extension, person:<name> for a person"`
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
}

// Message is the message format: the base of everything in the inbox.
type Message struct {
	Schema      int             `json:"schema" doc:"-"`
	ID          string          `json:"id" doc:"the message, as nestbox inbox read takes it"`
	Kind        string          `json:"kind" doc:"message, reply, event; status, which tells an extension how a message of its own ended; or state, which tells an inbox extension that a message it brought in changed state"`
	Source      Source          `json:"source" doc:"who wrote it"`
	Target      Target          `json:"target" doc:"whom it is for"`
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
	// Ended is of the kind status: how the message replied to ended.
	Ended *Ended `json:"ended,omitempty" doc:"for the kind status: how the extension's own message, named by reply_to, ended; for the kind state, the state the message named by reply_to has now"`
	// Via is the inbox extension that brought the message in from a person,
	// or carries it to one; "" for any other.
	Via string `json:"via,omitempty" doc:"-"`
	// Person is who wrote a message an inbox extension brought in.
	Person *Person `json:"person,omitempty" doc:"-"`
}

// Person is who wrote a message from elsewhere, as the inbox extension that
// brought it in says.
type Person struct {
	Name      string  `json:"name" doc:"the person's name"`
	AccountID *string `json:"account_id" doc:"their account; null when not given"`
	Title     *string `json:"title" doc:"the name they are shown by; null when not given"`
	Mail      *string `json:"mail" doc:"their mail address; null when not given"`
	Device    *string `json:"device" doc:"the device they wrote on; null when not given"`
	Host      *string `json:"host" doc:"the host they wrote on; null when not given"`
	SentAt    *string `json:"sent_at" doc:"when they sent it, as the extension gave it; null when not given"`
}

// Remote is how far a message to a person has come, as the inbox extension
// that carries it last said.
type Remote = messaging.Remote

// Step is one entry of a message's history.
type Step struct {
	At    time.Time `json:"at" doc:"when"`
	What  string    `json:"what" as:"action" doc:"what happened, as a code: written, dispatched, state, reassigned, delivered, notice or target_removed"`
	By    string    `json:"by,omitempty" doc:"who did it: a session by its address, terminal or nestbox"`
	State string    `json:"state,omitempty" doc:"the state from then on"`
	Note  string    `json:"note,omitempty" doc:"what was said with it"`
}

// The kinds of history steps.
const (
	stepWritten    = "written"
	stepDispatched = "dispatched"
	stepState      = "state"
	stepReassigned = "reassigned"
	stepDelivered  = "delivered"
	stepNotice     = "notice"
	stepRemoved    = "target_removed"
)

// Status is what the inbox keeps beside a message: its state, who claimed and
// read it, the sessions given a notice of it, and its history.
type Status struct {
	State          string    `json:"state" doc:"unread, read, in_progress, done, skipped, expired or failed; for an event open, closed or acknowledged"`
	StateChangedAt time.Time `json:"state_changed_at" doc:"when the state last changed"`
	// UnreadSince is when it last became unread or was handed over.
	UnreadSince   time.Time `json:"-"`
	ClaimedBy     string    `json:"claimed_by,omitempty" doc:"the session that handles it, by its address, or its id where none is known"`
	ClaimedAt     time.Time `json:"claimed_at,omitzero" doc:"since when"`
	ReadBy        []string  `json:"read_by,omitempty" doc:"the sessions that read it, written as claimed_by is"`
	Notices       []string  `json:"-"`
	TargetRemoved bool      `json:"target_removed,omitempty" doc:"whether its folder has left the list"`
	// Remote is the progress of a message to a person; nil for any other.
	Remote *Remote `json:"remote" doc:"for a message to a person, how far it has come as the inbox extension that carries it last said: state (held, delivered, read, done, answered or failed), at and note; null for any other"`
	Steps  []Step  `json:"history,omitempty" doc:"what happened to it, the earliest first"`
}

// record is a message with its status.
type record struct {
	Message
	Status
}

func (r *record) step(s Step) {
	s.At = s.At.UTC()
	r.Steps = append(r.Steps, s)
}

// setState changes the state, timed and recorded with who did it.
func (r *record) setState(state, by string, at time.Time, note string) {
	if state == StateUnread && r.State != StateUnread {
		r.UnreadSince = at
	}
	r.State, r.StateChangedAt = state, at
	if state != StateInProgress {
		r.ClaimedBy, r.ClaimedAt = "", time.Time{}
	}
	r.step(Step{At: at, What: stepState, By: by, State: state, Note: note})
}

// arrived is when the message reached its receiver: its receipt, or the last
// time it was handed over. A claim that returned moves nothing.
func (r *record) arrived() time.Time {
	for _, s := range slices.Backward(r.Steps) {
		if s.What == stepReassigned {
			return s.At
		}
	}
	return r.CreatedAt
}

func (r *record) ended() bool { return !slices.Contains(unhandled, r.State) }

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
	Next *extension.Next `json:"next" doc:"what nestbox does next with it; null when it waits until it is asked for or a session that subscribes to it is open again, or when it has ended"`
	// Held says why a message that would come in by itself waits for the
	// next turn.
	Held      string     `json:"held,omitempty" doc:"null, or hourly_limit: it would come in by itself, but its folder started as many such turns in the last hour as it may, so it comes in at the next turn or once the hour has passed"`
	HeldUntil *time.Time `json:"held_until,omitempty" doc:"with held: when the hour has passed; else null"`
	// Replies are the replies to it; a read gives them.
	Replies []ReplyRef `json:"replies,omitempty" doc:"-"`
	// SessionAddresses gives the address of each session the status
	// names by its id (claimed_by, read_by, the history's by), when known.
	SessionAddresses map[string]string `json:"session_addresses,omitempty" doc:"-"`
}

// answerRow is a row as the JSON of the list gives it: each session the
// status names by its address, and whether text is all of the body.
type answerRow struct {
	Row
	TextCut bool `json:"text_truncated" doc:"whether text is only the start of body"`
}

// answerOne is a message read by its id, with the replies, which only a read
// gives.
type answerOne struct {
	answerRow
	Replies []ReplyRef `json:"replies" doc:"the replies to it, the earliest first"`
}

type answerList struct {
	Rows []answerRow `json:"rows" doc:"the messages and events, newest first"`
}

// answer makes of a list's reply what the JSON of nestbox inbox gives, and
// answerRead of a read's what that of nestbox inbox read gives.
func answer(reply json.RawMessage, _ bool) (any, error) {
	var r ListReply
	err := json.Unmarshal(reply, &r)
	out := answerList{Rows: make([]answerRow, len(r.Messages))}
	for i, row := range r.Messages {
		out.Rows[i] = row.forAnswer()
	}
	return out, err
}

func answerRead(reply json.RawMessage, _ bool) (any, error) {
	var r Row
	err := json.Unmarshal(reply, &r)
	return answerOne{answerRow: r.forAnswer(), Replies: r.Replies}, err
}

func (r Row) forAnswer() answerRow {
	name := func(id string) string {
		if a := r.SessionAddresses[id]; a != "" {
			return a
		}
		return id
	}
	r.ClaimedBy = name(r.ClaimedBy)
	for i, id := range r.ReadBy {
		r.ReadBy[i] = name(id)
	}
	for i, s := range r.Steps {
		r.Steps[i].By = name(s.By)
	}
	if r.Source.Type == SourcePerson {
		via := r.Via
		r.Source.Via, r.Source.Person = &via, r.Person
	}
	if r.Kind == KindEvent && r.State == string(events.Resolved) {
		r.State = "closed"
	}
	// An event's text is its code and its message, never cut.
	return answerRow{Row: r, TextCut: r.Kind != KindEvent && r.Text != oneLine(r.Body)}
}

// verboseFields are the fields of a listed message that come only with
// --verbose.
var verboseFields = []string{"rows.source", "rows.target", "rows.body", "rows.source_msg_id", "rows.handling", "rows.ended", "rows.claimed_at",
	"rows.read_by", "rows.target_removed", "rows.history"}

// sender is the sender with its session's title, for a text.
func (r Row) sender() string { return messaging.SenderText(r.From, r.FromTitle) }

// sessionName names a session the status records by its id: its address,
// or "session <id>" when none is known.
func (r Row) sessionName(id string) string {
	if a := r.SessionAddresses[id]; a != "" {
		return a
	}
	return "session " + id
}

// stepBy names who made a history step: the write names its sender as the
// list does; a step by the terminal or nestbox says so; any other is by a
// session.
func (r Row) stepBy(s Step) string {
	if s.By == "" || s.What == stepWritten || s.By == "terminal" || s.By == "nestbox" {
		return s.By
	}
	return r.sessionName(s.By)
}

// withNames adds the sender's title and the addresses of the sessions the
// status names.
func (r Row) withNames(addresses, titles map[string]string) Row {
	r.FromTitle = titles[r.Source.ID]
	if r.Source.Type == SourcePerson {
		r.FromTitle = personTitle(r.Message)
	}
	return r.withAddresses(addresses)
}

// withAddresses adds the addresses of the sessions the status names.
func (r Row) withAddresses(addresses map[string]string) Row {
	ids := append(slices.Clone(r.ReadBy), r.ClaimedBy)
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

func rowOf(r record) Row {
	// Every JSON form writes its times in UTC; steps stored before that
	// carried the host's zone.
	steps := make([]Step, len(r.Steps))
	for i, s := range r.Steps {
		s.At = s.At.UTC()
		steps[i] = s
	}
	r.Steps = steps
	return Row{Message: r.Message, Status: r.Status, From: fromText(r.Message), To: toText(r.Message),
		Text: oneLine(r.Body)}
}

// listRow is a message as the list gives it: its body on one line in the
// row's text, cut to its first inboxTextChars characters.
func listRow(r record) Row {
	row := rowOf(r)
	row.Text = firstWords(row.Text, inboxTextChars)
	return row
}

// fromText names the sender: a session's address ("session <id>" when it
// has none), nestbox, or another source's id.
func fromText(m Message) string {
	switch {
	case m.Source.Type == SourceNestbox:
		return "nestbox"
	case m.Source.Address != "":
		return m.Source.Address
	case m.Source.Type == SourceSession && m.Source.ID != "":
		return "session " + m.Source.ID
	}
	return m.Source.ID
}

// toText names the target; an untargeted message shows the folder the rules
// gave it.
func toText(m Message) string {
	switch m.Target.Type {
	case TargetNone:
		return m.Target.Folder + " (untargeted)"
	case TargetHost:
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

// handling is how a session of folder takes a message: an extension's as
// the user chose for it, with the words written for it, but its reply as
// data, since the words are for what the extension brings up, and would set
// off again what the reply is the result of; nestbox's own as data; another
// session's as a peer request unless the receiver's peer_messages says data.
func (m *Module) handling(msg Message, folder string) (how, task string) {
	switch msg.Source.Type {
	case SourceSession:
		if messaging.DataFor(m.c.Settings(), folder) {
			return extension.HandlingData, ""
		}
		return "", ""
	case SourceExtension, SourcePerson:
		if msg.Kind == KindReply || msg.Handling == extension.HandlingData {
			return extension.HandlingData, ""
		}
		name := msg.Source.ID
		if msg.Source.Type == SourcePerson {
			name = msg.Via // a person's message is handled as its extension's
		}
		s, _ := extension.SendingOf(m.c.Layout(), name)
		if s.Handling == extension.HandlingTask && strings.TrimSpace(s.Task) == "" {
			return extension.HandlingData, ""
		}
		if s.Handling != "" {
			return s.Handling, s.Task
		}
	}
	return extension.HandlingData, ""
}

// closesWhenHad says whether the message is done once a session of folder
// it is for has it whole: a reply, and a message that is data.
func (m *Module) closesWhenHad(msg Message, folder string) bool {
	how, _ := m.handling(msg, folder)
	return msg.Kind == KindReply || how == extension.HandlingData
}

// present is how a message is brought into a session of folder in
// full: nestbox's header, with the title of the sending session, and note,
// then the body, cut to max characters. answered is the message a reply
// answers, when the inbox still holds it.
func (m *Module) present(msg Message, title, folder string, answered *Message, max int) string {
	how, task := m.handling(msg, folder)
	if msg.Source.Type == SourcePerson {
		title = personTitle(msg)
	}
	h := messaging.Header{ID: msg.ID, From: fromText(msg), Title: title, Handling: how, Task: task,
		Extension: msg.Source.Type == SourceExtension || msg.Source.Type == SourcePerson, Reply: msg.Kind == KindReply, ReplyTo: msg.ReplyTo}
	if msg.Source.Type == SourceExtension {
		h.From = "extension " + msg.Source.ID
	}
	if answered != nil {
		h.ReplyText = firstWords(answered.Body, firstWordsMax)
	}
	return messaging.Present(h, msg.Body, max)
}

// oneLine is the text whole on one line, its line breaks and runs of
// spaces as one space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// firstWords is the text's first words within max characters.
func firstWords(s string, max int) string {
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
