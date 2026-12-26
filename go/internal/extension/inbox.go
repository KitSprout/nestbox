package extension

// Inbox extensions. An extension whose manifest has inbox carries the inbox's
// messages to people elsewhere and brings theirs back: a session writes to
// person:<name> with the inbox's own tools, nestbox hands the message to the
// extension that registered the name, and the extension writes a person's
// message with nestbox api send --person. Without one installed none of this
// runs.

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"nestbox/internal/layout"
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

// DefaultMaxBodyKB is messaging.max_body_kb when the host's settings do not
// set it.
const DefaultMaxBodyKB = 64

// InboxText is the permission an inbox extension asks for at its add.
const InboxText = "Carries messages between this host and people elsewhere; Claude can write to them where its row allows."

// Inbox is what an inbox extension declares of itself.
type Inbox struct {
	// Kinds are the kinds of target it carries to; person only for now.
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
		p.bad("%s", notKnown(fmt.Sprintf("the field %q of inbox", k)))
	}
	in := &Inbox{Kinds: p.oneOrMore(top["kinds"], "inbox.kinds")}
	if len(in.Kinds) == 0 {
		p.bad("inbox.kinds is missing: the kinds of target the extension carries messages to, such as person")
	}
	for _, k := range in.Kinds {
		if k != KindPerson {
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

// PersonOf reads person:<name>[/<folder>]; ok is false for any other form.
func PersonOf(address string) (name, folder string, ok bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(address), PersonPrefix)
	if !ok {
		return "", "", false
	}
	name, folder, _ = strings.Cut(rest, "/")
	return name, folder, true
}

// InboxExtension is an installed inbox extension as the inbox goes by it.
type InboxExtension struct {
	Name  string
	Inbox Inbox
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
