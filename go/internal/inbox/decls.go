package inbox

import (
	"encoding/json"
	"fmt"
	"time"

	"nestbox/internal/core/change"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/question"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/rules"
	"nestbox/internal/settings"
)

// Name is the module's name; its tables are prefixed with it.
const Name = "inbox"

// Fixed values.
const (
	// deliveryAckWait is how long a message brought into a turn waits for the
	// hook to report it delivered before it counts as unread again.
	deliveryAckWait = 30 * time.Second
	// turnTextPerMessage is the most of one message's body a turn's text
	// carries; turnTextMax bounds all the inbox brings into a turn.
	turnTextPerMessage = 1500
	turnTextMax        = hooktext.TurnTextMax
	// startMessagesTextMax is the share of the session-start text the
	// messages get: what is left of the whole answer after the events'
	// share and the headroom for the session's address and title lines.
	startMessagesTextMax = 2000
	startHeadroom        = 1000
	// minBodyShown is the least of a body worth giving once it is cut to make
	// room for the count of the messages that wait.
	minBodyShown = 200
	// listCut is how many rows `nestbox inbox --all` and inbox_list with all
	// show unless a limit says otherwise.
	listCut = 30
	// rateWindow is the span messaging.rate_per_minute counts over.
	rateWindow = time.Minute
	// firstWordsMax is the length of a message's first words in the
	// statement of a deletion.
	firstWordsMax = 60
	// inboxTextChars (fixed.inbox_text_chars) is how much of a message's
	// body a row of the inbox list carries; inbox read gives it whole.
	inboxTextChars = 200
	// schema is the message format's version.
	schema = 1
)

// The states of a message.
const (
	StateUnread     = "unread"
	StateRead       = "read"
	StateInProgress = "in_progress"
	StateDone       = "done"
	StateSkipped    = "skipped"
	StateExpired    = "expired"
	// StateFailed: an extension could not take it; it has ended.
	StateFailed = "failed"
)

// unhandled are the states of a message still to be handled; the others have
// ended.
var unhandled = []string{StateUnread, StateRead, StateInProgress}

// The kinds of a message.
const (
	KindMessage = "message"
	KindReply   = "reply"
	KindEvent   = "event"
	// KindStatus tells an extension how a message of its own ended.
	KindStatus = "status"
	// KindState tells an inbox extension that a message it brought in
	// changed state.
	KindState = "state"
)

// The types of a source and of a target.
const (
	SourceSession = "session"
	SourceNestbox = "nestbox"
	// SourceExtension is an installed extension that sends messages, proven
	// by its credential; its id is its name.
	SourceExtension = "extension"
	// SourcePerson is a person elsewhere whose message an inbox extension
	// brought in; its id is the person's name.
	SourcePerson = "person"
	// Reserved for messages from outside this host; refused until built.
	SourceExternal = "external"

	TargetSession = "session"
	TargetFolder  = "folder"
	TargetHost    = "host"
	TargetNone    = "none"
	// TargetExtension is an extension that takes messages.
	TargetExtension = "extension"
	// TargetPerson is a person elsewhere, reached through the inbox
	// extension that registered the name.
	TargetPerson = "person"
)

// The answers on delivery: a subscription of the receiver matches the
// message, or none does now and it waits: for a query, or for a session that
// subscribes to it to be open again.
const (
	DeliverySubscribed = "subscribed"
	DeliveryWaits      = "waits"
)

// Reasons of a refused write, as message_rejected and the answer carry them.
const (
	ReasonScope         = "scope"
	ReasonRate          = "rate"
	ReasonSize          = "size"
	ReasonCapacity      = "capacity"
	ReasonTargetUnknown = "target_unknown"
	ReasonSource        = "source"
	ReasonNotAllowed    = "not_allowed"
	// ReasonTargetAmbiguous: two inbox extensions registered the name.
	ReasonTargetAmbiguous = "target_ambiguous"
	// ReasonExtensionRemoved: a reply to a message of an inbox extension
	// that was removed.
	ReasonExtensionRemoved = "extension_removed"
)

// Scopes of sending.
const (
	scopeHost   = "host"
	scopeFolder = "folder"
)

