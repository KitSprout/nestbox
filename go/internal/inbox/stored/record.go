// Package stored is a message with its status as the inbox keeps it: what can become of it,
// its rows in the database, and the row that a list shows of it.
package stored

import (
	"slices"
	"time"

	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/messaging"
)

// TextChars is how much of a message's body a row of the inbox list
// carries; inbox read gives it whole.
//
//nestbox:fixed inbox_text_chars
const TextChars = 200

// Record is a message with its status.
type Record struct {
	form.Message
	form.Status
	// Request is the extension's request that writes it, for Insert alone; "" for
	// any other message.
	Request string
}

func (r *Record) Step(s form.Step) {
	s.At = s.At.UTC()
	r.Steps = form.ShortSteps(append(r.Steps, s))
}

// SetState changes the state, timed and recorded with who did it. An unread
// message waits as if it had just arrived; one in any other state has ended.
func (r *Record) SetState(state, by string, at time.Time, note string) {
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
func (r *Record) Given(session string, at time.Time, note string) {
	r.SetState(form.StateRead, session, at, note)
	r.Session = session
	r.Looked = slices.DeleteFunc(r.Looked, func(l form.Look) bool { return l.Session == session })
}

// BrokenOff has the message wait again, unclaimed: the turn in which its session
// was given it did not end as usual.
func (r *Record) BrokenOff(at time.Time, note string) {
	session, since := r.Session, r.UnreadSince
	r.SetState(form.StateUnread, "nestbox", at, note)
	r.UnreadSince = since
	r.Unclaimed = &form.Unclaimed{Reason: messaging.BrokenOff, Session: session, Since: at}
}

// LookedAt records that a session that does not have the message looked at it.
func (r *Record) LookedAt(session string, at time.Time) {
	r.Looked = append(slices.DeleteFunc(r.Looked, func(l form.Look) bool { return l.Session == session }), form.Look{Session: session, At: at.UTC()})
}

func (r *Record) HasEnded() bool { return r.State != form.StateUnread }

// FailedNote is what was noted as a failed message failed, a code or the extension's own
// words; "" for any other.
func (r *Record) FailedNote() string {
	if r.State != form.StateFailed {
		return ""
	}
	for _, s := range slices.Backward(r.Steps) {
		if s.What == form.StepState && s.State == form.StateFailed {
			return s.Note
		}
	}
	return ""
}

func RowOf(r Record) form.Row {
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
func ListRow(r Record) form.Row {
	row := RowOf(r)
	row.Text = form.FirstWords(row.Text, TextChars)
	return row
}
