package extform

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// How a session takes an extension's messages, as the user chose.
const (
	HandlingData    = "data"    // information only
	HandlingTask    = "task"    // handled as the user wrote for the extension
	HandlingRequest = "request" // requests, acted on like a peer session's
)

// AddressPrefix starts an extension's address as a message's source or
// target: extension:<name>. A folder's short name holds no colon.
const AddressPrefix = "extension:"

// Address is the extension name as a message's source or target.
func Address(name string) string { return AddressPrefix + name }

// Named reads an address of the form extension:<name>.
func Named(address string) (name string, ok bool) {
	name, ok = strings.CutPrefix(address, AddressPrefix)
	return name, ok && manifest.CheckName(name) == nil
}

// Sending is what the user chose for an extension's messages.
type Sending struct {
	// Credential is the SHA-256 of the credential it sends with, in hex.
	Credential string `json:"credential"`
	// Folders are the folders it may send to, the entry among them.
	Folders  []string `json:"folders"`
	Handling string   `json:"handling"`
	// Task is what the user wrote for its messages, for HandlingTask.
	Task string `json:"task,omitempty"`
	// From says which folders' sessions may send it messages; a reply to a
	// message of its own is always let through.
	From Allowed `json:"from,omitzero"`
	// Events says by its code whether it is given an event; one that is not named is on.
	Events map[string]bool `json:"events,omitempty"`
	// Subscribe is what its manifest said it takes when it was last added,
	// set or updated: what the inbox goes by, also while the manifest cannot
	// be read.
	Subscribe []manifest.Take `json:"subscribe,omitempty"`
	// Inbox is what its manifest declared of an inbox extension when it was
	// last added, set or updated; nil for any other.
	Inbox *manifest.Inbox `json:"inbox,omitempty"`
	// Interface is the number that this manifest was written for, and Sends that by it the
	// extension sends messages of its own accord.
	Interface int  `json:"-"`
	Sends     bool `json:"-"`
}

// Agreed is s for the manifest m, to which the user agreed.
func (s Sending) Agreed(m *manifest.Manifest) Sending {
	s.Subscribe, s.Inbox, s.Interface, s.Sends = m.Messages.Subscribe, m.Inbox, m.Interface, m.Messages.Send != ""
	s.Events = s.EventsFor(m.Messages.Subscribe)
	return s
}

// EventsFor says of each event code that takes names whether the extension is given it: all
// that the user did not turn off. nil where takes names none.
func (s Sending) EventsFor(takes []manifest.Take) map[string]bool {
	var out map[string]bool
	for _, code := range manifest.EventsOf(takes) {
		if out == nil {
			out = map[string]bool{}
		}
		on, chosen := s.Events[code]
		out[code] = on || !chosen
	}
	return out
}

// GivenEvent says whether the extension is given the opening or the end, state, of an event of
// the code: an entry takes it, and the user left it on.
func (s Sending) GivenEvent(code, state string) bool {
	_, takes := manifest.TakeFor(s.Subscribe, manifest.Thing{Kind: manifest.TakesEvent, Code: code, State: state})
	return takes && s.Interface > 1 && s.EventsFor(s.Subscribe)[code]
}

// EventsOn says whether the extension is given any event.
func (s Sending) EventsOn() bool {
	for _, on := range s.EventsFor(s.Subscribe) {
		if on && s.Interface > 1 {
			return true
		}
	}
	return false
}

// EventsShown are the events that the extension is given, for a menu and a statement.
func (s Sending) EventsShown(takes []manifest.Take) string {
	on := s.EventsFor(takes)
	codes := slices.DeleteFunc(manifest.EventsOf(takes), func(c string) bool { return !on[c] })
	if len(codes) == 0 {
		return "none"
	}
	return strings.Join(codes, ", ")
}

// Sending is the record's choice for messages; one without any is data sent
// nowhere.
func (r Record) Sending() Sending {
	if r.Messages == nil {
		return Sending{Handling: HandlingData}
	}
	s := *r.Messages
	if !slices.Contains([]string{HandlingTask, HandlingRequest}, s.Handling) {
		s.Handling = HandlingData
	}
	return s
}

// CredentialFile is the file that holds an extension's credential: a name no
// secret setting can have, since a setting's key starts with a letter.
func CredentialFile(lay layout.Layout, name string) string {
	return filepath.Join(lay.ExtensionSecrets(name), ".credential")
}