// Settings keys of the inbox and of sending.
var (
	keyCapacity = settings.Int("inbox.capacity", 10000, decl.Host, settings.Confirm(decl.AtOnce), settings.Min(1),
		settings.Doc("The number of messages the inbox holds before it refuses writes from sessions."),
		settings.Details("When it is full, ended messages make room first. When none is left, writes from sessions are "+
			"refused and the event `inbox_full` opens."),
		settings.Example("20000", "Let the inbox hold twice as many messages."))
	keyFinishedRetention = settings.Duration("inbox.finished_retention", "720h", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(time.Hour),
		settings.Doc("Handled, skipped, expired and failed messages are deleted after this."),
		settings.Example("7d", "Delete ended messages after a week."))
	keyClaimWarn = settings.Duration("inbox.claim_warn_after", "24h", decl.Host, settings.Confirm(decl.AtOnce),
		settings.Doc("A message claimed and unfinished this long is counted in status."),
		settings.Details("A session claims a message to work on it, so the count shows work that was taken up and not "+
			"finished. `nestbox status` shows it."),
		settings.Example("6h", "Count a claimed message after six hours."))
	keyUnreadWarn = settings.Duration("inbox.unread_warn_after", "24h", decl.Host, settings.Confirm(decl.AtOnce),
		settings.Doc("A message unread this long is counted in status, without its sender or content."),
		settings.Details("`nestbox status` shows the count."),
		settings.Example("3d", "Count an unread message only after three days."))
	keyRate = settings.IntOrOff("messaging.rate_per_minute", settings.On(60), decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(1),
		settings.Doc("The messages one session may send per minute; off: no cap."),
		settings.Details("A message over the cap is refused; the session is told to wait and send again."),
		settings.Example("20", "Let a session send at most 20 messages a minute."))
	keyMaxBody = settings.IntOrOff("messaging.max_body_kb", settings.On(64), decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(1),
		settings.Doc("The largest message body in kilobytes; off: no cap. Send a file's path for more."),
		settings.Example("256", "Allow messages of up to 256 KB."))
	keySenderOnly = settings.Bool("entry.sender_only", false, decl.Entry, settings.Confirm(decl.AtOnce),
		settings.Doc("On: what the entry's subscriptions bring in from other sessions is given as senders and counts; content only when asked."),
		settings.Details("The entry can change the setup, so this keeps the text of other sessions out of it until it is "+
			"asked for."),
		settings.Example("true", "Show the entry who wrote, not what."))
	keyDefaultScope = settings.String("defaults.messaging.scope", scopeHost, decl.Host,
		settings.Confirm(decl.Confirmed), settings.OneOf(scopeHost, scopeFolder),
		settings.Doc("The host default of folder.messaging.scope; the entry's sessions send under it."),
		settings.Details("It counts for every folder without a value of its own, and for the entry. `folder.messaging.scope` "+
			"says what each value allows."),
		settings.Example("folder", "Let sessions write only to their own folder and the entry."))
	keyDefaultPairs = settings.Items("defaults.messaging.scope_pairs", []any{}, decl.Host,
		settings.Confirm(decl.Confirmed), settings.Valid(checkPairs), settings.DefaultText("[]"),
		settings.Doc("The host default of folder.messaging.scope_pairs."),
		settings.Details("Each item is a table with `to`, the folder that may be written to, and `from`, the folder that may "+
			"write. Without `from` it holds for every folder. The pairs count only where the scope is `folder`."),
		settings.Example(`'[{from = "web", to = "docs"}]'`, "Let web's sessions also write to docs."))
	keyFolderScope = settings.Inherit("folder.messaging.scope", decl.Folder, keyDefaultScope,
		settings.Doc("Where the folder's sessions may send: host, anywhere on this host; folder, only to "+
			"their own folder, the entry and the scope pairs."),
		settings.Details("A message outside the scope is refused and kept, so that you can read it with `nestbox blocked`."),
		settings.Example("folder", "Let a folder's sessions write only to their own folder and the entry."))
	keyFolderPairs = settings.Inherit("folder.messaging.scope_pairs", decl.Folder, keyDefaultPairs,
		settings.Doc("Extra {from, to} pairs of folders a folder restricted to itself may send between."),
		settings.Details("Each item is a table with `to`, the folder that may also be written to. The pairs count only where "+
			"`folder.messaging.scope` is `folder`."),
		settings.Example(`'[{to = "docs"}]'`, "Let a restricted folder also write to docs."))
	keyUntargeted = settings.String("rules.default_handler.untargeted", "", decl.Rules,
		settings.Confirm(decl.Confirmed),
		settings.Doc("The folder that handles messages sent with no target; empty: the entry."),
		settings.Takes("a folder's short name"),
		settings.Details("A message without a target goes to the first rule of `rules.dispatch` that matches, then to this "+
			"folder, then to the entry."),
		settings.Example("notes", "Give such messages to notes."))
	keyDispatch = settings.Items("rules.dispatch", []any{}, decl.Rules, settings.Confirm(decl.Confirmed),
		settings.Valid(checkDispatch), settings.DefaultText("unset"),
		settings.Doc("The [[dispatch]] rules: from, label and to; the first that matches an untargeted message names its folder."),
		settings.Takes("a list of tables"),
		settings.Details("Each rule is a table. `to` is the folder that gets the message. `from` (a folder, a session's "+
			"address or `nestbox`) and `label` narrow it, each one text or a list; what is left out matches "+
			"everything. A rule whose folder is not listed is skipped, and the event `rules_disabled` names it."),
		settings.Example(`'[{label = "docs", to = "docs"}]'`, "Send messages labelled docs to the folder docs."))
)

