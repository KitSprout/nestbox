// Package decl holds the declarations each module fills in: its settings
// keys, event codes, warden operations, session tools, terminal
// commands, database tables and migrations, marked limits, the hook events
// of its plugin, kinds of service, and what of Claude Code it relies on.
// Every name is declared once, by the module that owns it; help, the tool list, settings
// validation and the generated reference are built from these values, so any
// role of the executable can read them without starting the warden. The
// settings and events packages provide the concrete keys and codes; this
// package only names what they must satisfy.
package decl

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Scope is where a settings key lives.
type Scope int

const (
	Host   Scope = iota + 1 // host.toml
	Folder                  // a folder's entry in folders.toml, with its host default
	Entry                   // the entry's keys in host.toml
	Rules                   // rules.toml
)

// Confirm says whether a change of a key needs the user's confirmation.
type Confirm int

const (
	Confirmed Confirm = iota + 1 // needs confirmation
	AtOnce                       // applied at once and recorded
)

// Effect says when a changed key takes effect.
type Effect int

const (
	Now         Effect = iota + 1 // at once
	AtRestart                     // at the service's next restart, arranged when it is idle
	AtNextStart                   // at each service's next start, with no restart arranged
	WhenIdle                      // when the folder is idle, or at once on request
)

// EventKind is the kind of an event code.
type EventKind int

const (
	ActionEvent EventKind = iota + 1 // needs the user
	RecordEvent                      // never opens, has no state, seen only on query
)

// OpKind is the kind of a warden operation, which decides who may call it.
type OpKind int

const (
	Query       OpKind = iota + 1 // reads state; anyone may ask
	Read                          // reads kept content; a terminal caller with a real terminal
	Action                        // does something; a terminal caller with a real terminal
	Change                        // changes something through confirmation; likewise
	HookRequest                   // a hook signal, or the session-start or turn text: the hook program's requests
	ToolCall                      // a session tool's call: the tool process's requests
)

// Class is a caller of the warden's socket, recognised from the process
// ancestry, never from what the caller says.
type Class int

const (
	ToolProcess Class = iota + 1 // the tool process under a service's session
	Hook                         // the hook program under a session
	Terminal                     // a command with no Claude Code process among its ancestors
	Other                        // anything else, a command run by a session included
)

// MayCall is the socket's rule of who may call which kind of operation: a
// query a terminal command or any other caller; a read, an action or a
// change only a terminal caller with a real terminal; a hook request only
// the hook program; a tool call only the tool process. The two plugin
// callers reach queries, actions and changes only through their own
// requests. Which tools a tool process may call (entry-only ones only in the
// entry) is decided by the tool's declaration, on top of this rule.
func MayCall(c Class, k OpKind, realTerminal bool) bool {
	switch k {
	case Query:
		return c == Terminal || c == Other
	case Read, Action, Change:
		return c == Terminal && realTerminal
	case HookRequest:
		return c == Hook
	case ToolCall:
		return c == ToolProcess
	}
	return false
}

// MayCallUnattended is the rule beside MayCall for a program on the host that
// runs outside Claude Code and has no real terminal, such as a scheduled job:
// it may call the operations marked for it while the user allows that.
func MayCallUnattended(c Class, op Op, allowed bool) bool {
	return allowed && op.Unattended && c == Terminal
}

// MayCallAsCommand is the rule beside MayCall for the operations marked
// AnyCommand: a command run anywhere on the host may call them, the hook
// program and the tool process may not.
func MayCallAsCommand(c Class, op Op) bool { return op.AnyCommand && (c == Terminal || c == Other) }

// ToolConfirm is a tool's confirmation column.
type ToolConfirm int

const (
	NoConfirm ToolConfirm = iota // no confirmation
	Propose                      // confirmation only for what is proposed
	Asks                         // Claude Code must always ask the user
)

// CommandKind is the kind of a terminal command.
type CommandKind int

const (
	CommandQuery CommandKind = iota + 1
	CommandRead
	CommandAction
	CommandChange
	CommandConfirm
	CommandInstall
	CommandInternal
)

// Key is a settings key as the settings package defines it.
type Key interface {
	Name() string // dotted path, such as "usage.interval" or "folder.capacity"
	Scope() Scope
	Confirm() Confirm
	Effect() Effect
	Default() string // the default as the reference writes it
	Doc() string
	// Values says in a few words what the key takes.
	Values() string
	// Details is what a reader needs beyond Doc, as a command's Details;
	// only the reference document and the product page show it.
	Details() string
	// Examples are command lines that set the key.
	Examples() []Example
	OffAllowed() bool // whether "off" turns it off
	Reserved() string // why it is declared but not built; "" when built
}

// Code is an event code as the events package defines it.
type Code interface {
	Name() string
	Kind() EventKind
	Doc() string
	Shared() bool // emitted by more than one module
	// Brief is the event's state in a few words, as the default status
	// shows it: a template whose {name} parts are filled from the event's
	// fields ("{free_pct}% free (limit {limit_pct}%)").
	Brief() string
	// Messages are the code's wordings as every view shows them, with
	// <name> where an event's own value goes.
	Messages() []string
}