// HashOf is the form a credential is kept in by the record.
func HashOf(credential string) string {
	sum := sha256.Sum256([]byte(credential))
	return hex.EncodeToString(sum[:])
}

// Credential reads the credential of the extension name; "" when it has
// none.
func Credential(lay layout.Layout, name string) string {
	if manifest.CheckName(name) != nil {
		return ""
	}
	b, _, _ := fsx.ReadIfExists(CredentialFile(lay, name))
	return strings.TrimSpace(string(b))
}

// Holds says whether credential is the one the record keeps.
func (s Sending) Holds(credential string) bool { return holds(s.Credential, credential) }

// Known says whether credential is the extension's.
func (r Row) Known(credential string) bool { return holds(r.Credential, credential) }

func holds(hash, credential string) bool {
	return credential != "" && subtle.ConstantTimeCompare([]byte(HashOf(credential)), []byte(hash)) == 1
}

// Operation names of the extensions' messages.
const (
	// OpAPISend is nestbox api send: an extension's message.
	OpAPISend = "api_send"
	// OpDelivery answers which items of the delivery lists bring an extension's
	// messages into conversations, and which settings would change them.
	OpDelivery = "extension_delivery"
)

// What nestbox does next with a message that waits.
const (
	NextTurn         = "next_turn"     // it comes in at the user's next turn in its session
	NextNow          = "automatic"     // it comes in as soon as its session can take it
	NextAt           = "scheduled"     // it comes in at the time
	NextAsk          = "ask"           // the user is asked about it as soon as its session is idle
	NextSession      = "new_session"   // a new session opens for it
	NextExpires      = "expires"       // its validity ends, at the time, before it comes in
	NextRetry        = "retry"         // it is handed to its extension again, at the time
	NextQueued       = "queued"        // it is being handed to its extension, or waits behind another
	NextOtherAccount = "other_account" // its session belongs to another account
	NextNeedsRestart = "needs_restart" // its folder runs under another account
	NextYourAnswer   = "your_answer"   // its session waits for an answer of the user's
	NextWhenOpen     = "when_open"     // its session is not open
	NextManual       = "manual"        // it comes in only when it is asked for
	NextKeptOut      = "kept_out"      // the settings of its folder let nothing begin a turn there
)

// Next is the step planned for a message that waits.
type Next struct {
	What string     `json:"what" as:"action" doc:"next_turn, automatic, scheduled, ask, new_session, expires, retry, queued, other_account, needs_restart, your_answer, when_open, kept_out or manual"`
	At   *time.Time `json:"at,omitempty" doc:"when, where a time is known"`
}

// Says is the step in words that stand after a comma or a semicolon, for Claude or a program,
// of whom the user is somebody else; nil is a message that nobody gets by itself.
func (n *Next) Says(zone *time.Location) string {
	return n.says(zone, "the user's", "the user is", "the user has", "the user asks")
}

// Tells is Says for the user.
func (n *Next) Tells(zone *time.Location) string {
	return n.says(zone, "your", "you are", "you have", "you ask")
}

func (n *Next) says(zone *time.Location, whose, is, has, asks string) string {
	asked := "it comes in only when " + asks + " for it in a session"
	if n == nil {
		return asked
	}
	at := ""
	if n.At != nil {
		at = " at " + textfmt.Time(*n.At, zone)
	}
	switch n.What {
	case NextTurn:
		return "it comes in with " + whose + " next message in its session"
	case NextNow:
		return "it comes in as soon as its session can take it"
	case NextAt:
		return "it comes in" + at
	case NextAsk:
		return is + " asked about it as soon as its session is idle"
	case NextSession:
		return "a new session opens for it"
	case NextExpires:
		return "its validity ends" + at + ", before it comes in"
	case NextRetry:
		return "it is handed to its extension again" + at
	case NextQueued:
		return "it is handed to its extension"
	case NextOtherAccount:
		return "it comes in once the account of its session is in use"
	case NextNeedsRestart:
		return "it comes in once its folder was restarted, which runs under another account"
	case NextYourAnswer:
		return "it comes in once " + has + " answered in its session"
	case NextWhenOpen:
		return "it comes in once its session is open"
	case NextKeptOut:
		return "it waits: Claude Code's settings for its folder let nothing begin a turn there"
	}
	return asked
}

