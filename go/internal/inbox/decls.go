package inbox

import (
	"encoding/json"
	"fmt"
	"time"

	"nestbox/internal/core/change"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/inbox/convert"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/lists"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/notice"
	"nestbox/internal/inbox/rules"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/settings"
)

// Name is the module's name; its tables are prefixed with it.
const Name = "inbox"

// Fixed values.
const (
	// listCut is how many rows `nestbox inbox --all` and inbox_list with all
	// show unless a limit says otherwise.
	listCut = 30
	// rateWindow is the span messaging.rate_per_minute counts over.
	rateWindow = time.Minute
	// firstWordsMax is the length of a message's first words in the
	// statement of a deletion.
	firstWordsMax = 60
	// TextChars is how much of a message's body a row of the inbox list
	// carries; inbox read gives it whole.
	//
	//nestbox:fixed inbox_text_chars
	TextChars = 200
	// schema is the message format's version.
	schema = 1
)

// The states of a message.
const (
	StateUnread  = form.StateUnread
	StateRead    = form.StateRead
	StateExpired = form.StateExpired
	StateFailed  = form.StateFailed
)

// ended are the states of a message that has ended.
var ended = []string{StateRead, StateExpired, StateFailed}

// The kinds of a message.
const (
	KindMessage = "message"
	KindReply   = "reply"
	// KindState tells an extension what became of a message that it sent or
	// brought in.
	KindState = "state"
)

// The types of a source and of a target.
const (
	SourceSession = "session"
	// SourceFolder is a session opened by hand in a listed folder: it has no
	// address, so the folder is the sender and an answer goes there.
	SourceFolder  = "folder"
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

// The answers on delivery: the message comes into a session, or is told of there; or it
// waits in the inbox.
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
		settings.Doc("Read, expired and failed messages are deleted after this."),
		settings.Example("7d", "Delete ended messages after a week."))
	keyUnreadWarn = settings.Duration("inbox.unread_warn_after", "24h", decl.Host, settings.Confirm(decl.AtOnce),
		settings.Doc("A message that has waited this long for its session counts as unclaimed, in the list and in status."),
		settings.Details("It still comes in as its delivery item says. A message that no session is certain for counts at once. "+
			"`nestbox status` shows the count, without sender or content."),
		settings.Example("3d", "Count such a message only after three days."))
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
		settings.Doc("On: what comes into the entry by itself is given as senders and counts; content only when asked."),
		settings.Details("The entry can change the setup, so this keeps the text of other sessions out of it until it is "+
			"asked for."),
		settings.Example("true", "Show the entry who wrote, not what."))
	keyDefaultScope = settings.String("defaults.messaging.scope", scopeHost, decl.Host,
		settings.Confirm(decl.Confirmed), settings.OneOf(scopeHost, scopeFolder),
		settings.Doc("The host default of folder.messaging.scope and entry.messaging.scope."),
		settings.Details("It counts for every folder, and for the entry, without a value of its own. `folder.messaging.scope` "+
			"says what each value allows."),
		settings.Example("folder", "Let sessions write only to their own folder and the entry."))
	keyDefaultPairs = settings.Items("defaults.messaging.scope_pairs", []any{}, decl.Host,
		settings.Confirm(decl.Confirmed), settings.Valid(checkPairs), settings.DefaultText("[]"),
		settings.Doc("The host default of folder.messaging.scope_pairs and entry.messaging.scope_pairs."),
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
	keyEntryScope = settings.Inherit("entry.messaging.scope", decl.Entry, keyDefaultScope,
		settings.Doc("Where the entry's sessions may send: host, anywhere on this host; folder, only to "+
			"the entry itself and its scope pairs."),
		settings.Details("What folders may send to the entry does not depend on it."),
		settings.Example("folder", "Let the entry's sessions write only to the folders you name in the pairs."))
	keyEntryPairs = settings.Inherit("entry.messaging.scope_pairs", decl.Entry, keyDefaultPairs,
		settings.Doc("The folders that an entry restricted to itself may also send to, as {from, to} pairs."),
		settings.Details("Each item is a table with `to`, the folder that the entry may also write to. The pairs count only where "+
			"`entry.messaging.scope` is `folder`."),
		settings.Example(`'[{to = "docs"}]'`, "Let a restricted entry also write to docs."))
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

// Keys are the keys of the sending scope and of the rules for a message without a target.
func Keys() []decl.Key {
	return []decl.Key{keyDefaultScope, keyDefaultPairs, keyFolderScope, keyFolderPairs, keyEntryScope, keyEntryPairs, keyUntargeted, keyDispatch}
}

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
	OpList        = "inbox_list"
	OpRead        = "inbox_read"
	OpMark        = "inbox_mark"
	OpClaim       = "inbox_claim"
	OpReassign    = "inbox_reassign"
	OpSubscribe   = "inbox_subscribe"
	OpUnsubscribe = "inbox_unsubscribe"
	OpTargets     = extapi.OpTargets
	// OpDelivered is the hook program's report that the turn's text it was
	// given reached Claude Code.
	OpDelivered = "hook_delivered"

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
	From string `json:"from,omitempty"`
	All  bool   `json:"all,omitempty"`
	// Unclaimed keeps those that nobody has.
	Unclaimed bool   `json:"unclaimed,omitempty"`
	Since     string `json:"since,omitempty"`
	Until     string `json:"until,omitempty"`
	Limit     *int   `json:"limit,omitempty"`
}

