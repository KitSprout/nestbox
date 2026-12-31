package manifest

import (
	"slices"
	"strconv"
	"strings"

	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// The capabilities of an extension: what a manifest can ask for beside
// commands and their settings. Each is declared here once. The parser of
// interface 2, adding and its menu, and the documents go by the declaration;
// interface 1 has some of them, in a form of its own.

var (
	MessagesCapability = decl.ExtensionCapability{
		Name: "messages",
		Doc:  "It writes messages into the inbox, is given what it takes from there, or both.",
		Permission: []string{"Sends messages into the inbox, for the folders you choose below: {send}",
			"Gets from the inbox, by running its program: {takes}"},
		Rows: []decl.ExtensionRow{
			{Label: "Sends messages to", Takes: "folders, the entry one of them", Default: "none: one has to be ticked", Writes: "messages.folders", When: "with `send`"},
			{Label: "Message delivery", Takes: "`Manual`, `Next turn`, `Automatic`, `Scheduled`, `Ask first`", Default: "`Manual`", Writes: "messages.deliver.way", When: "with `send`"},
			{Label: "Delivery timing", Takes: "every 15 minutes, 30 minutes or hour, or times of day",
				Default: "every 30 minutes", Writes: "messages.deliver.timing", When: "with `Scheduled`"},
			{Label: "Session", Takes: "the one that the extension names, a session of a folder it sends to, or with `Automatic` and `Scheduled` a new one",
				Default: "the one that it names", Writes: "messages.deliver.session", When: "with any delivery but `Manual`"},
			{Label: "Its messages are", Takes: "information only, handled as the user writes there, or requests", Default: "information only", Writes: "messages.handling", When: "with `send`"},
			{Label: "Claude can send it messages", Takes: "every folder, some folders, or no", Default: "every folder", Writes: "messages.senders", When: "with an entry of `kind` `message`"},
			{Label: "Gets these events", Takes: "each code of the manifest, on or off", Default: "all on", Writes: "messages.events", When: "with an entry of `kind` `event`"},
		}}
	InboxCapability = decl.ExtensionCapability{
		Name:       "inbox",
		Doc:        "It registers targets that sessions can write to, such as people, and carries the messages to them and theirs back.",
		Permission: []string{"Carries messages between the sessions here and {names}; Claude can write to them where its row allows.", "Says of each sender: {sender}"}}
	FetchCapability = decl.ExtensionCapability{
		Name:       "fetch",
		Doc:        "Nestbox runs its program at set times, to look for messages somewhere outside.",
		Permission: []string{"Runs by itself every {every} to look for messages."},
		Rows:       []decl.ExtensionRow{{Label: "Looks for messages", Takes: "an interval, or `No`", Default: "the manifest's `timing`", Writes: "fetch"}}}
	ReportCapability = decl.ExtensionCapability{
		Name: "report",
		Doc:  "It is given the report of this computer again and again.",
		Permission: []string{"Gets a report {every} and sends it where it likes: this computer's name, system and time " +
			"zone, an id of this installation, your user name and the versions in use; your accounts with e-mail address, organisation, plan and the end of the sign-in, their usage, " +
			"and the tokens used by hour and model with an estimate of their cost, if counted; each folder's name with its restarts and time offline or asleep. " +
			"Nothing of your conversations. The first covers the last seven days. To see it: nestbox report"},
		Rows: []decl.ExtensionRow{{Label: "Gets a report of this host", Takes: "`Live, with each usage reading`, an interval, or `No`", Default: "the manifest's `every`", Writes: "report"}}}
	ServiceCapability = decl.ExtensionCapability{
		Name:       "service",
		Doc:        "Nestbox keeps its program running all the time in the background.",
		Permission: []string{"A background service runs all the time and starts with nestbox."},
		Rows: []decl.ExtensionRow{{Label: "Runs its background service", Takes: "yes or no", Default: "yes", Writes: "service.on",
			When: "in `nestbox extensions set`, and in an update that brings the service"}}}
	HealthCapability = decl.ExtensionCapability{
		Name: "health",
		Doc:  "Its program says whether it works, for an extension without a channel.",
		Rows: []decl.ExtensionRow{{Label: "Checks that it works", Takes: "`When it is looked at`, or an interval", Default: "`When it is looked at`", Writes: "health.every"}}}
	PageCapability = decl.ExtensionCapability{
		Name: "page",
		Doc:  "It has a page, which `nestbox <name> open` opens in the browser."}
)

// Capabilities are all of them, in the order in which adding tells of them.
var Capabilities = []decl.ExtensionCapability{MessagesCapability, InboxCapability, FetchCapability, ReportCapability,
	ServiceCapability, HealthCapability, PageCapability}

// capability is what the parser of interface 2 needs of a capability beside
// its declaration.
type capability struct {
	of   decl.ExtensionCapability
	has  func(m *Manifest) bool
	drop func(m *Manifest)
	// needs is another capability that it cannot be without, and why gives
	// what is missing of it then; "" when nothing is.
	needs string
	why   func(m *Manifest) string
	// waits are the parts of it that this version reads and does not run yet; the
	// extension is not run while it asks for one.
	waits func(m *Manifest) []string
}

// itself is a capability of which nothing is run yet.
func itself(c decl.ExtensionCapability) func(*Manifest) []string {
	return func(*Manifest) []string { return []string{c.Name} }
}

// messagesWait are the parts of the messages that are not run yet: a program is run for an
// item of the inbox, and nothing else.
func (m *Manifest) messagesWait() (parts []string) {
	const entries = "messages.subscribe "
	some := func(part string, is func(t Take) bool) {
		if slices.ContainsFunc(m.Messages.Subscribe, is) {
			parts = append(parts, entries+part)
		}
	}
	if m.Messages.Send != "" {
		parts = append(parts, "messages.send")
	}
	some("with the kind event", func(t Take) bool { return t.Kind == TakesEvent })
	some("without run", func(t Take) bool { return len(t.Run) == 0 })
	some("beside a service's channel", func(t Take) bool { return len(t.Run) > 0 && m.channel() })
	return parts
}

var capabilities = []capability{
	{of: MessagesCapability, has: func(m *Manifest) bool { return m.Messages != nil }, drop: func(m *Manifest) { m.Messages = nil }, waits: (*Manifest).messagesWait},
	{of: InboxCapability, has: func(m *Manifest) bool { return m.Inbox != nil }, drop: func(m *Manifest) { m.Inbox = nil },
		needs: "messages", why: (*Manifest).inboxLacks},
	{of: FetchCapability, has: func(m *Manifest) bool { return m.Fetch != nil }, drop: func(m *Manifest) { m.Fetch = nil }, waits: itself(FetchCapability),
		needs: "messages", why: func(m *Manifest) string {
			if m.Messages != nil && m.Messages.Send != "" {
				return ""
			}
			return "fetch needs messages.send, one line that says what the extension sends: what its program prints is written into the inbox"
		}},
	{of: ReportCapability, has: func(m *Manifest) bool { return m.Report != nil }, drop: func(m *Manifest) { m.Report = nil },
		needs: "service", why: func(m *Manifest) string {
			if len(m.Report.Run) > 0 || m.channel() {
				return ""
			}
			return "report has no run, the list of the program and its first arguments; it can be left out only where service has a channel, which then takes the report"
		}},
	{of: ServiceCapability, has: func(m *Manifest) bool { return m.Service != nil }, drop: func(m *Manifest) { m.Service = nil }},
	{of: HealthCapability, has: func(m *Manifest) bool { return m.Health != nil }, drop: func(m *Manifest) { m.Health = nil },
		why: func(m *Manifest) string {
			if !m.channel() {
				return ""
			}
			return "health does not go with a service that has a channel: such a service says on its channel how it stands"
		}},
	{of: PageCapability, has: func(m *Manifest) bool { return m.Page != nil }, drop: func(m *Manifest) { m.Page = nil },
		needs: "service", why: func(m *Manifest) string {
			if m.Page.URL != "" || m.channel() {
				return ""
			}
			return "page has no url, the page's address; it can be left out only where service has a channel, on which it says the address"
		}},
}

// channel says whether the extension's service has a channel.
func (m *Manifest) channel() bool { return m.Service != nil && m.Service.Channel != "" }

// The parts of a manifest of interface 2 and their fields. The parser takes
// these fields and no others.

const (
	aProgram  = "a list of texts"
	aDuration = "a duration in hours, minutes and seconds, such as `\"30s\"` or `\"1h30m\"`"
	oneLine   = "a text of one line"
)

const ofRun = "the program and its first arguments, as for a command"

// object and objects are the form of a field that holds another part, which
// the documents have under a heading of its name.
func object(part string) string  { return "[object](#" + PartAnchor(part) + ")" }
func objects(part string) string { return "[objects](#" + PartAnchor(part) + ")" }

// PartAnchor is the place of a part in the documents.
func PartAnchor(part string) string { return "part-" + strings.ReplaceAll(part, ".", "") }

// Parts are the parts of a manifest, the manifest itself first.
var Parts = []decl.ManifestPart{
	{Doc: "The file `" + File + "` at the extension's root, one JSON object.", Fields: []decl.ManifestField{
		{Name: "interface", Holds: "`2`", Required: true, Doc: "the number of the contract this manifest is written for"},
		{Name: "name", Holds: oneLine, Required: true, Doc: "the name it is installed under unless the user gives another: 2 to 12 lower-case letters, digits and hyphens, a letter first"},
		{Name: "version", Holds: "`\"1.0.0\"`", Required: true, Doc: "its version, three numbers"},
		{Name: "brief", Holds: oneLine, Required: true, Doc: "what it is for"},
		{Name: "docs", Holds: oneLine, Doc: "where its documentation is: an `https://` or `http://` address without a name, a password or a space, or a file of the extension, starting with `./`"},
		{Name: "needs", Holds: object("needs"), Doc: "what it needs of the computer"},
		{Name: "optional", Holds: "a list of names", Doc: "those of its capabilities that it can do without. One that the user's Nestbox does not have is passed over, and `check`, `add` and `nestbox extensions -v` name it; without this it refuses the extension"},
		{Name: "settings", Holds: "a list of " + objects("settings"), Doc: "what the user is asked when it is added"},
		{Name: "commands", Holds: "a list of " + objects("commands"), Doc: "the commands it adds"},
		{Name: "environment", Holds: "a list of " + objects("environment"), Doc: "ways to prepare what its programs need, tried in order"},
		{Name: "messages", Holds: object("messages"), Doc: "capability: " + strings.TrimSuffix(MessagesCapability.Doc, ".")},
		{Name: "inbox", Holds: object("inbox"), Doc: "capability: " + strings.TrimSuffix(InboxCapability.Doc, ".")},
		{Name: "fetch", Holds: object("fetch"), Doc: "capability: " + strings.TrimSuffix(FetchCapability.Doc, ".")},
		{Name: "report", Holds: object("report"), Doc: "capability: " + strings.TrimSuffix(ReportCapability.Doc, ".")},
		{Name: "service", Holds: object("service"), Doc: "capability: " + strings.TrimSuffix(ServiceCapability.Doc, ".")},
		{Name: "health", Holds: object("health"), Doc: "capability: " + strings.TrimSuffix(HealthCapability.Doc, ".")},
		{Name: "page", Holds: object("page"), Doc: "capability: " + strings.TrimSuffix(PageCapability.Doc, ".")},
	}},
	{Name: "needs", Doc: "What the extension needs of the computer; what is missing refuses the install.", Fields: []decl.ManifestField{
		{Name: "nestbox", Holds: "`\"0.5.0\"`", Doc: "the lowest version of Nestbox"},
		{Name: "programs", Holds: "a list of names", Doc: "programs that must be found in PATH"},
		{Name: "platforms", Holds: "a list of `linux` and `macos`", Doc: "the systems it runs on; every one without it"},
	}},
	{Name: "settings", Doc: "Each setting is asked when the extension is added, and changed with `nestbox extensions set`.", Fields: []decl.ManifestField{
		{Name: "key", Holds: "a name", Required: true, Doc: "at most 30 lower-case letters, digits and hyphens, a letter first; its value is in `NESTBOX_EXT_SET_<KEY>`"},
		{Name: "ask", Holds: oneLine, Required: true, Doc: "the question it is asked with"},
		{Name: "type", Holds: "`text`, `number`, `path` or `switch`", Doc: "`text` without it. A path is made absolute; a switch is a yes or no question and gives `1` or `0`"},
		{Name: "default", Holds: "a text, a number, `true` or `false`", Doc: "the value without an answer; a switch without one is off"},
		{Name: "optional", Holds: "`true` or `false`", Doc: "whether it may stay without a value, which leaves its variable unset"},
		{Name: "choices", Holds: "a list of texts or numbers", Doc: "the only values it takes; not for a path or a switch"},
		{Name: "secret", Holds: "`true` or `false`", Doc: "whether it is kept in a file of its own and never shown: a text without a default or choices, whose file's path is in `NESTBOX_EXT_SECRET_<KEY>`"},
	}},
	{Name: "commands", Doc: "Each command is run as `nestbox <extension> <command>`. A field or a value here that a version of Nestbox does not know turns off that command only.", Fields: []decl.ManifestField{
		{Name: "name", Holds: "one or two words", Required: true, Doc: "lower-case letters, digits and hyphens, each word with a letter first, at most 18 characters together; not `help`, nor `open` beside `page`"},
		{Name: "kind", Holds: "`query`, `action` or `change`", Required: true, Doc: "`query` reads and may be run by every session; `action` does something, and the user says which folders' sessions may run it; `change` changes the extension itself and is for a person at a terminal"},
		{Name: "brief", Holds: oneLine, Required: true, Doc: "what it does"},
		{Name: "help", Holds: "a text", Doc: "more about it, for its help"},
		{Name: "args", Holds: "a list of " + objects("commands.args"), Doc: "its arguments, in order"},
		{Name: "flags", Holds: "a list of " + objects("commands.flags"), Doc: "its options; each may be left out"},
		{Name: "examples", Holds: "a list of texts", Doc: "each as typed after `nestbox <extension>`, starting with the command's name"},
		{Name: "output", Holds: object("commands.output"), Doc: "the form of what it prints, for a command that prints rows"},
		{Name: "run", Holds: aProgram, Required: true, Doc: "the program and its first arguments, started without a shell; `./` starts a file of the extension, and a program without a path is looked up in the environment's `path`, then in PATH"},
		{Name: "timeout", Holds: aDuration, Doc: "for a `query` only: how long it may run, " + textfmt.Span(QueryTimeout) + " without it"},
	}},
	{Name: "commands.args", Doc: "Those that may be left out come last.", Fields: []decl.ManifestField{
		{Name: "name", Holds: "a name", Required: true, Doc: "as a setting's `key`"},
		{Name: "brief", Holds: oneLine, Required: true, Doc: "what it is"},
		{Name: "type", Holds: "`text`, `number` or `path`", Doc: "`text` without it"},
		{Name: "choices", Holds: "a list of texts or numbers", Doc: "the only values it takes"},
		{Name: "optional", Holds: "`true` or `false`", Doc: "whether it may be left out"},
		{Name: "many", Holds: "`true` or `false`", Doc: "whether it takes every word that is left; the last argument only"},
	}},
	{Name: "commands.flags", Doc: "The options `json`, `fields`, `limit`, `plain`, `help`, `h` and `q` are Nestbox's; `since` and `until` (`text`), `all` (`switch`) and `folder` (`text`) are declared only with their usual meaning.", Fields: []decl.ManifestField{
		{Name: "name", Holds: "a name", Required: true, Doc: "as a setting's `key`, without the dashes"},
		{Name: "brief", Holds: oneLine, Required: true, Doc: "what it does"},
		{Name: "type", Holds: "`text`, `number`, `path` or `switch`", Doc: "`text` without it"},
		{Name: "choices", Holds: "a list of texts or numbers", Doc: "the only values it takes"},
	}},
	{Name: "commands.output", Doc: "With it Nestbox lays out the rows as a table and gives them with `--json`; a command without it prints as it likes.", Fields: []decl.ManifestField{
		{Name: "format", Holds: "`json` or `tab`", Doc: "`json` without it: an array of objects, or an object whose member `rows` holds one; `tab`: a line for each row, a tab between the columns"},
		{Name: "rows", Holds: "a member's name", Doc: "for `json`: the member that holds the rows"},
		{Name: "columns", Holds: "a list of names or " + objects("commands.output.columns"), Required: true, Doc: "the columns, for `tab` in the order of the line"},
	}},
	{Name: "commands.output.columns", Doc: "A column is the name of its field alone, or an object.", Fields: []decl.ManifestField{
		{Name: "field", Holds: "a name", Required: true, Doc: "the member of a row"},
		{Name: "head", Holds: oneLine, Doc: "its heading; the field in capitals without it"},
		{Name: "as", Holds: "`text`, `number`, `bytes`, `seconds` or `time`", Doc: "what the value is; `text` without it. A `time` is in RFC 3339"},
	}},
	{Name: "environment", Doc: "Each entry is one way to prepare what the programs need, such as packages; the first that can be prepared is used.", Fields: []decl.ManifestField{
		{Name: "name", Holds: "a name", Required: true, Doc: "as a setting's `key`"},
		{Name: "needs", Holds: "a list of names", Doc: "programs that must be found in PATH; an entry without one of them is passed over"},
		{Name: "setup", Holds: aProgram, Doc: "a program and its arguments that prepares it, run in the extension's folder when it is added and updated"},
		{Name: "path", Holds: "a list of folders", Doc: "folders of the extension that come first in PATH, relative to its own"},
	}},
	{Name: "messages", Doc: MessagesCapability.Doc + " At least one of the two.", Fields: []decl.ManifestField{
		{Name: "send", Holds: oneLine, Doc: "what it sends; without it the extension can only reply and write to a session that called it"},
		{Name: "subscribe", Holds: "a list of " + objects("messages.subscribe"), Doc: "what it takes; the first entry that matches an item takes it"},
	}},
	{Name: "messages.subscribe", Doc: "Each entry says which items it takes and which program is run for one.", Fields: []decl.ManifestField{
		{Name: "kind", Holds: "`message`, `reply`, `state` or `event`", Required: true, Doc: "a message to the extension or to a target of its own, an answer to a message of its own, a new state of one, or an event of Nestbox"},
		{Name: "from", Holds: "a text or a list", Doc: "for `message` and `reply`: only from these senders, a folder's short name or a session's address"},
		{Name: "label", Holds: "a text or a list", Doc: "for `message` and `reply`: only with one of these labels"},
		{Name: "code", Holds: "a text or a list", Doc: "for `event`, and required there: the [event codes](#event-codes)"},
		{Name: "state", Holds: "a text or a list", Doc: "for `event`: `open`, which it is without it, `closed`, or both. For `state`: which of `unclaimed`, `unread`, `read`, `expired` and `deleted`; all without it"},
		{Name: "run", Holds: aProgram, Doc: ofRun + ", started for each item. Without it the items go to the service's channel, or are asked for with the request `poll`"},
		{Name: "timeout", Holds: aDuration, Doc: "how long one item may take, " + textfmt.Span(ItemTimeout) + " without it"},
	}},
	{Name: "inbox", Doc: "It needs an entry of `kind` `message` in `messages.subscribe` and, beside `messages.send`, one of `kind` `reply`.", Fields: []decl.ManifestField{
		{Name: "schemes", Holds: "a list of " + objects("inbox.schemes"), Required: true, Doc: "the kinds of target it registers"},
		{Name: "max_text_kb", Holds: "a whole number", Doc: "its own limit of a message's text in kilobytes, at least 1 and at most the computer's `messaging.max_body_kb`"},
		{Name: "sender", Holds: "a list of names", Doc: "what it says of the sender of a message, of `title`, `account_id`, `mail`, `device`, `host` and `sent_at`"},
	}},
	{Name: "inbox.schemes", Doc: "A target is written as `<scheme>:<name>`.", Fields: []decl.ManifestField{
		{Name: "scheme", Holds: "a name", Required: true, Doc: "the word before the colon, such as `person`, formed as a setting's `key`. `session`, `folder`, `entry`, `extension`, `nestbox`, `schedule` and `run` are Nestbox's own; `host` is for an extension that links computers"},
		{Name: "names", Holds: "a list of two texts", Required: true, Doc: "what the targets are, singular and plural, each in one or two words: `[\"person\", \"people\"]`"},
		{Name: "folders", Holds: "`true` or `false`", Doc: "whether a target can be written to with a folder, `host:<name>/<folder>`; for the scheme `host` alone"},
	}},
	{Name: "fetch", Doc: "It needs `messages.send`. An extension with a service looks for messages there.", Fields: []decl.ManifestField{
		{Name: "timing", Holds: object("fetch.timing"), Required: true, Doc: "when, as proposed to the user"},
		{Name: "run", Holds: aProgram, Required: true, Doc: ofRun + ". It prints each message as a request `send` with a `source_msg_id`, one to a line, and ends with exit code 0"},
		{Name: "timeout", Holds: aDuration, Doc: "how long it may run, " + textfmt.Span(ItemTimeout) + " without it"},
	}},
	{Name: "fetch.timing", Doc: "A schedule, of which only an interval is taken.", Fields: []decl.ManifestField{
		{Name: "every", Holds: "a duration in hours and minutes, such as `\"30m\"`", Required: true, Doc: "the interval, at least " + textfmt.Span(ReportFloor)},
		{Name: "catch_up", Holds: "`true` or `false`", Doc: "whether a run missed while the computer was off or asleep is made up for once; `true` without it"},
	}},
	{Name: "report", Doc: ReportCapability.Doc, Fields: []decl.ManifestField{
		{Name: "every", Holds: "`\"live\"` or a duration, such as `\"1h\"` or `\"1d\"`", Required: true, Doc: "the interval proposed to the user, at least " + textfmt.Span(ReportFloor) + "; `live` is with each reading of the usage"},
		{Name: "run", Holds: aProgram, Doc: ofRun + ", given the report on standard input. It can be left out only where the service has a channel, which then takes the report"},
		{Name: "timeout", Holds: aDuration, Doc: "how long it may take, " + textfmt.Span(ItemTimeout) + " without it"},
	}},
	{Name: "service", Doc: ServiceCapability.Doc, Fields: []decl.ManifestField{
		{Name: "run", Holds: aProgram, Required: true, Doc: ofRun},
		{Name: "channel", Holds: "`\"stdio\"`", Doc: "it exchanges envelopes on its standard input and output, one JSON object to a line"},
		{Name: "window", Holds: "a whole number", Doc: "for a channel: how many items it may have at once, 1 without it, at most " + strconv.Itoa(WindowMax)},
		{Name: "without", Holds: oneLine, Doc: "what does not work while the user keeps the service off, such as `messages from the server do not arrive`"},
	}},
	{Name: "health", Doc: HealthCapability.Doc + " A service with a channel says it there instead.", Fields: []decl.ManifestField{
		{Name: "run", Holds: aProgram, Required: true, Doc: ofRun + ". It prints `{\"state\": \"ok\", \"message\": \"...\"}`, `state` `ok` or `problem`, `message` one line"},
		{Name: "timeout", Holds: aDuration, Doc: "how long it may take, " + textfmt.Span(QueryTimeout) + " without it"},
	}},
	{Name: "page", Doc: PageCapability.Doc, Fields: []decl.ManifestField{
		{Name: "url", Holds: oneLine, Doc: "the page's address, `http://` or `https://`, in which `{settings.<key>}` stands for a setting that is no secret. It can be left out only where the service has a channel, on which it says the address"},
	}},
}

// part finds a part by its name.
func part(name string) decl.ManifestPart {
	for _, p := range Parts {
		if p.Name == name {
			return p
		}
	}
	return decl.ManifestPart{}
}
