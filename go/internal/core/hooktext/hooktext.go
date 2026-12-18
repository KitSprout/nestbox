// Package hooktext is the session-start and turn-start text the hook program
// brings to a session, as the modules' text contributors give it.
package hooktext

import "strings"

// TurnTextMax is the most characters a hook returns to the model, and
// EventsTextMax the share of the session-start text the plugin gives to the
// subscribed events. Both the plugin and the inbox build to these.
const (
	TurnTextMax   = 9000
	EventsTextMax = 6000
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
}

// Piece is what one contributor adds to the text: a part of the text the
// model reads, and a session title to set (the first title given
// stands).
type Piece struct {
	Context string
	Title   string
}

// Contributor gives its part of the text for a request, empty when it has
// nothing to say. It runs in the loop and must not block.
type Contributor func(r Request) Piece

// Join asks every contributor, in order, and joins what they say with a line
// break; the first title given stands.
func Join(r Request, cs []Contributor) Piece {
	var out Piece
	var parts []string
	for _, c := range cs {
		t := c(r)
		if t.Context != "" {
			parts = append(parts, t.Context)
		}
		if out.Title == "" {
			out.Title = t.Title
		}
	}
	out.Context = strings.Join(parts, "\n")
	return out
}
