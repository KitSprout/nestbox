package core

import (
	"errors"

	"nestbox/internal/core/opened"
)

// The sessions that nestbox opens in Claude Code's background: one module opens,
// follows and stops them, another keeps their records as it does every session's, and
// whoever wants one asks here.

// NotifySessionOpening is sent once a session is being opened.
// NotifySessionBlank is sent, with a session's id, once one that nestbox opened for
// something was given nothing and is over: whoever opened it ends it.
// NotifySessionOpened is sent, with an opened.Session, once the process of a session
// that nestbox opened is known, and NotifySessionGone, with an opened.Ended, once it is
// gone, or once it is clear that the session could not be opened.
const (
	NotifySessionOpening = "session_opening"
	NotifySessionOpened  = "session_opened"
	NotifySessionGone    = "session_gone"
	NotifySessionBlank   = "session_blank"
)

// SessionBook contributes the module that keeps the sessions' records.
func SessionBook(b opened.Book) Part { return Part{func(h *handle) { h.w.openedBook = b }} }

// Book is the contributed one, nil without a module that keeps the sessions.
func Book(c Core) opened.Book { return c.(*handle).w.openedBook }

// SessionOpener contributes what opens a session (OpenSession).
func SessionOpener(fn func(r opened.Request, done func(opened.Session, error))) Part {
	return Part{func(h *handle) { h.w.opener = fn }}
}

// OpenSession has nestbox open a session of a folder. done gets it, in the loop, once
// its process is known, or why there is none; the session can have begun its first
// turn by then.
func OpenSession(c Core, r opened.Request, done func(opened.Session, error)) {
	if h, ok := c.(*handle); ok && h.w.opener != nil {
		h.w.opener(r, done)
		return
	}
	done(opened.Session{}, errors.New("no module opens sessions"))
}

// Opened is the table of the sessions that nestbox opened, for the module that opens
// them to write and for others to ask.
func Opened(c Core) *opened.Table { return c.(*handle).w.opened }