// Op is a warden operation. Args and Reply are zero values of the argument
// and reply types, which live with the declaring module.
type Op struct {
	Name  string
	Kind  OpKind
	Args  any
	Reply any
	Doc   string
	// Unattended marks an action that actions.unattended lets programs on the
	// host call without a terminal (MayCallUnattended).
	Unattended bool
	// AnyCommand marks an action that every command on the host may ask for,
	// without a terminal and in a session too: the program run is its own yes.
	AnyCommand bool
}

// Tool is a session tool of the tool process.
type Tool struct {
	Name        string
	Description string // one sentence starting with a searchable verb
	Op          string // the operation it calls, which has the tool's name
	// Command is the command that does the same, from which the tool has its
	// name (ToolName); Alone says instead why no command does.
	Command string
	Alone   string
	// Render is the text of a tool without a command: what is true now, with
	// whatever a next call takes, each whole. One with a command answers in the
	// text of that.
	Render func(reply json.RawMessage, out Out) error
	// Before is a line that a session is given in front of the text, for a tool
	// whose text holds what others wrote.
	Before string
	// After gives a paragraph below the text, of the operation's reply: what a session
	// has to know that a terminal does not. "" for none.
	After     func(reply json.RawMessage) string
	Schema    json.RawMessage
	Confirm   ToolConfirm
	EntryOnly bool // listed only in the entry's sessions
	// OwnOnly marks a tool that answers a change: in the entry any, in another folder's
	// session what that session asked for itself.
	OwnOnly bool
	// ServiceOnly says it needs a session of a service: what it does stays with the
	// session, and nestbox brings nothing into one opened by hand.
	ServiceOnly bool
	// ListedOnly says of a query that it is about what sessions of the listed folders
	// did: outside them it can never answer anything.
	ListedOnly bool
	Group      string // the commands' group it is listed under in the documents

	// Proposes says that the tool proposes a change of any kind a session may ask
	// for: its schema and its place in the documents are made of the declared kinds.
	Proposes bool
}

// Flag is one option of a command.
type Flag struct {
	Name  string // without dashes
	Value string // the value's placeholder; "" for a switch
	Doc   string
	// Short says the option is written with one dash and its one-letter name
	// (-v), not as --v. A query's -v is the short form of --verbose.
	Short bool
	// Field is the member of the operation's arguments the option fills, one
	// inside another after a dot; "" is the option's own name, its dashes read as
	// underscores.
	Field string
	// Op is, for an option that makes the command one about something else, the
	// operation it then asks for; ArgFields names the members of that one which its
	// positional arguments fill, as the command's own ArgFields does.
	Op        string
	ArgFields map[string]string
}

// Column is one column of a list: its heading, the member of a row it shows
// and whether that member is a time or a number of seconds.
type Column struct {
	Head  string
	Field string
	Time  bool
	// Left says the member is a time ahead, printed as the time left until
	// it in its largest whole unit ("52m", "40s"), or Past once it has gone.
	Left bool
	Past string
	// From, with Left, names the member of the row whose time the time left
	// is counted from, instead of now: a recorded row shows what was left
	// when it was recorded.
	From string
	// Seconds says the member is a number of seconds, printed as a duration.
	Seconds bool
	// Bytes says the member is a number of bytes, printed with its unit.
	Bytes bool
	// Setting says the member is a setting's value as the settings files
	// write it: a text is printed without its quotes, and "unset" as an
	// empty cell.
	Setting bool
	// Prefix is written before each value: an event's number is shown as
	// the id a command takes (evt-5).
	Prefix string
	// Text says the column holds short free text (a title): in a terminal
	// too narrow for the table its cells are cut first.
	Text bool
	// Sentence says the column holds a sentence a reader needs whole (an
	// event's message, a change's description, a limit's meaning): never
	// cut, in a terminal too narrow for a row's sentence it is written whole
	// under the row.
	Sentence bool
	// Key says the column holds what a later command takes back (an
	// address, an id, a short name, a key) under a heading that does not say
	// so (FROM, TO, FOLDER): a narrow window never cuts it.
	Key bool
	// Note names another member of the row written after the value, after
	// NoteLabel and a colon, when it has one: a rare fact kept in the row it
	// belongs to instead of a column of its own that is empty in nearly every
	// row.
	Note      string
	NoteLabel string
	// After names another member of the row, a time written after the value
	// when both are there: "retry 2026-12-24 09:00".
	After string
	// Lead names another member of the row written before the value, with a colon
	// between, when it has one: a message's title before its first words.
	Lead string
	// Words, when set, writes a value of the text table as a word a person
	// reads ("C" as "yes"); the JSON keeps the value.
	Words map[string]string
	// Else names the member shown, through Words too, when the value is
	// empty: a session that is not active shows its state where an
	// active one shows its activity.
	Else string
	// Suffix is written after each value that is there ("%").
	Suffix string
	// Count says the member is a count, such as tokens, read at a glance
	// (850, 102k, 1.0M).
	Count bool
	// Share names another member of the row, a percentage, written after
	// the value in parentheses when it has one: 102k (51.1%).
	Share string
	// Repeats names another member of the row whose last part after a
	// slash this value may only repeat (a session's title entry/1 beside its
	// address studio/entry/1): such a value is written as empty.
	Repeats string
	// Address says the member is the address of a session or a folder, or another name
	// of who wrote or gets something, written without the name of this host.
	Address bool
	// Path says the member is a path, written with ~ for the home folder.
	Path bool
	// WordList says the member is a list of words or of tables (a
	// delivery list): its words joined by commas, or, when it holds a table,
	// its count of items, as the settings screen writes it.
	WordList bool
	// NotRead names the field of the row whose name in its not_read has the cell read
	// "unknown", where an empty one says that there is none.
	NotRead string
	// Full says that only the list's full text (-v) has the column.
	Full bool
	// Cell, when set, makes the text of the value from the whole row, for one that
	// is made of a list in it; Reads are the members it reads beside Field.
	Cell  func(row map[string]json.RawMessage) string
	Reads []string
}

