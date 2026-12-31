package manifest

// Inbox extensions: what an extension whose manifest has inbox declares.

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// TakesState is the kind of item an inbox extension takes when a message it
// brought in changes state.
const TakesState = "state"

// KindPerson is the one kind of target an inbox extension carries to.
const KindPerson = "person"

// PersonPrefix starts a person's address: person:<name>[/<folder>].
const PersonPrefix = "person:"

// PersonNameMax is the longest name of a person.
const PersonNameMax = 64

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

// InboxText is the permission an inbox extension asks for at its add.
const InboxText = "Carries messages between this host and people elsewhere; Claude can write to them where its row allows."

// Inbox is what an inbox extension declares of itself.
type Inbox struct {
	// Schemes are the kinds of target it registers, since interface 2, where
	// Kinds is empty.
	Schemes []Scheme `json:"-"`
	// Kinds are the kinds of target it carries to in interface 1; person only.
	Kinds []string `json:"kinds" doc:"the kinds of target it carries messages to: person"`
	// MaxTextKB is its own limit of a message's text; 0: the host's.
	MaxTextKB int `json:"max_text_kb,omitempty" doc:"its own limit of a message's text in kilobytes; left out: the host's"`
	// Sender are the fields of a person it fills in.
	Sender []string `json:"sender,omitempty" doc:"the fields it fills in of the person a message comes from"`
}

// Carries says whether it carries messages to targets of kind.
func (i *Inbox) Carries(kind string) bool { return i != nil && slices.Contains(i.Kinds, kind) }

// inbox reads the manifest's inbox; m's messages are read before it.
func (p *parser) inbox(raw json.RawMessage, m *Manifest) *Inbox {
	top, unknown := p.object(raw, "inbox", "kinds", "max_text_kb", "sender")
	if top == nil {
		return nil
	}
	for _, k := range unknown {
		p.unknown("the field %q of inbox", k)
	}
	in := &Inbox{Kinds: p.oneOrMore(top["kinds"], "inbox.kinds")}
	if len(in.Kinds) == 0 {
		p.bad("inbox.kinds is missing: the kinds of target the extension carries messages to, such as person")
	}
	for _, k := range in.Kinds {
		if k != KindPerson {
			p.newer++
			p.bad("inbox.kinds: %s", notKnown(fmt.Sprintf("the kind %q", k)))
		}
	}
	if raw, ok := top["max_text_kb"]; ok {
		var n int
		if json.Unmarshal(raw, &n) != nil || n < 1 {
			p.bad("inbox.max_text_kb must be a whole number of kilobytes, at least 1")
		}
		in.MaxTextKB = n
	}
	in.Sender = p.oneOrMore(top["sender"], "inbox.sender")
	for _, f := range in.Sender {
		switch {
		case f == "name":
			p.bad("inbox.sender: name is always given and is not listed; the fields that may be are %s", strings.Join(SenderFields, ", "))
		case !slices.Contains(SenderFields, f):
			p.newer++
			p.bad("inbox.sender: %s; the fields are %s", notKnown(fmt.Sprintf("the field %q", f)), strings.Join(SenderFields, ", "))
		}
	}
	if m.Messages == nil || !Takes(m.Messages.Subscribe, TakesMessage) || !Takes(m.Messages.Subscribe, TakesReply) {
		p.bad("inbox needs messages.subscribe entries of the kinds message and reply: what is sent through the extension and the answers to what it brought in")
	}
	return in
}

// InboxProblem says why an inbox extension's own limit does not fit the
// host's, maxBodyKB; "" when it fits or the host has no limit.
func (m *Manifest) InboxProblem(maxBodyKB int) string {
	if m == nil || m.Inbox == nil || maxBodyKB <= 0 || m.Inbox.MaxTextKB <= maxBodyKB {
		return ""
	}
	return fmt.Sprintf("inbox.max_text_kb is %d, above this host's messaging.max_body_kb of %d", m.Inbox.MaxTextKB, maxBodyKB)
}

// CheckPersonName says why name is no person's name; nil when it is one.
func CheckPersonName(name string) error {
	if name == "" || len(name) > PersonNameMax {
		return fmt.Errorf("a person's name has 1 to %d characters", PersonNameMax)
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return fmt.Errorf("a person's name has letters, digits, '.', '_' and '-' only, not %q", r)
		}
	}
	return nil
}

// PersonAddress is a person, and one of their folders, as a target.
func PersonAddress(name, folder string) string {
	if folder == "" {
		return PersonPrefix + name
	}
	return PersonPrefix + name + "/" + folder
}
