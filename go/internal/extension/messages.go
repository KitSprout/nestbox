package extension

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"path/filepath"
	"slices"
	"strings"
	"time"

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
	// Subscribe is what its manifest said it takes when it was last added,
	// set or updated: what the inbox goes by, also while the manifest cannot
	// be read.
	Subscribe []manifest.Take `json:"subscribe,omitempty"`
	// Inbox is what its manifest declared of an inbox extension when it was
	// last added, set or updated; nil for any other.
	Inbox *manifest.Inbox `json:"inbox,omitempty"`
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

// Sends is what the user chose for the extension's messages, by its record
// alone; false when that cannot be read or it was given no credential.
func (x *Installed) Sends() (Sending, bool) {
	if x.Unread || x.Record.Messages == nil || x.Record.Messages.Credential == "" {
		return Sending{}, false
	}
	return x.Record.Sending(), true
}

// credentialFile is the file that holds an extension's credential: a name no
// secret setting can have, since a setting's key starts with a letter.
func credentialFile(lay layout.Layout, name string) string {
	return filepath.Join(lay.ExtensionSecrets(name), ".credential")
}

// hashOf is the form a credential is kept in by the record.
func hashOf(credential string) string {
	sum := sha256.Sum256([]byte(credential))
	return hex.EncodeToString(sum[:])
}

// IssueCredential gives the extension name a new credential, written where
// only the user reads it, and returns the form the record keeps.
func IssueCredential(lay layout.Layout, name string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	c := hex.EncodeToString(b)
	if err := fsx.EnsureDir(lay.ExtensionSecrets(name)); err != nil {
		return "", err
	}
	if err := fsx.WriteFile(credentialFile(lay, name), []byte(c+"\n"), layout.FileMode); err != nil {
		return "", err
	}
	return hashOf(c), nil
}

// Credential reads the credential of the extension name; "" when it has
// none.
func Credential(lay layout.Layout, name string) string {
	if manifest.CheckName(name) != nil {
		return ""
	}
	b, _, _ := fsx.ReadIfExists(credentialFile(lay, name))
	return strings.TrimSpace(string(b))
}

// Holds says whether credential is the one the record keeps.
func (s Sending) Holds(credential string) bool { return holds(s.Credential, credential) }

// Known says whether credential is the extension's.
func (r Row) Known(credential string) bool { return holds(r.Credential, credential) }

func holds(hash, credential string) bool {
	return credential != "" && subtle.ConstantTimeCompare([]byte(hashOf(credential)), []byte(hash)) == 1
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
)

// Next is the step planned for a message that waits.
type Next struct {
	What string     `json:"what" as:"action" doc:"next_turn, automatic, scheduled, ask, new_session, expires, retry, queued, other_account, needs_restart, your_answer, when_open or manual"`
	At   *time.Time `json:"at,omitempty" doc:"when, where a time is known"`
}

// Says is the step in words that stand after a comma or a semicolon; nil is a message
// that nobody gets by itself.
func (n *Next) Says(zone *time.Location) string {
	if n == nil {
		return "it waits in the inbox until somebody takes it"
	}
	at := ""
	if n.At != nil {
		at = " at " + textfmt.Time(*n.At, zone)
	}
	switch n.What {
	case NextTurn:
		return "it comes in at the user's next turn in its session"
	case NextNow:
		return "it comes in as soon as its session can take it"
	case NextAt:
		return "it comes in" + at
	case NextAsk:
		return "the user is asked about it as soon as its session is idle"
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
		return "it comes in once the user has answered in its session"
	case NextWhenOpen:
		return "it comes in once its session is open"
	}
	return "it waits in the inbox until somebody takes it"
}

// APISendArgs are an extension's message. Without ReplyTo and To it belongs to no
// folder.
type APISendArgs struct {
	From       string   `json:"from"`
	Credential string   `json:"credential"`
	To         string   `json:"to,omitempty"`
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
	Delivery  string `json:"delivery" doc:"subscribed: it comes into a session, or a session is told of it, as next says; waits: nothing brings it into a session, so it waits in the inbox until somebody takes it; a duplicate may have been handled before"`
	Next      *Next  `json:"next" doc:"what nestbox does next with it; null when nobody gets it by itself, or it was handled before"`
	Duplicate bool   `json:"duplicate,omitempty" doc:"whether a message with the same own id was taken before"`
}

// The ways in which an extension's messages come in that its menu offers, as the items
// of folder.deliver have them.
const (
	WayManual    = "manual"
	WayNextTurn  = "next_turn"
	WayAutomatic = "automatic"
	WayScheduled = "scheduled"
	WayAskFirst  = "ask_first"
)

// DeliveryArgs name an extension and, to ask what would change, the folders that it
// sends to, and how its messages are to come into their sessions there: Way as an item
// of folder.deliver has it, "" is manual, and Every, with scheduled, how long they gather.
// Had are the folders that it sent to so far, none at an add: only the lists of these and
// of Folders are changed. Without it (null) it goes from every list that Folders do not
// name. Keep, where the way was not chosen anew, leaves the lists of the folders in Had
// as they are, one without an item for it too; a folder that is new gets the item of
// Way and Every, unless it has one for the extension already.
type DeliveryArgs struct {
	Extension string   `json:"extension"`
	Folders   []string `json:"folders,omitempty"`
	Had       []string `json:"had"`
	Way       string   `json:"way,omitempty"`
	Every     string   `json:"every,omitempty"`
	Keep      bool     `json:"keep,omitempty"`
}

// DeliveryWay is how an extension's messages come into a folder's sessions: the way of
// the item that decides for them, manual where none does, and with scheduled its every,
// "" for another timing.
type DeliveryWay struct {
	Way   string `json:"way"`
	Every string `json:"every,omitempty"`
}

// DeliveryEdit is one setting to change, as the change of several settings
// takes it.
type DeliveryEdit struct {
	Key    string `json:"key"`
	Folder string `json:"folder,omitempty"`
	Value  string `json:"value"`
}

// DeliveryReply says where the extension's messages come in now.
type DeliveryReply struct {
	// Edits make the lists as the arguments ask.
	Edits []DeliveryEdit `json:"edits"`
	// Ways are how they come into each folder now.
	Ways map[string]DeliveryWay `json:"ways"`
	// Halts are the folders whose sessions start in a permission mode where a
	// turn of their own stops at a permission question; Refuses those whose
	// mode denies the question, so the messages wait for the next turn there.
	Halts   []string `json:"halts"`
	Refuses []string `json:"refuses"`
}

// Under is what stays of s for a manifest with messages m: without
// messages.send the extension only answers, so the folders it might send to
// and how Claude took its messages go. A folder's item for it stays,
// since its answers come in by it.
func (s Sending) Under(m *manifest.Messages) Sending {
	if m.Send == "" {
		s.Folders, s.Handling, s.Task = nil, HandlingData, ""
	}
	return s
}
