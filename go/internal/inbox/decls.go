package inbox

import (
	"encoding/json"
	"strings"
	"time"

	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/extform"
	"nestbox/internal/inbox/convert"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/inbox/form"
	"nestbox/internal/inbox/items"
	"nestbox/internal/inbox/lists"
	"nestbox/internal/inbox/messaging"
	"nestbox/internal/inbox/notice"
	"nestbox/internal/inbox/parties"
	"nestbox/internal/inbox/tables"
	"nestbox/internal/settings"
)

// Name is the module's name; its tables are prefixed with it.
const Name = "inbox"

// Fixed values.
const (
	// rateWindow is the span messaging.rate_per_minute counts over.
	rateWindow = time.Minute
	// firstWordsMax is the length of a message's first words in the
	// statement of a deletion.
	firstWordsMax = 60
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
	SourceSession   = parties.SourceSession
	SourceFolder    = parties.SourceFolder
	SourceNestbox   = parties.SourceNestbox
	SourceExtension = parties.SourceExtension
	SourcePerson    = parties.SourcePerson
	SourceExternal  = parties.SourceExternal
	TargetSession   = parties.TargetSession
	TargetFolder    = parties.TargetFolder
	TargetHost      = parties.TargetHost
	TargetNone      = parties.TargetNone
	TargetExtension = parties.TargetExtension
	TargetPerson    = parties.TargetPerson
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
	ReasonExtensionRemoved = messaging.ExtensionRemoved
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
	keyNewSessions = settings.IntOrOff("inbox.new_sessions", settings.On(3), decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(1),
		settings.Doc("How many new sessions opened for messages work on them at a time, on the whole host; off: no bound."),
		settings.Details("A delivery item with a `session` such as `notes/new` has Nestbox open one. Further messages wait "+
			"until one of these sessions has ended its turn."),
		settings.Example("1", "Have messages handled one after the other."))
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
)

// Event codes of the inbox.
var (
	codeFull = events.Define("inbox_full", events.Action, events.Brief("inbox full"),
		events.Says("", "The inbox is full ({capacity} messages) and refuses new ones from sessions.",
			"Mark some read or delete them ('nestbox inbox' lists them), or raise inbox.capacity."),
		events.Doc("The inbox holds inbox.capacity messages and refuses new ones from sessions, so sessions cannot send until room is made; it closes once the inbox holds fewer."))
	codeRejected = events.Define("message_rejected", events.Record, events.Brief("message refused"),
		events.Says("", "Message from {sender:address} to {target:address} refused ({reason}).", ""),
		events.Says("more", "{more} more messages from {sender:address} were refused within that minute; they were only counted.", ""),
		events.Says("one_more", "One more message from {sender:address} was refused within that minute; it was only counted.", ""),
		events.Doc("A message was refused at the inbox: out of scope, over the rate or size cap, the inbox full, or an unknown target. Of one sender the first 20 in a minute are recorded one by one, with their text kept for `nestbox blocked`; one more event at its end says how many followed."))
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
	Next *extform.Next `json:"next"`
	// ReplyNext is the step of an answer to a message that a session sent; nil where it
	// would wait until somebody takes it.
	ReplyNext *extform.Next `json:"reply_next,omitempty"`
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
		Text: "Where the hook cannot bring text into a session, or in a session opened by hand, the inbox brings nothing in; messages stay unread and are found by query."},
}

func schemaOf(s string) json.RawMessage { return json.RawMessage(s) }

// waysSchema offers the declared ways, each with what it does.
func waysSchema() string {
	var offered struct {
		Enum        []string `json:"enum"`
		Description string   `json:"description"`
	}
	for _, w := range items.Ways {
		offered.Enum = append(offered.Enum, w.Name)
		offered.Description += "; " + w.Name + ": " + w.Asked
	}
	offered.Description = strings.TrimPrefix(offered.Description, "; ") + "."
	b, _ := json.Marshal(offered) // two texts
	return string(b)
}