// checkPairs checks a list of scope pairs: tables with a folder in to and
// optionally one in from.
func checkPairs(items []any) error {
	for i, it := range items {
		t, ok := it.(map[string]any)
		if !ok {
			return fmt.Errorf("item %d must be a table {from, to}", i+1)
		}
		if s, ok := t["to"].(string); !ok || s == "" {
			return fmt.Errorf("item %d needs to, a folder's short name", i+1)
		}
		if v, ok := t["from"]; ok {
			if _, ok := v.(string); !ok {
				return fmt.Errorf("item %d: from must be a folder's short name", i+1)
			}
		}
	}
	return nil
}

// checkDispatch checks the dispatch rules.
func checkDispatch(items []any) error {
	_, err := rules.Parse(items)
	return err
}

// Event codes of the inbox.
var (
	codeFull = events.Define("inbox_full", events.Action, events.Brief("inbox full"),
		events.Says("", "The inbox is full ({capacity} messages) and refuses new ones from sessions.",
			"Run 'nestbox inbox' to handle some, or raise inbox.capacity."),
		events.Doc("The inbox holds inbox.capacity messages and refuses new ones from sessions, so sessions cannot send until room is made; it closes once the inbox holds fewer."))
	codeRejected = events.Define("message_rejected", events.Record, events.Brief("message refused"),
		events.Says("", "Message from {sender} to {target} refused ({reason}).", ""),
		events.Doc("A message was refused at the inbox: out of scope, over the rate or size cap, the inbox full, or an unknown target."))
	codeRulesDisabled = events.Define("rules_disabled", events.Action, events.Brief("rule {rule} off"),
		events.Says("", "Inbox rule {rule} names folder {folder}, which is not listed, so it is skipped.",
			"Change it in config/rules.toml, then acknowledge this."),
		events.Doc("An inbox rule names a folder that is not listed, so it is skipped; acknowledge it once the rules are changed."))
)

// Operation names; the tools have the names in tool*.
const (
	OpList        = "inbox"
	OpRead        = "inbox_read"
	OpMark        = "inbox_mark"
	OpClaim       = "inbox_claim"
	OpReassign    = "inbox_reassign"
	OpSubscribe   = "inbox_subscribe"
	OpUnsubscribe = "inbox_unsubscribe"
	OpDelete      = "inbox_delete"
	OpTargets     = "inbox_targets"
	// OpDelivered is the hook program's report that the turn's text it was
	// given reached Claude Code.
	OpDelivered = "hook_text_delivered"

	ToolList = "inbox_list"

	// KindDelete is the change kind of deleting a message.
	KindDelete = "inbox_delete"
)

// ListArgs select messages. Folder names a folder ("*" every one); State one
// state; All adds the ended ones; Since and Until are a time or a duration
// back from now; Limit cuts a list with All (0: no cut).
type ListArgs struct {
	Folder string `json:"folder,omitempty"`
	State  string `json:"state,omitempty"`
	// From keeps the messages of one sender: a session's address or id, a
	// folder, extension:<name>, or person:<name>.
	From  string `json:"from,omitempty"`
	All   bool   `json:"all,omitempty"`
	Since string `json:"since,omitempty"`
	Until string `json:"until,omitempty"`
	Limit *int   `json:"limit,omitempty"`
}

// IDArgs name one message.
type IDArgs struct {
	ID string `json:"id"`
}

// MarkArgs mark a message.
type MarkArgs struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

// ReassignArgs hand a message over to another target.
type ReassignArgs struct {
	ID string `json:"id"`
	To string `json:"to"`
}

// SubscribeArgs are a session's own subscription items: short words or
// tables, as folder.subscribe takes them.
type SubscribeArgs struct {
	Items []any `json:"items,omitempty"`
}

// DeliveredArgs are the hook's report: the event whose text was delivered.
type DeliveredArgs struct {
	Event string `json:"event"`
	ID    string `json:"id,omitempty"`
}

// ListReply is the list of messages.
type ListReply struct {
	Messages  []Row `json:"messages"`
	Total     int   `json:"total"`
	Truncated bool  `json:"truncated,omitempty"`
}

// MarkReply is a message's state after a mark, a claim or a read.
type MarkReply struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

// WriteReply answers a write or a hand-over: the message's id and whether a
// subscription of the receiver brings it in.
type WriteReply struct {
	ID       string `json:"id"`
	Delivery string `json:"delivery"`
	// Next is what nestbox does next with it; nil when nothing is planned as things stand.
	Next *extension.Next `json:"next"`
	// NotSupported says the target is on another host: the message is
	// kept, and carrying it is not supported yet.
	NotSupported bool `json:"not_supported,omitempty"`
	Duplicate    bool `json:"duplicate,omitempty"`
}

