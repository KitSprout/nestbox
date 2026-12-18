package inbox

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"nestbox/internal/inbox/messaging"
)

// Source is who wrote a message: a session (its id, its address and its
// folder, as the warden identified the caller) or nestbox itself.
type Source struct {
	Type    string `json:"type"`
	ID      string `json:"id,omitempty"`
	Address string `json:"address,omitempty"`
	// Folder is the short name of the session's folder; not part of
	// the format, kept for the sending scope and the rules.
	Folder string `json:"-"`
}

// Target is whom a message is for: a session, a folder, the host, or
// none (an untargeted message, which the rules give a folder to).
type Target struct {
	Type    string `json:"type"`
	Address string `json:"address,omitempty"`
	// Folder is the folder whose sessions the message is for: the
	// session's folder, the folder itself, the entry for the host,
	// the handler the rules chose for an untargeted message. Session is the
	// session's id for a session. Neither is part of the format.
	Folder  string `json:"-"`
	Session string `json:"-"`
}

// Message is the message format: the base of everything in the inbox.
type Message struct {
	Schema      int             `json:"schema"`
	ID          string          `json:"id"`
	Kind        string          `json:"kind"`
	Source      Source          `json:"source"`
	Target      Target          `json:"target"`
	Body        string          `json:"body"`
	CreatedAt   time.Time       `json:"created_at"`
	ReplyTo     string          `json:"reply_to,omitempty"`
	Event       json.RawMessage `json:"event,omitempty"`
	Labels      []string        `json:"labels,omitempty"`
	ExpiresAt   *time.Time      `json:"expires_at,omitempty"`
	SourceMsgID string          `json:"source_msg_id,omitempty"`
}

// Step is one entry of a message's history.
type Step struct {
	At    time.Time `json:"at"`
	What  string    `json:"what"`
	By    string    `json:"by,omitempty"`
	State string    `json:"state,omitempty"`
	Note  string    `json:"note,omitempty"`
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
	State          string    `json:"state"`
	StateChangedAt time.Time `json:"state_changed_at"`
	// UnreadSince is when it last became unread or was handed over.
	UnreadSince   time.Time `json:"-"`
	ClaimedBy     string    `json:"claimed_by,omitempty"`
	ClaimedAt     time.Time `json:"claimed_at,omitzero"`
	ReadBy        []string  `json:"read_by,omitempty"`
	Notices       []string  `json:"-"`
	TargetRemoved bool      `json:"target_removed,omitempty"`
	Steps         []Step    `json:"history,omitempty"`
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

func (r *record) ended() bool { return !slices.Contains(unhandled, r.State) }

// Row is one message as the lists and reads give it: the format, its status,
// and the columns of the list.
type Row struct {
	Message
	Status
	From string `json:"from"`
	To   string `json:"to"`
	Text string `json:"text"`
	// SessionAddresses gives the address of each session the status
	// names by its id (claimed_by, read_by, the history's by), when known.
	SessionAddresses map[string]string `json:"session_addresses,omitempty"`
}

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

// present is how a message is brought into a session of folder in
// full: nestbox's header and note, then the body, cut to max characters. A
// message from a program or nestbox is data, one from another session
// a peer request unless the receiver's peer_messages says data.
func (m *Module) present(msg Message, folder string, max int) string {
	data := msg.Source.Type != SourceSession || messaging.DataFor(m.c.Settings(), folder)
	return messaging.Present(messaging.Header{ID: msg.ID, From: fromText(msg), Data: data}, msg.Body, max)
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
