package extension

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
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

// SendingOf is what the user chose for the messages of the installed
// extension name, read from its record alone; false when none is installed
// under the name or it was given no credential.
func SendingOf(lay layout.Layout, name string) (Sending, bool) {
	var r Record
	if manifest.CheckName(name) != nil {
		return Sending{}, false
	}
	b, ok, err := fsx.ReadIfExists(lay.ExtensionRecord(name))
	if !ok || err != nil || json.Unmarshal(b, &r) != nil || r.Messages == nil || r.Messages.Credential == "" {
		return Sending{}, false
	}
	return r.Sending(), true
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
func (s Sending) Holds(credential string) bool {
	return credential != "" && subtle.ConstantTimeCompare([]byte(hashOf(credential)), []byte(s.Credential)) == 1
}

// Operation names of the extensions' messages.
const (
	// OpAPISend is nestbox api send: an extension's message.
	OpAPISend = "api_send"
	// OpDelivery answers which subscription items bring an extension's
	// messages into conversations, and which settings would change them.
	OpDelivery = "extension_delivery"
	// OpChanged tells the inbox that an extension was added, set, updated or
	// removed: what waits for it is tried at once, or taken back.
	OpChanged = "extension_changed"
)

// ChangedArgs name the extension that changed.
type ChangedArgs struct {
	Extension string `json:"extension"`
}

// What nestbox does next with a message that waits.
const (
	NextTurn    = "next_turn"   // it comes in at the user's next turn there
	NextSession = "new_session" // it comes in when a new session starts
	NextAfter   = "after"       // a time of day holds it back until the time; then it comes in
	NextExpires = "expires"     // its validity ends, at the time, while it is held back
	NextRetry   = "retry"       // it is handed to its extension again, at the time
	NextQueued  = "queued"      // it is being handed to its extension, or waits behind another
)

// Next is the step planned for a message that waits.
type Next struct {
	What string     `json:"what" as:"action" doc:"next_turn, new_session, after, expires, retry or queued"`
	At   *time.Time `json:"at,omitempty" doc:"when, for after, expires and retry"`
}

// APISendArgs are an extension's message. Without ReplyTo and To it goes to
// the one folder the user chose.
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

// APISendReply answers a message taken.
type APISendReply struct {
	ID        string `json:"id" doc:"the message, as nestbox inbox read takes it"`
	Delivery  string `json:"delivery" doc:"subscribed: the receiver's subscription brings it in; waits: no open session there subscribes to it, so it waits until it is asked for or one that does is open again"`
	Next      *Next  `json:"next" doc:"what nestbox does next with it; null when it waits, or was handled before"`
	Duplicate bool   `json:"duplicate,omitempty" doc:"whether a message with the same own id was taken before"`
}

// DeliveryArgs name an extension and, to ask what would change, the folders
// whose conversations its messages are to come into; none takes them out of
// every folder. When is how they come in there (turn, auto or ask; "" is
// turn) and Every, with auto or ask, how long they gather first. Keep leaves
// the items a folder has as they are, whatever their way; a folder without
// one gets the item of When and Every.
type DeliveryArgs struct {
	Extension string   `json:"extension"`
	Folders   []string `json:"folders,omitempty"`
	When      string   `json:"when,omitempty"`
	Every     string   `json:"every,omitempty"`
	Keep      bool     `json:"keep,omitempty"`
}

// DeliveryWay is how an extension's messages come into a folder's
// conversations: a subscription's when, as written, turn when absent, and its
// every, "" when absent.
type DeliveryWay struct {
	When  string `json:"when"`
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
	// Into are the folders whose subscription names the extension.
	Into []string `json:"into"`
	// Covered are the folders that subscribe to every message sent to them.
	Covered []string `json:"covered"`
	// Edits make the subscriptions as the arguments ask.
	Edits []DeliveryEdit `json:"edits"`
	// Ways are how they come into each folder of Into, by the first item
	// there that names the extension.
	Ways map[string]DeliveryWay `json:"ways"`
	// Halts are the folders whose sessions start in a permission mode where a
	// turn of their own stops at a permission question; Refuses those whose
	// mode denies the question, so the messages wait for the next turn there.
	Halts   []string `json:"halts"`
	Refuses []string `json:"refuses"`
}

// SaveSending writes what the user chose for the messages of the installed
// extension name into its record, under the extensions' lock.
func SaveSending(lay layout.Layout, clk clock.Clock, name string, s Sending) error {
	return saveSending(lay, clk, name, &s)
}

// Under is what stays of s for a manifest with messages m: without
// messages.send the extension only answers, so the folders it might send to
// and how Claude took its messages go. A folder's subscription to it stays,
// since its answers come in by it.
func (s Sending) Under(m *manifest.Messages) Sending {
	if m.Send == "" {
		s.Folders, s.Handling, s.Task = nil, HandlingData, ""
	}
	return s
}

// DropSending takes it out of the record: the extension's manifest has no
// messages any more.
func DropSending(lay layout.Layout, clk clock.Clock, name string) error {
	return saveSending(lay, clk, name, nil)
}

func saveSending(lay layout.Layout, clk clock.Clock, name string, s *Sending) error {
	release, err := Lock(lay, clk)
	if err != nil {
		return err
	}
	defer release()
	b, err := os.ReadFile(lay.ExtensionRecord(name))
	if err != nil {
		return err
	}
	var rec Record
	if err := json.Unmarshal(b, &rec); err != nil {
		return err
	}
	rec.Messages = s
	return Save(lay, name, rec)
}