// List says a command prints a list: the reply holds rows, and the command
// line prints them as one table, a header line and a row each, "-" for an
// empty value. A command that declares a list takes the shared list options
// (--fields with --json, -q, and --limit when Limit is set).
type List struct {
	// Rows is the member of the reply that holds the rows; "" when the reply
	// is the array itself. A list with a default Limit needs it, since the
	// cut is told in the reply's "truncated" and "total".
	Rows    string
	Columns []Column
	// Key is the member -q prints for each row; "" is the first column's.
	Key string
	// Limit is the default number of rows, for a list that keeps growing;
	// 0 never cuts. --limit <n> changes it and --limit 0 lifts it.
	Limit int
	// CutWith, when set, makes the default Limit apply only when one of
	// these options (named without dashes) is given: the list is a plain
	// listing otherwise and never cut. --limit still applies when written.
	CutWith []string
	// Empty is the line printed when there is no row; "" prints the header.
	Empty string
	// EmptyFiltered, when set, is printed instead of Empty when there is no
	// row and a filter option was given: nothing matches, which does not mean
	// nothing is kept.
	EmptyFiltered string
	// EmptyBecause are lines printed instead of Empty when there is no row
	// and a member of the reply says why: the first that holds wins.
	EmptyBecause []EmptyReason
	// Below gives the paragraphs under the table, made of the answer's rows: what
	// is too long for a column.
	Below func(rows []map[string]json.RawMessage) []string
	// Unshown is what the rows are called in the line under the table that says how
	// many of another account than the one in use are left out ("sessions"); the
	// answer has their number in OfOtherAccounts. "" for a list that leaves none out.
	Unshown string
	// Footer is a line printed under the table, in the text form only; one
	// without a text prints none. "<id>" in its text or its arguments stands for
	// the key of the first row it applies to, so the line names one a reader can
	// hand back.
	Footer Hint
	// FooterWhen, when set, shows the Footer only when a listed row holds
	// all of these members with these values.
	FooterWhen map[string]string
	// FooterMany stands in the Footer's place where it applies to more than one row, for
	// what is done to each on its own; one without a text leaves the Footer.
	FooterMany Hint
	// LimitArg is set for a list whose operation cuts its own rows: the
	// command line sends the cut as the operation's "limit" argument (0 for
	// no cap) and the reply tells "total" and "truncated", so a long record
	// never travels whole.
	LimitArg bool
}

// OfOtherAccounts is the member of a list's answer that counts the rows left out since
// they are of another account than the one in use.
const OfOtherAccounts = "of_other_accounts"

// Shown are the columns of the list's text: all of them in the full one.
func (l *List) Shown(full bool) []Column {
	var out []Column
	for _, c := range l.Columns {
		if full || !c.Full {
			out = append(out, c)
		}
	}
	return out
}

// HasFull says whether the list's full text has a column more.
func (l *List) HasFull() bool { return len(l.Shown(false)) < len(l.Columns) }

// EmptyReason is why a list is empty: the reply's Member (a dotted path such
// as "recording.on") holds Value, as JSON writes it, and Line says so.
type EmptyReason struct {
	Member, Value, Line string
}

// NotOwnTerminal is the one phrase for why a command that needs a person at
// a terminal of their own was refused: it ran under Claude Code, piped or
// from a script. Errors and event records alike say it so.
const NotOwnTerminal = "not from a terminal of your own"

