package extension

// Inbox extensions. An extension whose manifest has inbox carries the inbox's
// messages to people elsewhere and brings theirs back: a session writes to
// person:<name> with the inbox's own tools, nestbox hands the message to the
// extension that registered the name, and the extension writes a person's
// message with nestbox api send --person. Without one installed none of this
// runs.

import (
	"os"

	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// InboxExtension is an installed inbox extension as the inbox goes by it.
type InboxExtension struct {
	Name  string
	Inbox manifest.Inbox
	// Sending is what the user chose for its messages.
	Sending Sending
}

// InboxExtensions are the installed inbox extensions, by their records alone,
// in the order of their names; none when no extension is installed.
func InboxExtensions(lay layout.Layout) []InboxExtension {
	entries, err := os.ReadDir(lay.Extensions())
	if err != nil {
		return nil
	}
	var out []InboxExtension
	for _, e := range entries {
		if s, ok := SendingOf(lay, e.Name()); ok && s.Inbox != nil {
			out = append(out, InboxExtension{Name: e.Name(), Inbox: *s.Inbox, Sending: s})
		}
	}
	return out
}

// Person is one person an inbox extension registered.
type Person struct {
	Name    string   `json:"name"`
	Title   string   `json:"title,omitempty"`
	Folders []string `json:"folders,omitempty"`
}

// PeopleArgs are what nestbox api people gives: the whole list of the
// extension's people, which replaces the one before.
type PeopleArgs struct {
	From       string   `json:"from"`
	Credential string   `json:"credential"`
	People     []Person `json:"people"`
}

// PeopleReply says how many people the extension has now.
type PeopleReply struct {
	People int `json:"people" doc:"how many people the extension has registered now"`
}

// The remote progress of a message an inbox extension carries.
var ProgressStates = []string{"held", "delivered", "read", "done", "answered", "failed"}

// ProgressNoteMax is the longest note of a progress, in characters.
const ProgressNoteMax = 500

// ProgressArgs are what nestbox api progress gives.
type ProgressArgs struct {
	From       string `json:"from"`
	Credential string `json:"credential"`
	ID         string `json:"id"`
	State      string `json:"state"`
	Note       string `json:"note,omitempty"`
}

// ProgressReply is the progress kept.
type ProgressReply struct {
	ID     string `json:"id" doc:"the message"`
	State  string `json:"state" doc:"the progress kept"`
	Change bool   `json:"changed" doc:"whether it differs from the one before"`
}

// Operation names of the inbox extensions.
const (
	OpAPIPeople   = "api_people"
	OpAPIProgress = "api_progress"
)

// PersonInput is the person a message comes from, as nestbox api send
// --person gives it.
type PersonInput struct {
	Name      string `json:"name"`
	AccountID string `json:"account_id,omitempty"`
	Title     string `json:"title,omitempty"`
	Mail      string `json:"mail,omitempty"`
	Device    string `json:"device,omitempty"`
	Host      string `json:"host,omitempty"`
	SentAt    string `json:"sent_at,omitempty"`
}