// APISendArgs are an extension's message. Without ReplyTo and To it belongs to no
// folder.
type APISendArgs struct {
	From       string   `json:"from"`
	Credential string   `json:"credential"`
	To         string   `json:"to,omitempty"`
	Title      string   `json:"title,omitempty"`
	Text       string   `json:"text"`
	ReplyTo    string   `json:"reply_to,omitempty"`
	ID         string   `json:"id,omitempty"`
	Labels     []string `json:"labels,omitempty"`
	Expires    string   `json:"expires,omitempty"`
	Handling   string   `json:"handling,omitempty"`
	// Person is who wrote it, for a message an inbox extension brings in
	// from a person elsewhere.
	Person *PersonInput `json:"person,omitempty"`
}

// APISendSchema is the version of the form of that answer. Under 1 next had after for a
// message held until a time, which is scheduled now, among other words, and delivery was
// subscribed for one that expires before it comes in, which waits now.
const APISendSchema = 2

// APISendReply answers a message taken.
type APISendReply struct {
	Schema    int    `json:"schema" doc:"the version of this answer's form"`
	ID        string `json:"id" doc:"the message, as nestbox inbox read takes it"`
	Delivery  string `json:"delivery" doc:"subscribed: it comes into a session, or a session is told of it, as next says; waits: nothing brings it into a session, so it waits in the inbox and comes in only when the user asks for it; a duplicate may have been handled before"`
	Next      *Next  `json:"next" doc:"what nestbox does next with it; null when nobody gets it by itself, or it was handled before"`
	Duplicate bool   `json:"duplicate,omitempty" doc:"whether a message with the same own id was taken before"`
}

// DeliveryArgs name an extension with the folders that it sends to, and ask how its
// messages come into their sessions, by the folders' delivery lists and the host's, where
// those that it leaves without a folder are looked up. Had are the folders that it sent to
// so far, none at an add. Shown is what its menu shows of that, nil for what the lists have
// now, and Do what the user picks in one of its rows.
type DeliveryArgs struct {
	Extension string         `json:"extension"`
	Folders   []string       `json:"folders,omitempty"`
	Had       []string       `json:"had"`
	Shown     *DeliveryShown `json:"shown,omitempty"`
	Do        *decl.ListDo   `json:"do,omitempty"`
}

// DeliveryWay is how an extension's messages come in, as the item that decides for them has
// it: manual where none does.
type DeliveryWay struct {
	Way     string         `json:"way"`
	Timing  map[string]any `json:"timing,omitempty"`
	Session string         `json:"session,omitempty"`
}

// DeliveryShown is that as the menu shows it. Differs are the fields that are not the same
// in every list, and Picked those that the user chose there: these alone are written to the
// lists that the extension had, and a folder newly chosen gets all that is shown, manual
// where that differs.
type DeliveryShown struct {
	DeliveryWay
	Differs []string `json:"differs,omitempty"`
	Picked  []string `json:"picked,omitempty"`
}

// DeliveryEdit is one setting to change, as the change of several settings
// takes it.
type DeliveryEdit struct {
	Key    string `json:"key"`
	Folder string `json:"folder,omitempty"`
	Value  string `json:"value"`
}

// DeliveryReply says how the extension's messages come in.
type DeliveryReply struct {
	Shown DeliveryShown  `json:"shown"`
	Rows  []decl.ListRow `json:"rows"` // of the menu, those that what is shown has
	// Refused is why what was picked is not taken; the rest is as before then.
	Refused string `json:"refused,omitempty"`
	// Says is what the lists do then, in sentences.
	Says []string `json:"says,omitempty"`
	// Edits make the lists as what is shown asks, and Own are the folders that get a list
	// of their own by that.
	Edits []DeliveryEdit `json:"edits"`
	Own   []string       `json:"own,omitempty"`
	// Follow are the folders it sends to that go by the host's list then.
	Follow []string `json:"follow,omitempty"`
}

// Under is what stays of s for a manifest with messages m: without
// messages.send the extension only answers, so the folders it might send to
// and how Claude took its messages go. A folder's item for it stays,
// since its answers come in by it.
func (s Sending) Under(m *manifest.Messages) Sending {
	if m.Send == "" {
		s.Folders, s.Handling, s.Task = nil, HandlingData, ""
	}
	s.Events = s.EventsFor(m.Subscribe) // one that is gone is asked about anew where it comes back
	return s
}