// deleteContent is the content of the change that deletes a message.
type deleteContent struct {
	ID string `json:"id" doc:"the message, as nestbox inbox lists it"`
}

// changeKinds are the changes of the inbox.
var changeKinds = []decl.ChangeKind{
	{Name: KindDelete, Content: deleteContent{}, Session: true, Doc: "Deletes a message from the inbox.", Instead: "the message is gone"},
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

// SubscribeArgs are the items a session asks for, as folder.deliver takes them.
type SubscribeArgs struct {
	Items []any `json:"items,omitempty"`
}

// DeliveredArgs are the hook's report: the event whose text was delivered.
type DeliveredArgs struct {
	Event string `json:"event"`
	ID    string `json:"id,omitempty"`
}

// MarkReply is a message's state after a mark.
type MarkReply struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

// WriteReply answers a write or a hand-over: the message's id and whether it comes into
// a session.
type WriteReply struct {
	ID       string `json:"id"`
	Delivery string `json:"delivery"`
	// Next is what nestbox does next with it; nil when nothing is planned as things stand.
	Next *extension.Next `json:"next"`
	// ReplyNext is the step of an answer to a message that a session sent; nil where it
	// would wait until somebody takes it.
	ReplyNext *extension.Next `json:"reply_next,omitempty"`
	// NotSupported says the target is on another host: the message is
	// kept, and carrying it is not supported yet.
	NotSupported bool `json:"not_supported,omitempty"`
	Duplicate    bool `json:"duplicate,omitempty"`
}

var limits = []decl.Limit{
	{Name: "inbox_prompts_that_look_like_the_users",
		Text: "A prompt scheduled inside a session, the first prompt of a session that another session opened, or a line a local program writes to one looks like the user's: messages that wait for the user's next turn come in with it."},
	{Name: "messaging_label_is_a_hint",
		Text: "Whether a message is a request or data is a hint to the model; a session may still act on a message labelled data."},
	{Name: "inbox_no_delivery_without_hook",
		Text: "Where the hook cannot bring text into a session, or in a session not opened by a nestbox service, the inbox brings nothing in; messages stay unread and are found by query."},
}

func schemaOf(s string) json.RawMessage { return json.RawMessage(s) }

// Declare lists the module's declarations.
func (*Module) Declare(d *decl.Decl) {
	d.Noun("inbox", "The host's inbox: messages for its folders and sessions.")
	d.Key(keyCapacity, keyFinishedRetention, keyUnreadWarn, keyRate, keyMaxBody, keySenderOnly)
	d.Key(Keys()...)
	d.Key(lists.Keys()...)
	notice.Declare(d)
	d.Code(codeFull, codeRejected, codeRulesDisabled)
	d.ChangeKind(changeKinds...)
	d.Op(
		decl.Op{Name: OpList, Kind: decl.Query, Args: ListArgs{}, Reply: ListReply{},
			Doc: "List the inbox's unread and failed messages, or with all the ended messages too; a session's tool call sees its own folder's and those of no folder unless it names another, and gets text."},
		decl.Op{Name: OpRead, Kind: decl.Query, Args: IDArgs{}, Reply: Row{},
			Doc: "Give one message in full; the session it belongs to has it from then on, any other is noted as having looked, a terminal changes nothing."},
		decl.Op{Name: OpMark, Kind: decl.Action, AnyCommand: true, Args: MarkArgs{}, Reply: MarkReply{},
			Doc: "Mark a message read or unread."},
		decl.Op{Name: OpClaim, Kind: decl.Action, Args: IDArgs{}, Reply: Row{},
			Doc: "Take a message into the calling session, which has it from then on, whichever session it was for; it is unread again if the session is archived before that turn ended."},
		decl.Op{Name: OpReassign, Kind: decl.Action, Args: ReassignArgs{}, Reply: WriteReply{},
			Doc: "Hand a message over to another folder or session, within the sending scope; it becomes unread there."},
		decl.Op{Name: OpSubscribe, Kind: decl.Action, Args: SubscribeArgs{}, Reply: struct{}{},
			Doc: "Refused: which messages come into a session is set in the settings."},
		decl.Op{Name: OpUnsubscribe, Kind: decl.Action, Args: SubscribeArgs{}, Reply: struct{}{},
			Doc: "Refused: which messages come into a session is set in the settings."},
		decl.Op{Name: OpDelivered, Kind: decl.HookRequest, Args: DeliveredArgs{}, Reply: struct{}{},
			Doc: "The hook program's report that the text it was given reached Claude Code: the messages it carried are read, or what a notice told of was told."},
	)
	listSchema := schemaOf(`{"type":"object","properties":{"folder":{"type":"string","description":"A folder's short name, or * for every folder; default: this session's folder."},` +
		`"state":{"type":"string","description":"unread, unclaimed, read, answered, expired or failed, as the list shows it."},` +
		`"unclaimed":{"type":"boolean","description":"Only the messages that nobody has: no session is certain for them, or theirs did not get them."},` +
		`"from":{"type":"string","description":"Only the messages of one sender: a session's address, a folder, extension:<name>, or the address that a list shows."},` +
		`"all":{"type":"boolean","description":"Also the ended messages."},"since":{"type":"string"},"until":{"type":"string"},` +
		`"limit":{"type":"integer","minimum":1,"maximum":500,"description":"The most messages to list; without it all lists 30, and the unread ones are all listed."}}}`)
	idSchema := schemaOf(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`)
	itemsSchema := schemaOf(`{"type":"object","properties":{"items":{"type":"array","description":"Items as the setting folder.deliver takes them.","items":{}}}}`)
	d.Tool(
		decl.Tool{Name: ToolList, Op: OpList, Command: "inbox", Confirm: decl.NoConfirm, Group: "inbox", Schema: listSchema, After: form.OfferOf,
			Description: "List the inbox's unread and failed messages for this folder and for none, or another folder's, with their ids, senders and first words."},
		decl.Tool{Name: OpRead, Op: OpRead, Command: "inbox read", Confirm: decl.NoConfirm, Group: "inbox", Schema: idSchema, After: form.OfferOf,
			Description: "Read one inbox message in full by its id; one that belongs to this session becomes read, any other is only looked at."},
		decl.Tool{Name: OpClaim, Op: OpClaim, ServiceOnly: true, Render: form.RenderRead, Alone: "a session takes a message, a terminal does not", Confirm: decl.NoConfirm, Group: "inbox", Schema: idSchema,
			Description: "Take an inbox message to handle it in this session, and get it whole; the session it was for no longer gets it."},
		decl.Tool{Name: OpMark, Op: OpMark, Command: "inbox mark", Confirm: decl.NoConfirm, Group: "inbox",
			Schema:      schemaOf(`{"type":"object","properties":{"id":{"type":"string"},"state":{"type":"string","enum":["read","unread"]}},"required":["id","state"]}`),
			Description: "Mark an inbox message read, or unread to have it wait again."},
		decl.Tool{Name: OpReassign, Op: OpReassign, Alone: "messages are handed over by the session that has them", Confirm: decl.NoConfirm, Group: "inbox",
			Schema:      schemaOf(`{"type":"object","properties":{"id":{"type":"string"},"to":{"type":"string","description":"A folder's short name or a session's address or id."}},"required":["id","to"]}`),
			Description: "Hand an inbox message over to another folder or session."},
		decl.Tool{Name: OpSubscribe, Op: OpSubscribe, ServiceOnly: true, Alone: "a session asks for its own messages", Confirm: decl.NoConfirm, Group: "inbox", Schema: itemsSchema,
			Description: "Not available: which messages come into a session is set in the settings, the list folder.deliver, in the entry or by the user."},
		decl.Tool{Name: OpUnsubscribe, Op: OpUnsubscribe, ServiceOnly: true, Alone: "a session asks for its own messages", Confirm: decl.NoConfirm, Group: "inbox", Schema: itemsSchema,
			Description: "Not available: which messages come into a session is set in the settings, the list folder.deliver, in the entry or by the user."},
	)
	d.Command(
		decl.Command{Name: "inbox", JSON: form.AnswerList{}, Schema: 3, Answer: form.Answer, Verbose: form.VerboseFields, Brief: "list waiting messages",
			Examples: []decl.Example{
				{Line: "nestbox inbox", Doc: "List the messages that wait or failed."},
				{Line: "nestbox inbox --folder notes --unclaimed", Doc: "List a folder's messages that nobody has."},
				{Line: "nestbox inbox --all --limit 100", Doc: "List at most 100 messages, ended ones included."},
			},
			Details: "A session can write to a folder or to another session on the same host. The message waits here, on " +
				"disk, until a session is given it or you mark it. STATE is `unread`, `read` once a session was given it, and " +
				"`answered` once it was answered; `unclaimed` is an unread one that no session gets by itself, for one of these reasons: no " +
				"session is certain for it, its session is archived, you put it off at the question, its turn ended early, its session did not " +
				"say that it got it, or no new session could be opened; or one that has waited for longer than `inbox.unread_warn_after`. SESSION is the one that has it or that it is " +
				"for. TEXT holds its first words; `nestbox inbox read` shows " +
				"all of it.\n\n" +
				"NEXT says what nestbox does next with a message that waits, by the delivery list of its folder (`folder.deliver`): " +
				"`next turn`, it comes in when you next speak in its session; `now`, as soon as its session can take it; `at` with a time, then; " +
				"`ask`, you are asked about it once its session is idle; `expires`, its validity ends before that; `queued` and `retry` with a " +
				"time, it is handed to an extension's program. For a message that nobody has it says why instead: `needs session`, `session gone`, " +
				"`put off`, `broken off`, `maybe received` or `open failed`. A line below the list says what to do for each such word, and for " +
				"`your answer`, `when open`, `other account`, `needs restart` and `manual`. A message an extension could not take is " +
				"`failed` and stays in the list until you mark it; marked `unread` it is tried again.\n\n" +
				"Read, expired and failed messages are deleted after `inbox.finished_retention`.",
			Synopsis: "nestbox inbox [--folder <name>] [--state <state>] [--unclaimed] [--from <sender>] [--all] [--since <time>] [--until <time>]",
			Kind:     decl.CommandQuery, Op: OpList, Group: "inbox",
			Help: "List the inbox's unread and failed messages; --all adds the ended ones, newest first.",
			Flags: []decl.Flag{
				{Name: "folder", Value: "name", Doc: "only messages for this folder and its sessions"},
				{Name: "state", Value: "state", Doc: "only messages in this state, as the list shows it: unread, unclaimed, read, answered, expired or failed"},
				{Name: "unclaimed", Doc: "only messages that nobody has"},
				{Name: "from", Value: "sender", Doc: "only messages of this sender: a session's address, a folder, extension:<name> or person:<name>"},
				{Name: "all", Doc: "include read and expired messages"},
				{Name: "since", Value: "time", Doc: "only messages received from this time or this long ago"},
				{Name: "until", Value: "time", Doc: "only messages received up to this time or this long ago"}},
			List: &decl.List{Rows: "messages", Key: "id", Limit: listCut, CutWith: []string{"all"}, Empty: "No messages.",
				Columns: []decl.Column{{Head: "ID", Field: "id"}, {Head: "STATE", Field: "state"},
					{Head: "NEXT", Field: "next.action", After: "next.at", Else: "unclaimed.reason", Words: form.NextWords()}, {Head: "FROM", Field: "from", Key: true},
					{Head: "TO", Field: "to", Key: true}, {Head: "RECEIVED", Field: "created_at", Time: true}, {Head: "SESSION", Field: "session", Key: true},
					{Head: "TEXT", Field: "excerpt", Sentence: true}},
				Below: form.Below}},
		decl.Command{Name: "inbox read", JSON: form.AnswerOne{}, Schema: 3, TextOfReply: true, Answer: form.AnswerRead, Verbose: form.VerboseRead, Brief: "show one message",
			Examples: []decl.Example{
				{Line: "nestbox inbox read msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y", Doc: "Read one message in full."},
			},
			Synopsis: "nestbox inbox read <id>", Kind: decl.CommandQuery, Op: OpRead, Group: "inbox", Render: form.RenderRead,
			Help: "Show one message in full, with its state and history; reading it here changes nothing."},
		decl.Command{Name: "inbox mark", JSON: markForm{}, Schema: 2, Answer: answerMark, TextOfReply: true, Brief: "mark a message read or unread",
			Examples: []decl.Example{
				{Line: "nestbox inbox mark msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y read", Doc: "Close a message you have dealt with yourself."},
				{Line: "nestbox inbox mark msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y unread", Doc: "Have a message wait again, as if it had just arrived."},
			},
			Details:  "A message that has expired cannot be marked, only deleted.",
			Synopsis: "nestbox inbox mark <id> <state>", Kind: decl.CommandAction, Op: OpMark, Group: "inbox", Render: renderMark,
			Help: "Mark a message read or unread."},
		decl.Command{Name: "inbox delete", JSON: change.Changed{}, Schema: 2, Answer: change.AnswerChanged, TextOfReply: true, Brief: "delete a message",
			Examples: []decl.Example{
				{Line: "nestbox inbox delete msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y", Doc: "Delete a message for good."},
			},
			Synopsis: "nestbox inbox delete <id>", Kind: decl.CommandChange, Op: KindDelete, Group: "inbox",
			Help: "Delete a message from the inbox after confirmation."},
	)
	messaging.Declare(d)
	extapi.Declare(d)
	tables.Declare(d)
	d.Converter(convert.Messages(keyFinishedRetention))
	d.Limit(limits...)
	d.DeliveryWay(items.Ways...)
}