// Out is where a command's text goes: one renderer that lays it out as the
// terminal or a pipe needs (bold headings, aligned columns, cut rows and
// wrapped prose on a person's terminal; plain text otherwise). A command
// never writes emphasis, padding or line breaks of its own.
type Out interface {
	// Heading is a heading line: the host line, a section, a title.
	Heading(text string)
	// Line is prose that starts at indent cells and continues, when it has
	// to wrap, at hang cells.
	Line(indent, hang int, text string)
	// Detail is Line for a line of detail under a heading.
	Detail(indent, hang int, text string)
	// Grid is a table: a header and a row each; an empty cell reads "-".
	Grid(header []string, rows [][]string)
	// GridKeys is Grid with the columns that are never cut named by their
	// index: what a reader types back (an id, a short name) and a time.
	GridKeys(header []string, rows [][]string, keys ...int)
	// GridText is GridKeys with the short free-text columns named too: in
	// a window too narrow for the table they give way first.
	GridText(header []string, rows [][]string, keys, texts []int)
	// GridSentence is GridKeys with the column at index sentence holding a
	// sentence a reader needs whole (an event's message): never cut, it is
	// written under its row when the window is too narrow for it.
	GridSentence(header []string, rows [][]string, sentence int, keys ...int)
	// GridNotes is GridSentence with sentences below a row, those of notes at the
	// row's index, where its cells are not enough.
	GridNotes(header []string, rows, notes [][]string, sentence int, keys ...int)
	// Entries is a two-column list, a name and what it is.
	Entries(indent int, rows [][2]string)
	// Fields is a view of one item: "Label: value" lines, the values
	// aligned, "-" for an empty value.
	Fields(rows [][2]string)
	// Address is the address of a session or a folder as a text of this host shows it,
	// without the host's name; any other address and name as it is.
	Address(address string) string
	// Verbatim is text that is read in full and never wrapped or cut.
	Verbatim(text string)
	// Blank is an empty line, between two blocks of one output.
	Blank()
	// Hint is a line that names a command to run next; it goes to standard
	// error, after one empty line when the output printed something before.
	Hint(text string)
	// Do is Hint for a line that is declared as a command and its arguments: a
	// session is given the tool that does the same.
	Do(h Hint)
	// Notice is a line that is not the answer, as an empty list's line; it
	// goes to standard error.
	Notice(text string)
}

// Command is a terminal command. Render turns the operation's reply into the
// text the command prints, written to the Out.
type Command struct {
	Name     string // its words after nestbox, such as "events ack"
	Synopsis string
	Kind     CommandKind
	Op       string // "" for a command that needs no warden
	Group    string
	// Brief is what the command does in a few lower-case words, as help
	// lists it ("list a folder and start its service").
	Brief string
	Help  string
	// Details is what a reader needs beyond Help, in paragraphs separated by
	// an empty line, with settings, commands and options in backquotes. Only
	// the reference document and the product page show it; help does not.
	Details string
	Flags   []Flag
	// ArgFields names, for a positional argument of the synopsis whose name
	// is not the member it fills (<name> filling "folder"), that member.
	ArgFields map[string]string
	// Gives are members of the arguments that the command itself fills, as enable
	// does the state.
	Gives map[string]any
	// Examples show the command in use; help prints their command lines.
	Examples []Example
	Render   func(reply json.RawMessage, out Out) error
	// List, when set, makes the command line print the reply as a list.
	List *List
	// NoFields says the command takes no --fields (a whole-state reply).
	NoFields bool
	// JSON, when set, is the documented form of the command's JSON: a value
	// whose type's fields carry a doc tag each (see Form). Its fields are only
	// added to while the answer's schema stays the same. A command without one
	// has JSON whose form may change.
	JSON any
	// TextOfReply says that Render still reads the operation's reply, as what the
	// text shows is not in the form yet.
	TextOfReply bool
	// Schema is the version of that form; 0 is 1. From 2 on Lay
	// lays the answer out as the form says: the reply keeps its own names,
	// which the text and the program's other versions read, and the tags of
	// the form give those of the answer.
	Schema int
	// Verbose are the fields of the form, by their paths in the answer
	// (rows.statement), that come only with --verbose, each with what is under
	// it.
	Verbose []string
	// WholeWith is the positional argument that names one item, for a list that can be
	// asked for one: its answer is then whole, as with --verbose.
	WholeWith string
	// Answer, when set, makes of a reply the value whose JSON the form
	// describes, where names are not all that differs. verbose is --verbose,
	// for a list whose rows depend on it.
	Answer func(reply json.RawMessage, verbose bool) (any, error)
	// Loose are the objects, by their paths ("" for the answer itself), that
	// hold more than the form documents, which then comes with --verbose too.
	Loose []string
	// JSONLines says the command prints one object of the form JSON for each
	// line, and its lines have a version of their own in place of "schema";
	// an option that makes it answer otherwise (logs --debug) is told in
	// JSONNote.
	// JSONNote, when set, is what its document says beside the fields.
	JSONLines bool
	JSONNote  string
	// JSONArg is the member of the operation's arguments that --json sets to
	// true, for a command whose JSON form is the full reply and whose text
	// form is a shorter view of it (status -v).
	JSONArg string
	// Cancelled is the line a change command prints when the answer to its
	// question is not yes ("Not added."); "" prints "Nothing was changed.".
	Cancelled string
	// Waiting is the progress line a command whose answer takes seconds
	// prints on standard error at a person's terminal while it waits, what
	// it waits for ending in "..." ("Asking Claude Code for the usage...").
	Waiting string
	// PassArgs says every word after the command goes to the program it runs
	// as it is given: nestbox reads only --help or -h as the first one, and
	// its shared options do not apply.
	PassArgs bool
}

