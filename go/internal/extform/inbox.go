package extform

// Inbox extensions. An extension whose manifest has inbox carries the inbox's
// messages to targets of its own, such as people elsewhere, and brings theirs back: a
// session writes to <scheme>:<name> with the inbox's own tools, nestbox hands the message to
// the extension that registered the name, and the extension writes a target's message with
// its request send. Without one installed none of this runs.

import (
	"nestbox/internal/manifest"
)

// InboxExtension is an installed inbox extension as the inbox goes by it.
type InboxExtension struct {
	Name  string
	Inbox manifest.Inbox
	// Sending is what the user chose for its messages.
	Sending Sending
}

// Target is one target that an inbox extension registered: a name under a scheme, such
// as person.
type Target struct {
	Scheme, Name, Title string
	Folders             []string
}