// SubscribeReply lists the session's own items in effect.
type SubscribeReply struct {
	Items []any `json:"items"`
}

var limits = []decl.Limit{
	{Name: "inbox_prompts_that_look_like_the_users",
		Text: "A prompt scheduled inside a session, the first prompt of a session that another session opened, or a line a local program writes to one looks like the user's: messages that wait for the user's next turn come in with it."},
	{Name: "messaging_label_is_a_hint",
		Text: "Whether a message is a request or data is a hint to the model; a session may still act on a message labelled data."},
	{Name: "inbox_no_delivery_without_hook",
		Text: "Where the hook cannot bring text into a session, or in a session not opened by a nestbox service, the inbox brings nothing in; messages stay unread and are found by query."},
}

var migrations = []decl.Migration{
	{Version: 1, SQL: `
CREATE TABLE inbox_messages (
	id TEXT PRIMARY KEY,
	schema INTEGER NOT NULL,
	kind TEXT NOT NULL,
	source_type TEXT NOT NULL,
	source_id TEXT NOT NULL DEFAULT '',
	source_address TEXT NOT NULL DEFAULT '',
	source_folder TEXT NOT NULL DEFAULT '',
	target_type TEXT NOT NULL,
	target_address TEXT NOT NULL DEFAULT '',
	target_folder TEXT NOT NULL DEFAULT '',
	target_session TEXT NOT NULL DEFAULT '',
	body TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	reply_to TEXT NOT NULL DEFAULT '',
	event TEXT NOT NULL DEFAULT '',
	labels TEXT NOT NULL DEFAULT '',
	expires_at INTEGER,
	source_msg_id TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX inbox_messages_dedup ON inbox_messages (source_type, source_id, source_msg_id) WHERE source_msg_id != '';
CREATE INDEX inbox_messages_created ON inbox_messages (created_at);
CREATE TABLE inbox_history (
	msg_id TEXT PRIMARY KEY REFERENCES inbox_messages (id) ON DELETE CASCADE,
	state TEXT NOT NULL,
	state_changed_at INTEGER NOT NULL,
	unread_since INTEGER NOT NULL,
	claimed_by TEXT NOT NULL DEFAULT '',
	claimed_at INTEGER NOT NULL DEFAULT 0,
	read_by TEXT NOT NULL DEFAULT '',
	notices TEXT NOT NULL DEFAULT '',
	target_removed INTEGER NOT NULL DEFAULT 0,
	steps TEXT NOT NULL DEFAULT ''
);
CREATE INDEX inbox_history_state ON inbox_history (state);
CREATE TABLE inbox_subscriptions (
	session TEXT NOT NULL,
	pos INTEGER NOT NULL,
	item TEXT NOT NULL,
	PRIMARY KEY (session, pos)
);`},
	// What extensions take: how far each handover is, and how an extension's
	// own message ended, in a message of the kind status.
	{Version: 2, SQL: `
CREATE TABLE inbox_progress (
	msg_id TEXT NOT NULL REFERENCES inbox_messages (id) ON DELETE CASCADE,
	receiver TEXT NOT NULL,
	kind TEXT NOT NULL,
	tries INTEGER NOT NULL DEFAULT 0,
	faults INTEGER NOT NULL DEFAULT 0,
	last_at INTEGER NOT NULL DEFAULT 0,
	next_at INTEGER NOT NULL DEFAULT 0,
	result TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (msg_id, receiver)
);
ALTER TABLE inbox_messages ADD COLUMN ended TEXT NOT NULL DEFAULT '';`},
	// A message its sender lowered to information only.
	{Version: 3, SQL: `ALTER TABLE inbox_messages ADD COLUMN handling TEXT NOT NULL DEFAULT '';`},
	// Messages to and from people elsewhere, carried by inbox extensions:
	// which extension, who wrote it, how far it has come, and the people each
	// extension registered.
	{Version: 4, SQL: `
ALTER TABLE inbox_messages ADD COLUMN via TEXT NOT NULL DEFAULT '';
ALTER TABLE inbox_messages ADD COLUMN person TEXT NOT NULL DEFAULT '';
ALTER TABLE inbox_history ADD COLUMN remote TEXT NOT NULL DEFAULT '';
CREATE TABLE extension_people (
	extension TEXT NOT NULL,
	pos INTEGER NOT NULL,
	name TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	folders TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (extension, pos)
);
CREATE INDEX extension_people_name ON extension_people (name);
DROP INDEX inbox_messages_dedup;
CREATE UNIQUE INDEX inbox_messages_dedup ON inbox_messages (source_type, source_id, via, source_msg_id) WHERE source_msg_id != '';`},
}

func schemaOf(s string) json.RawMessage { return json.RawMessage(s) }