// Example is one command line that shows a command in use.
type Example struct {
	// Line is the command line, starting with "nestbox" and the command's
	// name.
	Line string
	// Doc says in one sentence what the line does; the reference document
	// and the product page show it.
	Doc string
	// Output, when set, names the expected output the product page shows
	// under the line: the file <Output>.txt of the everyday commands'
	// expected outputs, which must begin with this very line.
	Output string
}

// Noun is a group of commands as help names it: one word and what its
// commands are about, in one sentence.
type Noun struct {
	Name  string
	About string
}

// Noun names a group of this module's commands for help.
func (d *Decl) Noun(name, about string) { d.nouns = append(d.nouns, Noun{name, about}) }

// Migration is one forward-only step of a module's tables. MinReader, when
// set, is the oldest reader version allowed once it ran; 0 leaves it.
//
// One without MinReader only adds, and a warden runs it at its start. One with
// MinReader changes or removes what the form before had: on a database of that
// form only a switch of versions runs it, after the converters have carried its
// data over (Converter); on a new database it runs with the others.
type Migration struct {
	Version   int
	SQL       string
	MinReader int
}

// Limit is a marked limit: a rule that cannot be met in some environments,
// stated in status and the documentation.
type Limit struct {
	Name         string
	Text         string   // the rule and what holds instead, in plain English
	Environments []string // where it holds; none: everywhere
	AsRoot       bool     // holds only while nestbox runs as root
	// AtTimes: it holds only at times, for a cause the module sees. The module lists
	// it in the status by itself then, with what it says (statusdoc.Builder.Limit).
	AtTimes bool
}

// The names of Claude Code's hook events that the plugin registers. A module
// that subscribes to one names it with these; that each is declared, once, is
// for the plugin's HookEvent values to say.
const (
	HookSessionStart     = "SessionStart"
	HookUserPromptSubmit = "UserPromptSubmit"
	HookStop             = "Stop"
	HookStopFailure      = "StopFailure"
	HookInterrupt        = "Interrupt"
	HookSubagentStart    = "SubagentStart"
	HookSubagentStop     = "SubagentStop"
	HookNotification     = "Notification"
	HookPreToolUse       = "PreToolUse"
	HookPostToolUse      = "PostToolUse"
	HookConfigChange     = "ConfigChange"
	HookSessionEnd       = "SessionEnd"
	// HookMessageDisplay is registered by a service's settings file, and only while
	// something is to be shown below an answer; no module is told of it.
	HookMessageDisplay = "MessageDisplay"
)

// HookEvent is a hook event of Claude Code that nestbox's plugin registers, so
// that modules can subscribe to its signals.
type HookEvent struct {
	Name string // Claude Code's own name of it
	Doc  string // when Claude Code sends it, in one sentence
}

// Decl collects one module's declarations.
type Decl struct {
	module     string
	keys       []Key
	codes      []Code
	ops        []Op
	tools      []Tool
	commands   []Command
	nouns      []Noun
	tables     []string
	migrations []Migration
	limits     []Limit
	hooks      []HookEvent
	formats    []Format
	converters []Converter

	changeKinds  []ChangeKind
	serviceKinds []ServiceKind
	versionKinds []VersionKind
	deliveryWays []DeliveryWay
	capabilities []Capability
	patterns     []Pattern

	extensionCapabilities []ExtensionCapability
	protocolTypes         []ProtocolType
	itemKinds             []ItemKind
	protocolErrors        []ProtocolError
}

// New starts the declarations of a module.
func New(module string) *Decl { return &Decl{module: module} }

func (d *Decl) Key(k ...Key)             { d.keys = append(d.keys, k...) }
func (d *Decl) Code(c ...Code)           { d.codes = append(d.codes, c...) }
func (d *Decl) Op(o ...Op)               { d.ops = append(d.ops, o...) }
func (d *Decl) Tool(t ...Tool)           { d.tools = append(d.tools, t...) }
func (d *Decl) Command(c ...Command)     { d.commands = append(d.commands, c...) }
func (d *Decl) Table(names ...string)    { d.tables = append(d.tables, names...) }
func (d *Decl) Migration(m ...Migration) { d.migrations = append(d.migrations, m...) }
func (d *Decl) Limit(l ...Limit)         { d.limits = append(d.limits, l...) }
func (d *Decl) HookEvent(h ...HookEvent) { d.hooks = append(d.hooks, h...) }
func (d *Decl) Format(f ...Format)       { d.formats = append(d.formats, f...) }
func (d *Decl) Converter(c ...Converter) { d.converters = append(d.converters, c...) }

// ChangeKind declares kinds of change, each with its operation where somebody can ask for it.
func (d *Decl) ChangeKind(k ...ChangeKind) {
	d.changeKinds = append(d.changeKinds, k...)
	for _, x := range k {
		if op, ok := x.op(); ok {
			d.ops = append(d.ops, op)
		}
	}
}

