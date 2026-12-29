package inbox

import (
	"slices"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/messaging"
)

// The message format and its layout are the form package's.
type (
	Source    = form.Source
	Target    = form.Target
	Message   = form.Message
	Person    = form.Person
	Remote    = form.Remote
	Step      = form.Step
	Status    = form.Status
	Row       = form.Row
	ReplyRef  = form.ReplyRef
	Ended     = form.Ended
	ListReply = form.ListReply
)

// The kinds of history steps.
const (
	stepWritten    = form.StepWritten
	stepDispatched = form.StepDispatched
	stepState      = form.StepState
	stepReassigned = form.StepReassigned
	stepDelivered  = form.StepDelivered
	stepNotice     = form.StepNotice
	stepRemoved    = form.StepRemoved
)

// record is a message with its status.
type record struct {
	form.Message
	form.Status
}

func (r *record) Step(s form.Step) {
	s.At = s.At.UTC()
	r.Steps = append(r.Steps, s)
}

// SetState changes the state, timed and recorded with who did it. An unread
// message waits as if it had just arrived; one in any other state has ended.
func (r *record) SetState(state, by string, at time.Time, note string) {
	if state == form.StateUnread {
		r.UnreadSince, r.EndedAt = at, time.Time{}
		r.Session, r.Answered, r.Notices = "", false, nil
	} else {
		r.EndedAt = at
	}
	r.State, r.StateChangedAt, r.Unclaimed = state, at, nil
	r.Step(form.Step{At: at, What: form.StepState, By: by, State: state, Note: note})
}

// Given marks a message read by the session, which has it from now on.
func (r *record) Given(session string, at time.Time, note string) {
	r.SetState(form.StateRead, session, at, note)
	r.Session = session
	r.Looked = slices.DeleteFunc(r.Looked, func(l form.Look) bool { return l.Session == session })
}

// BrokenOff has the message wait again, unclaimed: the turn in which its session
// was given it did not end as usual.
func (r *record) BrokenOff(at time.Time, note string) {
	session, since := r.Session, r.UnreadSince
	r.SetState(form.StateUnread, "nestbox", at, note)
	r.UnreadSince = since
	r.Unclaimed = &form.Unclaimed{Reason: messaging.BrokenOff, Session: session, Since: at}
}

// LookedAt records that a session that does not have the message looked at it.
func (r *record) LookedAt(session string, at time.Time) {
	r.Looked = append(slices.DeleteFunc(r.Looked, func(l form.Look) bool { return l.Session == session }), form.Look{Session: session, At: at.UTC()})
}

// Arrived is when the message reached its receiver: its receipt, or the last
// time it was handed over. A claim that returned moves nothing.
func (r *record) Arrived() time.Time {
	for _, s := range slices.Backward(r.Steps) {
		if s.What == form.StepReassigned {
			return s.At
		}
	}
	return r.CreatedAt
}

func (r *record) HasEnded() bool { return r.State != form.StateUnread }

func RowOf(r record) form.Row {
	// Every JSON form writes its times in UTC; steps stored before that
	// carried the host's zone.
	steps := make([]form.Step, len(r.Steps))
	for i, s := range r.Steps {
		s.At = s.At.UTC()
		steps[i] = s
	}
	r.Steps = steps
	r.State = r.Shown()
	switch { // the one it was with, else the one it is for
	case r.Unclaimed != nil:
		r.Session = r.Unclaimed.Session
	case r.State == form.StateUnread:
		r.Session = r.Target.Session
	}
	return form.Row{Message: r.Message, Status: r.Status, From: form.FromText(r.Message), To: form.ToText(r.Message),
		Text: form.OneLine(r.Body)}
}

// ListRow is a message as the list gives it: its body on one line in the
// row's text, cut to its first TextChars characters.
func ListRow(r record) form.Row {
	row := RowOf(r)
	row.Text = form.FirstWords(row.Text, TextChars)
	return row
}

// handling is how a session of folder takes a message: an extension's as
// the user chose for it, with the words written for it, but its reply as
// data, since the words are for what the extension brings up, and would set
// off again what the reply is the result of; nestbox's own as data; another
// session's as a peer request unless the receiver's peer_messages says data.
func (m *Module) handling(msg Message, folder string) (how, task string) {
	switch msg.Source.Type {
	case SourceSession, SourceFolder:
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
		s, _ := core.Extensions(m.c).Sending(name)
		if s.Handling == extension.HandlingTask && strings.TrimSpace(s.Task) == "" {
			return extension.HandlingData, ""
		}
		if s.Handling != "" {
			return s.Handling, s.Task
		}
	}
	return extension.HandlingData, ""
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
	h := messaging.Header{ID: msg.ID, From: form.FromText(msg), Title: title, Handling: how, Task: task,
		Extension: msg.Source.Type == SourceExtension || msg.Source.Type == SourcePerson, Reply: msg.Kind == KindReply, ReplyTo: msg.ReplyTo}
	if msg.Source.Type == SourceExtension {
		h.From = "extension " + msg.Source.ID
	}
	if answered != nil {
		h.ReplyText = form.FirstWords(answered.Body, firstWordsMax)
	}
	return messaging.Present(h, msg.Body, max)
}