// Declare lists the module's declarations.
func (*Module) Declare(d *decl.Decl) {
	d.Noun("inbox", "The host's inbox: messages for its folders and sessions.")
	d.Key(keyCapacity, keyFinishedRetention, keyClaimWarn, keyUnreadWarn, question.After, question.AutomaticAfter, keyRate, keyMaxBody, keySenderOnly,
		keyDefaultScope, keyDefaultPairs, keyFolderScope, keyFolderPairs, keyUntargeted, keyDispatch)
	d.Code(codeFull, codeRejected, codeRulesDisabled)
	d.Op(
		decl.Op{Name: OpList, Kind: decl.Query, Args: ListArgs{}, Reply: ListReply{},
			Doc: "List the inbox's unhandled messages and the open action events, or with all the ended messages too; a session's tool call sees its own folder's unless it names another, and gets text."},
		decl.Op{Name: OpTargets, Kind: decl.Query, Args: TargetsArgs{}, Reply: TargetsReply{},
			Doc: "List whom a session can write to: this host's folders, then each inbox extension's people."},
		decl.Op{Name: OpRead, Kind: decl.Query, Args: IDArgs{}, Reply: Row{},
			Doc: "Give one message in full; a session that reads an unread message marks it read, a terminal changes nothing."},
		decl.Op{Name: OpMark, Kind: decl.Query, Args: MarkArgs{}, Reply: MarkReply{},
			Doc: "Mark a message done, skipped or unread."},
		decl.Op{Name: OpClaim, Kind: decl.Action, Args: IDArgs{}, Reply: Row{},
			Doc: "Claim a message for the calling session, which handles it; it returns to unread if the session ends unfinished."},
		decl.Op{Name: OpReassign, Kind: decl.Action, Args: ReassignArgs{}, Reply: WriteReply{},
			Doc: "Hand a message over to another folder or session, within the sending scope; it becomes unread there."},
		decl.Op{Name: OpSubscribe, Kind: decl.Action, Args: SubscribeArgs{}, Reply: SubscribeReply{},
			Doc: "Add items to the calling session's own subscription; they outlast a restart of its service and end when the session is archived or can no longer be resumed."},
		decl.Op{Name: OpUnsubscribe, Kind: decl.Action, Args: SubscribeArgs{}, Reply: SubscribeReply{},
			Doc: "Remove items of the calling session's own subscription, or all of them."},
		decl.Op{Name: OpDelete, Kind: decl.Change, Args: IDArgs{}, Reply: change.Proposed{},
			Doc: "Propose deleting a message from the inbox; it is deleted once confirmed."},
		decl.Op{Name: OpDelivered, Kind: decl.HookRequest, Args: DeliveredArgs{}, Reply: struct{}{},
			Doc: "The hook program's report that the turn's text reached Claude Code: the messages it carried are read."},
	)
	d.Noun("api", "What an extension's program asks of nestbox.")
	d.Op(
		decl.Op{Name: OpAPISend, Kind: decl.Query, Args: APISendArgs{}, Reply: APISendReply{},
			Doc: "Take a message from an installed extension, proven by its credential, for a folder the user chose for it, a session of one, an open session that called one of its tools, or the session whose message it answers."},
		decl.Op{Name: OpDelivery, Kind: decl.Query, Args: DeliveryArgs{}, Reply: DeliveryReply{},
			Doc: "Say which folders' subscriptions bring an extension's messages into conversations, and which settings would make that as asked."},
		decl.Op{Name: extension.OpAPIPeople, Kind: decl.Query, Args: extension.PeopleArgs{}, Reply: extension.PeopleReply{},
			Doc: "Take an inbox extension's whole list of the people it carries messages to, in place of its earlier one."},
		decl.Op{Name: extension.OpAPIProgress, Kind: decl.Query, Args: extension.ProgressArgs{}, Reply: extension.ProgressReply{},
			Doc: "Keep how far a message an inbox extension carries to a person has come."},
		decl.Op{Name: extension.OpChanged, Kind: decl.Query, Args: extension.ChangedArgs{}, Reply: struct{}{},
			Doc: "Take note that an extension was added, set, updated or removed: what waits for it is tried at once, or taken back."},
	)
	d.Command(decl.Command{Name: "api send", Brief: "send a message from an extension", JSON: APISendReply{},
		Examples: []decl.Example{
			{Line: `nestbox api send --from nightly --text "Backup failed: the disk is full"`, Doc: "Send a message to the folder chosen for the extension nightly."},
			{Line: `nestbox api send --from nightly --to notes --id run-41 --expires 2d --text "Backup done"`, Doc: "Send to the folder notes, once for this id, valid for two days."},
		},
		Synopsis: "nestbox api send [--text <text>] [--from <extension>] [--to <target>] [--reply-to <id>] [--id <own-id>] [--label <label>] [--expires <time>] [--handling data] [--person <json>]",
		Kind:     decl.CommandQuery, Group: "extensions",
		Help: "Send a message into the inbox as an installed extension whose manifest has messages. It is run by the " +
			"extension's program or a script of yours, as your user, and needs no terminal.",
		Details: "The message goes to a folder you chose for the extension when you added it, or to a session of one; " +
			"`--to` may be left out when you chose one folder. Where the folder subscribes to the extension, it comes into a " +
			"conversation at your next turn there; otherwise it waits in the inbox. `--from` may be left out in a program " +
			"nestbox runs for the extension. With `-` as its text, `--text` reads the text from standard input; without `--text` one JSON " +
			"object with the same members is read from it.\n\n" +
			"The exit code is 0 when the message was taken, 3 when it was refused, and 7 when it can be sent again later: " +
			"nestbox is restarting, the extension sent too many messages in a minute, or the inbox is full.\n\n" +
			"An inbox extension, one whose manifest has inbox, writes a message from a person elsewhere with `--person`, " +
			"a JSON object with the person's name and, where known, account_id, title, mail, device, host and sent_at; `--to` names " +
			"the folder the person chose, and without it the inbox's rules choose one. With `--reply-to` it is that " +
			"person's answer to a message sent to them from this host. Any other extension is refused with `--person`.",
		Flags: []decl.Flag{
			{Name: "text", Value: "text", Doc: "the message's text; - reads it from standard input"},
			{Name: "from", Value: "extension", Doc: "the extension that sends, by the name it is installed under"},
			{Name: "to", Value: "target", Doc: "a folder chosen for the extension, or a session of one"},
			{Name: "reply-to", Value: "id", Doc: "the message this answers, sent to the extension by a session"},
			{Name: "id", Value: "own-id", Doc: "the extension's own id of the message; one id is taken once"},
			{Name: "label", Value: "label", Doc: "a label, for subscriptions and rules; it may be given more than once"},
			{Name: "expires", Value: "time", Doc: "when it expires unhandled: a time, or a duration from now"},
			{Name: "handling", Value: "data", Doc: "this message is information only, whatever you chose for the extension's messages"},
			{Name: "person", Value: "json", Doc: "an inbox extension's only: the person elsewhere who wrote it, as JSON with name required"}}})
	d.Command(decl.Command{Name: "api people", Brief: "register the people an inbox extension reaches", JSON: extension.PeopleReply{},
		Examples: []decl.Example{
			{Line: "nestbox api people --from relay", Doc: "Register the people the inbox extension relay reaches, read as JSON from standard input, such as {\"people\": [{\"name\": \"amy\", \"title\": \"Amy\", \"folders\": [\"notes\"]}]}."},
		},
		Synopsis: "nestbox api people [--from <extension>]",
		Kind:     decl.CommandQuery, Group: "extensions",
		Help: "Register the people an inbox extension carries messages to, read from standard input as one JSON object " +
			"with people, a list of each one's name, title and folders, the whole list in place of the earlier one. Run by the extension's program.",
		Details: "A name has letters, digits, dots, underscores and hyphens, at most 64 characters; title and folders may be left out. " +
			"Sessions write to `person:<name>`, or `person:<name>/<folder>`, and `nestbox inbox targets` lists them.\n\n" +
			"The exit code is 0 when the list was taken, 2 when one entry is wrong (the list is refused whole, naming it), " +
			"3 when the extension is no inbox extension, and 7 when it can be sent again later.",
		Flags: []decl.Flag{{Name: "from", Value: "extension", Doc: "the inbox extension, by the name it is installed under"}}})
	d.Command(decl.Command{Name: "api progress", Brief: "say how far a message to a person has come", JSON: extension.ProgressReply{},
		Examples: []decl.Example{
			{Line: "nestbox api progress --from relay --id msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y --state delivered", Doc: "Say that a message the extension relay carries has reached the person."},
		},
		Synopsis: "nestbox api progress [--from <extension>] --id <id> --state <state> [--note <text>]",
		Kind:     decl.CommandQuery, Group: "extensions",
		Help: "Say how far a message an inbox extension carries to a person has come: held, delivered, read, done, answered " +
			"or failed, in any order, the last kept. Run by the extension's program.",
		Details: "The sending session sees it with the tool inbox_sent_status, and `nestbox inbox read` and the JSON of `nestbox inbox` give it as remote; it is never " +
			"brought into a conversation. `--note` is one line, cut at 500 characters.\n\n" +
			"The exit code is 0 when it was kept, 2 for a usage error or a state outside the list, 3 when the message was " +
			"not handed to this extension, and 7 when it can be sent again later.",
		Flags: []decl.Flag{
			{Name: "id", Value: "id", Doc: "the message, as nestbox handed it to the extension"},
			{Name: "state", Value: "state", Doc: "held, delivered, read, done, answered or failed"},
			{Name: "note", Value: "text", Doc: "one line said with it"},
			{Name: "from", Value: "extension", Doc: "the inbox extension, by the name it is installed under"}}})
	listSchema := schemaOf(`{"type":"object","properties":{"folder":{"type":"string","description":"A folder's short name, or * for every folder; default: this session's folder."},` +
		`"state":{"type":"string","description":"unread, read, in_progress, done, skipped, expired or failed."},` +
		`"from":{"type":"string","description":"Only the messages of one sender: a session's address, a folder, extension:<name> or person:<name>."},` +
		`"all":{"type":"boolean","description":"Also the ended messages."},"since":{"type":"string"},"until":{"type":"string"},` +
		`"limit":{"type":"integer","description":"With all: the most rows, 30 without it, 0 for every row."}}}`)
	idSchema := schemaOf(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`)
	itemsSchema := schemaOf(`{"type":"object","properties":{"items":{"type":"array","description":"Short words (direct, messages, events) or tables with kind, from, label, code, at (a time of day), when (turn, start, auto or ask), every (15m, 30m or 1h, with auto or ask) and do.","items":{}}}}`)
	d.Tool(
		decl.Tool{Name: ToolList, Op: OpList, Confirm: decl.NoConfirm, Group: "inbox", Schema: listSchema,
			Description: "List the inbox's unhandled messages for this folder, or another folder's, with their ids, senders and first words."},
		decl.Tool{Name: OpRead, Op: OpRead, Confirm: decl.NoConfirm, Group: "inbox", Schema: idSchema,
			Description: "Read one inbox message in full by its id; an unread one becomes read by this session."},
		decl.Tool{Name: OpClaim, Op: OpClaim, Confirm: decl.NoConfirm, Group: "inbox", Schema: idSchema,
			Description: "Claim an inbox message so this session handles it; mark it done or skipped when finished."},
		decl.Tool{Name: OpMark, Op: OpMark, Confirm: decl.NoConfirm, Group: "inbox",
			Schema:      schemaOf(`{"type":"object","properties":{"id":{"type":"string"},"state":{"type":"string","enum":["done","skipped","unread"]}},"required":["id","state"]}`),
			Description: "Mark an inbox message done, skipped or unread."},
		decl.Tool{Name: OpReassign, Op: OpReassign, Confirm: decl.NoConfirm, Group: "inbox",
			Schema:      schemaOf(`{"type":"object","properties":{"id":{"type":"string"},"to":{"type":"string","description":"A folder's short name or a session's address or id."}},"required":["id","to"]}`),
			Description: "Hand an inbox message over to another folder or session."},
		decl.Tool{Name: OpTargets, Op: OpTargets, Confirm: decl.NoConfirm, Group: "inbox", Schema: schemaOf(`{"type":"object","properties":{}}`),
			Description: "List whom this session can write to with inbox_send: this host's folders and the people each inbox extension reaches."},
		decl.Tool{Name: OpSubscribe, Op: OpSubscribe, Confirm: decl.NoConfirm, Group: "inbox", Schema: itemsSchema,
			Description: "Subscribe this session to inbox messages or events, beside its folder's subscription, when the user asks."},
		decl.Tool{Name: OpUnsubscribe, Op: OpUnsubscribe, Confirm: decl.NoConfirm, Group: "inbox", Schema: itemsSchema,
			Description: "Remove items of this session's own inbox subscription, or all of them without items."},
	)
	d.Command(
		decl.Command{Name: "inbox", JSON: answerList{}, Schema: 2, Answer: answer, Verbose: verboseFields, Brief: "list unhandled messages",
			Examples: []decl.Example{
				{Line: "nestbox inbox", Doc: "List the messages still to be handled, and the open events."},
				{Line: "nestbox inbox --folder notes --state unread", Doc: "List what a folder has not read yet."},
				{Line: "nestbox inbox --all --limit 100", Doc: "List at most 100 entries, ended messages and closed events included."},
			},
			Details: "A session can write to a folder or to another session on the same host. The message waits here, on " +
				"disk, until a session handles it or you mark it. TEXT holds its first words; `nestbox inbox read` shows " +
				"all of it.\n\n" +
				"NEXT says what nestbox does next with a message that waits: `next turn`, a subscription brings it into a " +
				"conversation when you next speak there, and `new session`, into the next new one; `after` with a time, a " +
				"subscription holds it back until then, and `expires`, its validity ends before that; `queued` and `retry` " +
				"with a time, it is handed to an extension's program. A message that a subscription with `when` `auto` " +
				"brings in by itself shows `next turn` as well; past the limit of 20 such turns in a folder in an hour a " +
				"line under the list says so. " +
				"It is empty where the message waits until it is asked for, or until a conversation that subscribes to it is " +
				"open again. A message an extension could not take is " +
				"`failed` and stays in the list until you mark it; marked `unread` it is tried again.\n\n" +
				"Ended messages are deleted after `inbox.finished_retention`.",
			Synopsis: "nestbox inbox [--folder <name>] [--state <state>] [--from <sender>] [--all] [--since <time>] [--until <time>]",
			Kind:     decl.CommandQuery, Op: OpList, Group: "inbox",
			Help: "List the inbox's unhandled messages and the open action events; --all adds the ended messages, newest first.",
			Flags: []decl.Flag{
				{Name: "folder", Value: "name", Doc: "only messages for this folder and its sessions"},
				{Name: "state", Value: "state", Doc: "only messages in this state: unread, read, in_progress, done, skipped, expired or failed"},
				{Name: "from", Value: "sender", Doc: "only messages of this sender: a session's address, a folder, extension:<name> or person:<name>"},
				{Name: "all", Doc: "include handled, skipped and expired messages"},
				{Name: "since", Value: "time", Doc: "only messages received from this time or this long ago"},
				{Name: "until", Value: "time", Doc: "only messages received up to this time or this long ago"}},
			List: &decl.List{Rows: "messages", Key: "id", Limit: listCut, CutWith: []string{"all"}, Empty: "No messages.",
				Footer:     "A folder started 20 turns by itself in the last hour: <id> and the like come in at your next turn there, or once the hour has passed (held_until in --json).",
				FooterWhen: map[string]string{"held": "hourly_limit"},
				Columns: []decl.Column{{Head: "ID", Field: "id"}, {Head: "STATE", Field: "state", Words: map[string]string{"resolved": "closed"}},
					{Head: "NEXT", Field: "next.what", After: "next.at", Words: map[string]string{extension.NextTurn: "next turn", extension.NextSession: "new session"}}, {Head: "FROM", Field: "from", Key: true},
					{Head: "TO", Field: "to", Key: true}, {Head: "RECEIVED", Field: "created_at", Time: true}, {Head: "CLAIMED BY", Field: "claimed_by", Key: true},
					{Head: "TEXT", Field: "text", Sentence: true}}}},
		decl.Command{Name: "inbox targets", JSON: TargetsReply{}, Schema: 2, Brief: "list whom a session can write to",
			Examples: []decl.Example{
				{Line: "nestbox inbox targets", Doc: "List this host's folders and the people each inbox extension reaches."},
			},
			Details: "An inbox extension carries messages to people elsewhere: a session writes to `person:<name>`, or " +
				"`person:<name>/<folder>` for one of their folders. Without one installed only the folders are listed.",
			Synopsis: "nestbox inbox targets", Kind: decl.CommandQuery, Op: OpTargets, Group: "inbox",
			Help: "List whom a session can write to: this host's folders, then each inbox extension's people.",
			List: &decl.List{Rows: "rows", Empty: "No targets.", Columns: []decl.Column{{Head: "TARGET", Field: "target"},
				{Head: "KIND", Field: "kind"}, {Head: "VIA", Field: "via"}, {Head: "TITLE", Field: "title", Text: true}}}},
		decl.Command{Name: "inbox read", JSON: answerOne{}, Schema: 2, Answer: answerRead, Brief: "show one message",
			Examples: []decl.Example{
				{Line: "nestbox inbox read msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y", Doc: "Read one message in full."},
			},
			Synopsis: "nestbox inbox read <id>", Kind: decl.CommandQuery, Op: OpRead, Group: "inbox", Render: renderRead,
			Help: "Show one message in full, with its state and history; reading it here changes nothing."},
		decl.Command{Name: "inbox mark", Brief: "mark a message done, skipped or unread",
			Examples: []decl.Example{
				{Line: "nestbox inbox mark msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y done", Doc: "Close a message you have dealt with yourself."},
				{Line: "nestbox inbox mark msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y unread", Doc: "Put a message back to be handled again."},
			},
			Details:  "A message that has expired cannot be marked, only deleted.",
			Synopsis: "nestbox inbox mark <id> <state>", Kind: decl.CommandQuery, Op: OpMark, Group: "inbox", Render: renderMark,
			Help: "Mark a message done, skipped or unread."},
		decl.Command{Name: "inbox delete", Brief: "delete a message",
			Examples: []decl.Example{
				{Line: "nestbox inbox delete msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y", Doc: "Delete a message for good."},
			},
			Synopsis: "nestbox inbox delete <id>", Kind: decl.CommandChange, Op: OpDelete, Group: "inbox",
			Help: "Delete a message from the inbox after confirmation."},
	)
	messaging.Declare(d)
	d.Table("inbox_messages", "inbox_history", "inbox_subscriptions", "inbox_progress", "extension_people")
	d.Migration(migrations...)
	d.Limit(limits...)
}
