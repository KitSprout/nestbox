package manifest

// Inbox extensions: what an extension whose manifest has inbox declares.

import (
	"cmp"
	"fmt"
	"strings"
)

// TakesState is the kind of item an inbox extension takes when a message it
// brought in changes state.
const TakesState = "state"

// The fields of a person an inbox extension may fill in beside the name.
var SenderFields = []string{"account_id", "title", "mail", "device", "host", "sent_at"}

// senderWords are what a person calls each of them.
var senderWords = map[string]string{"account_id": "account", "title": "name", "mail": "mail address", "device": "device", "host": "computer", "sent_at": "time of sending"}

// SenderText names the fields of a sender as a person calls them.
func SenderText(fields []string) string {
	out := make([]string, len(fields))
	for i, f := range fields {
		out[i] = cmp.Or(senderWords[f], f)
	}
	return strings.Join(out, ", ")
}

// DefaultMaxBodyKB is messaging.max_body_kb when the host's settings do not
// set it.
const DefaultMaxBodyKB = 64

// Inbox is what an inbox extension declares of itself.
type Inbox struct {
	// Schemes are the kinds of target it registers.
	Schemes []Scheme `json:"schemes"`
	// MaxTextKB is its own limit of a message's text; 0: the host's.
	MaxTextKB int `json:"max_text_kb,omitempty" doc:"its own limit of a message's text in kilobytes; left out: the host's"`
	// Sender are the fields of a person it fills in.
	Sender []string `json:"sender,omitempty" doc:"the fields it fills in of the person a message comes from"`
}

// InboxProblem says why an inbox extension's own limit does not fit the
// host's, maxBodyKB; "" when it fits or the host has no limit.
func (m *Manifest) InboxProblem(maxBodyKB int) string {
	if m == nil || m.Inbox == nil || maxBodyKB <= 0 || m.Inbox.MaxTextKB <= maxBodyKB {
		return ""
	}
	return fmt.Sprintf("inbox.max_text_kb is %d, above this host's messaging.max_body_kb of %d", m.Inbox.MaxTextKB, maxBodyKB)
}