// Declare lists the module's declarations.
func (*Module) Declare(d *decl.Decl) {
	d.Noun("inbox", "The host's inbox: messages for its folders and sessions.")
	d.Key(keyCapacity, keyFinishedRetention, keyUnreadWarn, keyNewSessions, keyRate, keyMaxBody, keySenderOnly)
	d.Key(parties.Keys()...)
	d.Key(lists.Keys()...)
	notice.Declare(d)
	d.Code(codeFull, codeRejected, codeRulesDisabled)
	d.ChangeKind(changeKinds...)
	d.Op(
		decl.Op{Name: OpList, Kind: decl.Query, Args: ListArgs{}, Reply: ListReply{},
			Doc: "List the inbox's unread and failed messages, or with all the ended messages too; a session's tool call sees its own folder's and those of no folder unless it names another, and gets text."},
		decl.Op{Name: OpRead, Kind: decl.Query, Args: IDArgs{}, Reply: Row{},
			Doc: "Give one message in full; the session it belongs to has it from then on, any other is noted as having looked, a terminal changes nothing."},
		decl.Op{Name: lists.OpPage, Kind: decl.Query, Args: decl.ListAsk{}, Reply: decl.ListShown{},
			Doc: "Show a delivery list as the settings menu holds it, in words, with one change made of it; nothing is stored."},
		decl.Op{Name: OpMark, Kind: decl.Action, AnyCommand: true, Args: MarkArgs{}, Reply: MarkReply{},
			Doc: "Mark a message read or unread."},
		decl.Op{Name: OpClaim, Kind: decl.Action, Args: IDArgs{}, Reply: Row{},
			Doc: "Take a message into the calling session, which has it from then on, whichever session it was for; it is unread again if the session is archived before that turn ended."},
		decl.Op{Name: OpReassign, Kind: decl.Action, Args: ReassignArgs{}, Reply: WriteReply{},
			Doc: "Hand a message over to another folder or session, within the sending scope, or to an extension that takes it or a target of one; it becomes unread there."},
		decl.Op{Name: OpSubscribe, Kind: decl.Action, Args: SubscribeArgs{}, Reply: SubscribeReply{},
			Doc: "Ask for a change of the delivery lists that has messages come into the calling session; it waits for the user's yes."},
		decl.Op{Name: OpUnsubscribe, Kind: decl.Action, Args: SubscribeArgs{}, Reply: SubscribeReply{},
			Doc: "Ask for a change of the delivery lists that takes out the items which name the calling session, all or some; it waits for the user's yes."},
	)
	listSchema := schemaOf(`{"type":"object","properties":{"folder":{"type":"string","description":"A folder's short name, or * for every folder; default: this session's folder."},` +
		`"state":{"type":"string","description":"unread, unclaimed, read, answered, expired or failed, as the list shows it."},` +
		`"unclaimed":{"type":"boolean","description":"Only the messages that nobody has: no session is certain for them, or theirs did not get them."},` +
		`"from":{"type":"string","description":"Only the messages of one sender: a session's address, a folder, extension:<name>, or the address that a list shows."},` +
		`"all":{"type":"boolean","description":"Also the ended messages."},"since":{"type":"string"},"until":{"type":"string"},` +
		`"limit":{"type":"integer","minimum":1,"maximum":500,"description":"The most messages to list; without it all lists ` + coredecl.RowsText + `, and the unread ones are all listed."}}}`)
	idSchema := schemaOf(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`)
	const matches = `"from":{"description":"Whose messages: a folder, a session such as docs/2, extension:<name>, a target's address as inbox_targets gives it, or a list of these; left out: anyone's.","type":["string","array"],"items":{"type":"string"}},` +
		`"to":{"description":"me, or group:<name>, where an extension names groups.","type":["string","array"],"items":{"type":"string"}},` +
		`"kind":{"enum":["message","reply"],"description":"Left out: both."},"label":{"type":["string","array"],"items":{"type":"string"}}`
	putSchema := schemaOf(`{"type":"object","properties":{"items":{"type":"array","minItems":1,"description":"Each says which messages, and how they come into this session.","items":{"type":"object","properties":{` + matches +
		`,"way":` + waysSchema() + `,` +
		`"content":{"enum":["full","one_line"],"description":"one_line: only how many there are and from whom."},` +
		`"timing":{"type":"object","description":"With scheduled: {\"at\": \"18:00\"}, with days where wanted, or {\"every\": \"30m\"}."}},"required":["way"]}}},"required":["items"]}`)
	outSchema := schemaOf(`{"type":"object","properties":{"items":{"type":"array","description":"Which messages, such as [{\"from\": \"docs\"}]; left out: every item that names this session.","items":{"type":"object","properties":{` + matches + `}}}}}`)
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
			Schema:      schemaOf(`{"type":"object","properties":{"id":{"type":"string"},"to":{"type":"string","description":"A folder's short name, a session's address or id, extension:<name>, or a target's address as inbox_targets gives it."}},"required":["id","to"]}`),
			Description: "Hand an inbox message over to another folder or session, or to an extension that takes messages."},
		decl.Tool{Name: OpSubscribe, Op: OpSubscribe, ServiceOnly: true, Alone: "a session asks for its own messages", Confirm: decl.Propose, Render: renderSubscribe, Group: "inbox", Schema: putSchema,
			Description: "Have messages come into this session from now on, those that wait too, when the user asks for that: it changes nothing until the user says yes to changes_confirm."},
		decl.Tool{Name: OpUnsubscribe, Op: OpUnsubscribe, ServiceOnly: true, Alone: "a session asks for its own messages", Confirm: decl.Propose, Render: renderSubscribe, Group: "inbox", Schema: outSchema,
			Description: "Have messages no longer come into this session by themselves, all of them or those named: it changes nothing until the user says yes to changes_confirm."},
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
				"session is certain for it, its session is archived or has ended, you put it off at the question, its turn ended early, its session did not " +
				"say that it got it, or no new session could be opened; or one that has waited for longer than `inbox.unread_warn_after`. SESSION is the one that has it or that it is " +
				"for. TEXT holds its title, where its sender gave it one, and its first words; `nestbox inbox read` shows " +
				"all of it.\n\n" +
				"NEXT says what nestbox does next with a message that waits, by the delivery list of its folder (`folder.deliver`): " +
				"`next turn`, it comes in when you next speak in its session; `now`, as soon as its session can take it; `at` with a time, then; " +
				"`ask`, you are asked about it once its session is idle; `new session`, a new session opens for it, once fewer than " +
				"`inbox.new_sessions` are at work; `expires`, its validity ends before that; `queued` and `retry` with a " +
				"time, it is handed to an extension's program. For a message that nobody has it says why instead: `needs session`, `session gone`, " +
				"`put off`, `broken off`, `maybe received` or `open failed`. A line below the list says what to do for each such word, and for " +
				"`your answer`, `when open`, `other account`, `needs restart`, `kept out` and `manual`. A message an extension could not take is " +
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
			List: &decl.List{Rows: "messages", Key: "id", Limit: coredecl.ListRows, CutWith: []string{"all"}, Empty: "No messages.",
				Columns: []decl.Column{{Head: "ID", Field: "id"}, {Head: "STATE", Field: "state"},
					{Head: "NEXT", Field: "next.action", After: "next.at", Else: "unclaimed.reason", Words: form.NextWords()}, {Head: "FROM", Field: "from", Key: true, Address: true},
					{Head: "TO", Field: "to", Key: true, Address: true}, {Head: "RECEIVED", Field: "created_at", Time: true}, {Head: "SESSION", Field: "session", Key: true, Address: true},
					{Head: "TEXT", Field: "excerpt", Lead: "title", Sentence: true}},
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