func (d *Decl) ServiceKind(k ...ServiceKind) { d.serviceKinds = append(d.serviceKinds, k...) }
func (d *Decl) VersionKind(k ...VersionKind) { d.versionKinds = append(d.versionKinds, k...) }
func (d *Decl) DeliveryWay(w ...DeliveryWay) { d.deliveryWays = append(d.deliveryWays, w...) }
func (d *Decl) Capability(c ...Capability)   { d.capabilities = append(d.capabilities, c...) }
func (d *Decl) Pattern(p ...Pattern)         { d.patterns = append(d.patterns, p...) }

func (d *Decl) ExtensionCapability(x ...ExtensionCapability) {
	d.extensionCapabilities = append(d.extensionCapabilities, x...)
}

func (d *Decl) ProtocolType(t ...ProtocolType)   { d.protocolTypes = append(d.protocolTypes, t...) }
func (d *Decl) ItemKind(k ...ItemKind)           { d.itemKinds = append(d.itemKinds, k...) }
func (d *Decl) ProtocolError(e ...ProtocolError) { d.protocolErrors = append(d.protocolErrors, e...) }

func (d *Decl) Module() string          { return d.module }
func (d *Decl) Keys() []Key             { return d.keys }
func (d *Decl) Codes() []Code           { return d.codes }
func (d *Decl) Ops() []Op               { return d.ops }
func (d *Decl) Tools() []Tool           { return d.tools }
func (d *Decl) Commands() []Command     { return d.commands }
func (d *Decl) Nouns() []Noun           { return d.nouns }
func (d *Decl) Tables() []string        { return d.tables }
func (d *Decl) Migrations() []Migration { return d.migrations }
func (d *Decl) Limits() []Limit         { return d.limits }
func (d *Decl) HookEvents() []HookEvent { return d.hooks }
func (d *Decl) Formats() []Format       { return d.formats }
func (d *Decl) Converters() []Converter { return d.converters }

func (d *Decl) ChangeKinds() []ChangeKind                    { return d.changeKinds }
func (d *Decl) ServiceKinds() []ServiceKind                  { return d.serviceKinds }
func (d *Decl) VersionKinds() []VersionKind                  { return d.versionKinds }
func (d *Decl) DeliveryWays() []DeliveryWay                  { return d.deliveryWays }
func (d *Decl) Capabilities() []Capability                   { return d.capabilities }
func (d *Decl) ProtocolTypes() []ProtocolType                { return d.protocolTypes }
func (d *Decl) ItemKinds() []ItemKind                        { return d.itemKinds }
func (d *Decl) ProtocolErrors() []ProtocolError              { return d.protocolErrors }
func (d *Decl) ExtensionCapabilities() []ExtensionCapability { return d.extensionCapabilities }
func (d *Decl) Patterns() []Pattern                          { return d.patterns }

// A shape is what the names of a kind of declaration look like, and the words
// for it; the zero shape takes any name.
type shape struct {
	form *regexp.Regexp
	says string
}

