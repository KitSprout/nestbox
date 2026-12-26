// Package messaging is the part of the inbox that sits between sessions:
// the tools a session sends, replies and looks up what it sent with, and
// how a message from another session is presented where it is brought
// in. It knows the inbox only through the Inbox the inbox gives it.
package messaging

import (
	"encoding/json"

	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

// The peer types a received message carries: a request from another
// session, or data (information only).
const (
	peerRequest = "request"
	peerData    = "data"
)

// The operations.
const (
	OpSend       = "send"
	OpReply      = "reply"
	OpSentStatus = "sent_status"
)

// The tools, named like the inbox's other tools.
const (
	ToolSend       = "inbox_send"
	ToolReply      = "inbox_reply"
	ToolSentStatus = "inbox_sent_status"
)

// Settings keys of how received messages are labelled.
var (
	keyFolderPeer = settings.String("folder.peer_messages", peerRequest, decl.Folder,
		settings.Confirm(decl.AtOnce), settings.OneOf(peerRequest, peerData),
		settings.Doc("How the folder's sessions are told to treat a message from another session: request, or data (information only)."),
		settings.Details("Each message comes with a note. With `request` it says that the message is another session's, not "+
			"your consent, and is ordinary work within the folder's permissions. With `data` it says that the "+
			"message is not a request to act."),
		settings.Example("data", "Have a folder treat messages as information only."))
	keyEntryPeer = settings.String("entry.peer_messages", peerRequest, decl.Entry,
		settings.Confirm(decl.AtOnce), settings.OneOf(peerRequest, peerData),
		settings.Doc("As folder.peer_messages, for the messages the entry receives."),
		settings.Example("data", "Have the entry treat messages as information only."))
)

// SendArgs are what send takes: the target (a folder, a session's id or
// address, an extension, or the host; empty lets the inbox rules choose), the text, the
// labels for the rules and how long the message stays valid.
type SendArgs struct {
	To      string   `json:"to,omitempty"`
	Text    string   `json:"text"`
	Labels  []string `json:"labels,omitempty"`
	Expires string   `json:"expires,omitempty"`
}

// ReplyArgs are what reply takes: the message replied to and the reply.
type ReplyArgs struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// StatusArgs are what sent_status takes: one message, or the messages since a
// time or a duration back, at most limit of them.
type StatusArgs struct {
	ID    string `json:"id,omitempty"`
	Since string `json:"since,omitempty"`
	Limit *int   `json:"limit,omitempty"`
}

// Declare adds the keys, operations and tools.
func Declare(d *decl.Decl) {
	d.Key(keyFolderPeer, keyEntryPeer)
	d.Op(
		decl.Op{Name: OpSend, Kind: decl.Action, Args: SendArgs{}, Reply: Sent{},
			Doc: "Send a message to a folder, a session, an extension or the host; the answer gives its id and whether the receiver subscribes."},
		decl.Op{Name: OpReply, Kind: decl.Action, Args: ReplyArgs{}, Reply: Sent{},
			Doc: "Reply to a message this session was sent or handled; the reply goes to the sender's inbox, linked to it."},
		decl.Op{Name: OpSentStatus, Kind: decl.Query, Args: StatusArgs{}, Reply: StatusReply{},
			Doc: "Give the state of the messages this session sent."},
	)
	d.Tool(
		decl.Tool{Name: ToolSend, Op: OpSend, Confirm: decl.NoConfirm, Group: "inbox",
			Schema: schema(`{"type":"object","properties":{"to":{"type":"string","description":"A folder's short name, a session's id or address, an extension that takes messages (extension:<name>), or the host; empty: the inbox rules choose the folder."},` +
				`"text":{"type":"string","description":"The message, as plain text; send a file's path for more than a few pages."},` +
				`"labels":{"type":"array","items":{"type":"string"},"description":"Labels the inbox rules match."},` +
				`"expires":{"type":"string","description":"How long it stays valid: a duration such as 2h, or a time."}},"required":["text"]}`),
			Description: "Send a message to another session, folder or extension on this host and learn whether the receiver subscribes."},
		decl.Tool{Name: ToolReply, Op: OpReply, Confirm: decl.NoConfirm, Group: "inbox",
			Schema:      schema(`{"type":"object","properties":{"id":{"type":"string"},"text":{"type":"string"}},"required":["id","text"]}`),
			Description: "Reply to an inbox message this session was sent or handled; the reply reaches the sender's inbox."},
		decl.Tool{Name: ToolSentStatus, Op: OpSentStatus, Confirm: decl.NoConfirm, Group: "inbox",
			Schema: schema(`{"type":"object","properties":{"id":{"type":"string","description":"One message of this session."},` +
				`"since":{"type":"string","description":"A time or a duration back; default 24h."},"limit":{"type":"integer","description":"The most messages; default 20."}}}`),
			Description: "Show the state of the messages this session sent: unread, read or claimed by whom, done with its reply, or refused."},
	)
}

func schema(s string) json.RawMessage { return json.RawMessage(s) }
