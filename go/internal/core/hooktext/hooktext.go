// Package hooktext is the session-start and turn-start text the hook program
// brings to a session, as the modules' text contributors give it.
package hooktext

import (
	"strings"
	"unicode/utf8"

	"nestbox/internal/api"
)

// Request is what the contributors are asked: the hook event
// ("SessionStart" or "UserPromptSubmit"), the folder and the session of
// the asking hook program (the session as the warden placed it) and
// Claude Code's own session id.
type Request struct {
	Event        string
	Folder       string
	Session      string
	LocalSession string
	// User says that the turn began with the user's own prompt.
	User bool
	ID   string // of this very request; the report that its text arrived names it
	// Login says that the login was read for this request (Piece.Login).
	Login bool
}

// Piece is what one contributor adds to the text: a part of the text the
// model reads, and a session title to set (the first title given
// stands).
type Piece struct {
	Context string
	Title   string
	// Shown is what the user is shown by nestbox itself, beside the text for the model.
	Shown string
	// Fill gives a part that fits into the room that all the other parts left, in
	// characters. It is asked last, and once: what it gives is given to the session.
	Fill func(room int) string
	// Login says that the part depends on the account in use: the login is to be read
	// before Fill is asked.
	Login bool
}

// Contributor gives its part of the text for a request, empty when it has
// nothing to say. It runs in the loop and must not block.
type Contributor func(r Request) Piece

// Join asks every contributor, in order, and joins what they say with a line
// break, those that fill the room last, so that all stays within what a hook returns to
// the model; the first title given stands. Where a part waits for the login to be read,
// it says that alone.
func Join(r Request, cs []Contributor) Piece {
	var out Piece
	var parts, shown []string
	var fills []func(int) string
	for _, c := range cs {
		t := c(r)
		if t.Context != "" {
			parts = append(parts, t.Context)
		}
		if t.Shown != "" {
			shown = append(shown, t.Shown)
		}
		if out.Title == "" {
			out.Title = t.Title
		}
		if t.Fill != nil {
			fills = append(fills, t.Fill)
			out.Login = out.Login || t.Login
		}
	}
	if out.Login && !r.Login {
		return Piece{Login: true}
	}
	out.Login = false
	for _, fill := range fills {
		room := api.TurnTextMax
		for _, p := range parts {
			room -= utf8.RuneCountInString(p) + 1
		}
		if s := fill(max(room, 0)); s != "" {
			parts = append(parts, s)
		}
	}
	out.Context, out.Shown = strings.Join(parts, "\n"), strings.Join(shown, "\n")
	return out
}