var (
	keyName  = shape{regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`), "a dotted lowercase name"}
	wordName = shape{regexp.MustCompile(`^[a-z][a-z0-9_]*$`), "a lowercase name"}
	cmdName  = shape{regexp.MustCompile(`^[a-z][a-z0-9-]*( [a-z][a-z0-9-]*)*$`), "lowercase words"}
	hookName = shape{regexp.MustCompile(`^([A-Z][a-z]+)+$`), "a name as Claude Code writes its hook events"}
)

// registries are the kinds of declaration, in the order Check reads them in
// each module: what a problem calls a member, the shape of its name, the
// members, their names, and the check a member has beside that, or nil. The
// groups of commands and the converters are not among them: nothing of a
// group is checked here, and checkFormats checks the converters with the formats.
//
// A new kind takes its type, a field and two methods of Decl, a line here and a
// row in the gate (tools/gate/registries.go). The gate sees that each member is
// given to a Decl, and used where the kind has a use beside being declared;
// tools, commands, limits, formats, kinds of service, delivery ways,
// capabilities, extension capabilities, the parts of the contract with extensions
// and patterns have none.
var registries = []registry{
	members("settings key", keyName, (*Decl).Keys, Key.Name, nil),
	members("event code", wordName, (*Decl).Codes, Code.Name, nil),
	members("operation", wordName, (*Decl).Ops, func(o Op) string { return o.Name }, (*checker).op),
	members("tool", wordName, (*Decl).Tools, func(t Tool) string { return t.Name }, (*checker).tool),
	members("command", cmdName, (*Decl).Commands, func(c Command) string { return c.Name }, (*checker).command),
	members("table", shape{}, (*Decl).Tables, func(name string) string { return name }, nil),
	(*checker).migrations,
	members("limit", shape{}, (*Decl).Limits, func(l Limit) string { return l.Name }, nil),
	members("hook event", hookName, (*Decl).HookEvents, func(h HookEvent) string { return h.Name }, (*checker).hookEvent),
	members("format", shape{}, (*Decl).Formats, func(f Format) string { return f.Name }, nil), // and checkFormats
	members("kind of change", wordName, (*Decl).ChangeKinds, func(k ChangeKind) string { return k.Name }, (*checker).changeKind),
	members("kind of service", wordName, (*Decl).ServiceKinds, func(k ServiceKind) string { return k.Name }, (*checker).serviceKind),
	members("kind of version", wordName, (*Decl).VersionKinds, func(k VersionKind) string { return k.Name }, (*checker).versionKind),
	members("delivery way", wordName, (*Decl).DeliveryWays, func(w DeliveryWay) string { return w.Name }, (*checker).deliveryWay),
	members("capability", wordName, (*Decl).Capabilities, func(x Capability) string { return x.Name }, (*checker).capability),
	members("extension capability", wordName, (*Decl).ExtensionCapabilities, func(x ExtensionCapability) string { return x.Name }, (*checker).extensionCapability),
	members("protocol type", wordName, (*Decl).ProtocolTypes, func(t ProtocolType) string { return t.Name }, (*checker).protocolType),
	members("item kind", wordName, (*Decl).ItemKinds, func(k ItemKind) string { return k.Name }, (*checker).itemKind),
	members("protocol error", wordName, (*Decl).ProtocolErrors, func(e ProtocolError) string { return e.Name }, (*checker).protocolError),
	members("pattern", wordName, (*Decl).Patterns, func(p Pattern) string { return p.Name }, (*checker).pattern),
}

// registry checks one kind of declaration of a module.
type registry func(c *checker, d *Decl)

// members is the registry of a kind whose members have names: each is declared
// once in the program and has its shape.
func members[T any](what string, names shape, of func(*Decl) []T, name func(T) string, own func(*checker, T)) registry {
	return func(c *checker, d *Decl) {
		for _, m := range of(d) {
			n := name(m)
			c.claim(what, n, d.module)
			if names.form != nil && !names.form.MatchString(n) {
				c.bad("%s %q: not %s", what, n, names.says)
			}
			if own != nil {
				own(c, m)
			}
		}
	}
}

// checker is one run of Check: the problems so far, the module that declared
// each name of each kind, the declared operations with their kinds, the
// commands, and the names of the patterns.
type checker struct {
	errs     []error
	owners   map[string]map[string]string
	ops      map[string]OpKind
	commands map[string]Command
	patterns map[string]bool
}

func (c *checker) bad(format string, a ...any) { c.errs = append(c.errs, fmt.Errorf(format, a...)) }

func (c *checker) claim(what, name, module string) {
	if c.owners[what] == nil {
		c.owners[what] = map[string]string{}
	}
	if first, ok := c.owners[what][name]; ok {
		c.bad("%s %q is declared by %s and %s", what, name, first, module)
		return
	}
	c.owners[what][name] = module
}

// Check returns every problem of a set of modules' declarations: a name
// declared twice (in one module or across modules), a module declared twice,
// a name of the wrong shape, a tool or command calling an undeclared
// operation, a tool off the rule for its name (toolName), a tool description
// that is not one sentence, a tool without a group, migration versions that do not rise 1, 2, 3 and so on, a kind of change
// that does not say all of itself, a hook event
// or kind of service whose description is not one sentence, a delivery way, capability or pattern
// that does not say all of itself, and a long-kept format or a converter that checkFormats refuses.
func Check(decls ...*Decl) []error {
	c := &checker{owners: map[string]map[string]string{}, ops: map[string]OpKind{}, commands: map[string]Command{},
		patterns: map[string]bool{}}
	for _, d := range decls {
		c.claim("module", d.module, d.module)
		for _, p := range d.patterns {
			c.patterns[p.Name] = true
		}
		for _, cmd := range d.commands {
			c.commands[cmd.Name] = cmd
		}
		for _, o := range d.ops {
			c.ops[o.Name] = o.Kind
		}
	}
	for _, d := range decls {
		for _, check := range registries {
			check(c, d)
		}
	}
	checkFormats(decls, c.bad)
	return c.errs
}

func (c *checker) op(o Op) {
	if o.Kind < Query || o.Kind > ToolCall {
		c.bad("operation %q: no kind", o.Name)
	}
	if o.Unattended && o.Kind != Action {
		c.bad("operation %q: only an action can be called without a terminal", o.Name)
	}
}

func (c *checker) tool(t Tool) {
	kind, declared := c.ops[t.Op]
	if !declared {
		c.bad("tool %q: operation %q is not declared", t.Name, t.Op)
	}
	if kind == Change && t.EntryOnly == t.OwnOnly {
		c.bad("tool %q: a tool of the change operation %q must be entry-only, or answer only what its session asked for", t.Name, t.Op)
	}
	if !oneSentence(t.Description) {
		c.bad("tool %q: the description must be one sentence starting with a capital letter", t.Name)
	}
	c.toolName(t)
	if !wordName.form.MatchString(t.Group) {
		c.bad("tool %q: no group, or a group that is not a lowercase name", t.Name)
	}
}

func (c *checker) command(cmd Command) {
	if _, declared := c.ops[cmd.Op]; cmd.Op != "" && !declared {
		c.bad("command %q: operation %q is not declared", cmd.Name, cmd.Op)
	}
	checkFlags(cmd, c.bad)
	if cmd.JSON != nil {
		if f, err := cmd.Form(); err != nil {
			c.bad("%v", err)
		} else if cmd.Shaped() {
			if cmd.Op != "" && !cmd.OfChange() {
				c.claim("the public form of the operation", cmd.Op, "nestbox "+cmd.Name)
			}
			if cmd.List != nil && !cmd.TextOfReply {
				for _, path := range cmd.checkText(f) {
					c.bad("command %q: its table reads %q, which its answer does not have", cmd.Name, path)
				}
			}
		}
	}
}

func (c *checker) hookEvent(h HookEvent) {
	if !oneSentence(h.Doc) {
		c.bad("hook event %q: the description must be one sentence starting with a capital letter", h.Name)
	}
}

func (c *checker) serviceKind(k ServiceKind) {
	if !oneSentence(k.Doc) {
		c.bad("kind of service %q: the description must be one sentence starting with a capital letter", k.Name)
	}
}

func (c *checker) migrations(d *Decl) {
	for i, m := range d.migrations {
		if m.Version != i+1 {
			c.bad("%s: migration versions must rise from 1 by one", d.module)
			break
		}
	}
}

// builtinFlags are the options the command line gives every command or list
// itself; a module declares none of them (--limit only where it declares no
// list, since a list takes it from the command line).
var builtinFlags = []string{"json", "verbose", "fields", "q", "limit", "plain", "help", "h"}

func checkFlags(c Command, bad func(string, ...any)) {
	if c.Kind != CommandInternal {
		if len(c.Examples) == 0 {
			bad("command %q: help needs at least one example", c.Name)
		}
		for _, e := range c.Examples {
			if !strings.HasPrefix(e.Line+" ", "nestbox "+c.Name+" ") {
				bad("command %q: example %q does not start with the command", c.Name, e.Line)
			}
			if !oneSentence(e.Doc) {
				bad("command %q: the description of example %q must be one sentence starting with a capital letter", c.Name, e.Line)
			}
		}
	}
	if c.Details != "" {
		for _, p := range strings.Split(c.Details, "\n\n") {
			if p != strings.TrimSpace(p) || strings.Contains(p, "\n") || !strings.HasSuffix(p, ".") {
				bad("command %q: a paragraph of the details must be one line that ends in a full stop: %q", c.Name, p)
			}
		}
	}
	for _, f := range c.Flags {
		for _, b := range builtinFlags {
			if f.Name == b && !(b == "limit" && c.List == nil) {
				bad("command %q: option --%s is the command line's own", c.Name, f.Name)
			}
		}
		if f.Short && len(f.Name) != 1 {
			bad("command %q: short option %q is not one letter", c.Name, f.Name)
		}
	}
	if w := c.WholeWith; w != "" && !strings.Contains(c.Synopsis, "<"+w+">") {
		bad("command %q: it is whole with <%s>, which its synopsis does not have", c.Name, w)
	}
	if l := c.List; l != nil {
		if len(l.Columns) == 0 {
			bad("command %q: a list needs columns", c.Name)
		}
		if l.Limit < 0 || l.Limit > 0 && l.Rows == "" {
			bad("command %q: a list with a default limit needs a member of the reply that holds its rows", c.Name)
		}
		for _, w := range l.CutWith {
			if !slices.ContainsFunc(c.Flags, func(f Flag) bool { return f.Name == w }) {
				bad("command %q: a list is cut with option --%s, which the command does not declare", c.Name, w)
			}
		}
		for _, col := range l.Columns {
			if col.Head == "" || col.Field == "" {
				bad("command %q: a column needs a heading and a field", c.Name)
			}
		}
		if l.HasFull() && !slices.ContainsFunc(c.Flags, func(f Flag) bool { return f.Short && f.Name == "v" }) {
			bad("command %q: a list with a column of its full text declares the option -v", c.Name)
		}
	}
}

func oneSentence(s string) bool {
	if s == "" || s[0] < 'A' || s[0] > 'Z' || !strings.HasSuffix(s, ".") {
		return false
	}
	inner := strings.TrimSuffix(s, ".")
	return !strings.Contains(inner, ". ") && !strings.Contains(inner, "? ") && !strings.Contains(inner, "! ")
}

func (s Scope) String() string {
	return name(int(s), "host", "folder", "entry", "rules")
}

// String gives the reference's confirmation column: C or A.
func (c Confirm) String() string { return name(int(c), "C", "A") }

// String gives the reference's suffix: now (none), r, s or i.
func (e Effect) String() string { return name(int(e), "now", "r", "s", "i") }

func (k EventKind) String() string { return name(int(k), "action", "record") }

func (k OpKind) String() string {
	return name(int(k), "query", "read", "action", "change", "hook", "tool")
}

func (c Class) String() string { return name(int(c), "tool", "hook", "terminal", "other") }

func (c ToolConfirm) String() string { return name(int(c)+1, "none", "propose", "asks") }

func (k CommandKind) String() string {
	return name(int(k), "query", "read", "action", "change", "confirm", "install", "internal")
}

// name returns names[i-1], or a placeholder for a value out of range.
func name(i int, names ...string) string {
	if i < 1 || i > len(names) {
		return fmt.Sprintf("unknown(%d)", i)
	}
	return names[i-1]
}
