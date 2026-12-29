package main

import (
	"strings"
	"testing"
)

// stubPackages are small stand-ins for the program's declaration packages,
// with the shapes the definitions and logging steps read.
var stubPackages = map[string]string{
	"go/go.mod": fixtureGoMod,
	"go/internal/decl/decl.go": `package decl

type EventKind int

const (
	ActionEvent EventKind = iota + 1
	InfoEvent
	RecordEvent
)

type OpKind int

const (
	Query OpKind = iota + 1
	Change
)

type Key interface{}

type Code interface{}

type Op struct {
	Name string
	Kind OpKind
}

type Tool struct{ Name, Description, Op string }

type Command struct{ Name, Op string }

type Migration struct {
	Version int
	SQL     string
}

type Limit struct{ Name, Text string }

type Format struct{ Name, Label string }

type HookEvent struct{ Name, Doc string }

type ServiceKind struct{ Name, Doc string }

type ChangeKind struct{ Name, Doc, Reserved string }

type VersionKind struct{ Name, Doc, Program, Back string }

type DeliveryWay struct{ Name, Doc, Label, Statement string }

type Capability struct{ Name, Doc string }

type ExtensionCapability struct{ Name, Doc string }

type ProtocolType struct{ Name, Doc string }

type ItemKind struct{ Name, Doc string }

type ProtocolError struct{ Name, Doc string }

type Pattern struct {
	Name, Doc    string
	Texts, Words []string
	In           string
}

const (
	HookStop  = "Stop"
	HookStart = "SessionStart"
	HookAsk   = "Notification"
)

type Decl struct{}

func (d *Decl) Key(k ...Key)             {}
func (d *Decl) Code(c ...Code)           {}
func (d *Decl) Table(names ...string)    {}
func (d *Decl) Migration(m ...Migration) {}
func (d *Decl) Op(o ...Op)               {}
func (d *Decl) Tool(t ...Tool)           {}
func (d *Decl) Command(c ...Command)     {}
func (d *Decl) Limit(l ...Limit)         {}
func (d *Decl) Format(f ...Format)       {}
func (d *Decl) HookEvent(h ...HookEvent) {}

func (d *Decl) ServiceKind(k ...ServiceKind) {}
func (d *Decl) ChangeKind(k ...ChangeKind)   {}
func (d *Decl) VersionKind(k ...VersionKind) {}
func (d *Decl) DeliveryWay(w ...DeliveryWay) {}
func (d *Decl) Capability(c ...Capability)   {}
func (d *Decl) Pattern(p ...Pattern)         {}

func (d *Decl) ExtensionCapability(x ...ExtensionCapability) {}
func (d *Decl) ProtocolType(t ...ProtocolType)               {}
func (d *Decl) ItemKind(k ...ItemKind)                       {}
func (d *Decl) ProtocolError(e ...ProtocolError)             {}
`,
	"go/internal/settings/settings.go": `package settings

type Set struct{}

type Option func()

type Key[T any] struct{ v T }

func (k *Key[T]) Get(*Set) T                           { return k.v }
func (k *Key[T]) For(*Set, string) T                   { return k.v }
func (k *Key[T]) DefaultFrom(string, func() T) *Key[T] { return k }
func (k *Key[T]) decode(any) T                         { return k.v }

func Duration(name, def string, opts ...Option) *Key[int]   { return &Key[int]{} }
func Table[T any](name string, def T, opts ...Option) *Key[T] { return &Key[T]{} }
func Doc(string) Option                                     { return nil }
func Reserved(string) Option                                { return nil }

// Its own key, read through another method while parsing.
var schemaKey = Duration("rules.schema", "1", Doc("The format version."))

func parse(raw any) int { return schemaKey.decode(raw) }

// Keys is the package's own keys, for the registry.
func Keys() []*Key[int] { return []*Key[int]{schemaKey} }
`,
	"go/internal/events/events.go": `package events

import "nestbox/internal/decl"

const (
	Action = decl.ActionEvent
	Info   = decl.InfoEvent
	Record = decl.RecordEvent
)

type Code struct{}

type Option func()

func Define(name string, kind decl.EventKind, opts ...Option) *Code { return &Code{} }
func Doc(string) Option                                            { return nil }
func Shared() Option                                               { return nil }

type Store struct{}

func (s *Store) Emit(c *Code, what string) {}

var CodeRefused = Define("change_refused", Record, Doc("A change was refused."), Shared())

var shared = []*Code{CodeRefused}

func Declare(d *decl.Decl) {
	for _, c := range shared {
		d.Code(c)
	}
}
`,
	"go/internal/core/core.go": `package core

import (
	"nestbox/internal/decl"
	"nestbox/internal/events"
)

// The core emits through its own method, which counts as emitting.
type Warden struct{ st *events.Store }

func (w *Warden) Emit(c *events.Code, what string) { w.st.Emit(c, what) }

var codeKeeper = events.Define("keeper_unresponsive", events.Action, events.Doc("The keeper does not answer."))

func Declare(d *decl.Decl) { d.Code(codeKeeper) }

func check(w *Warden) { w.Emit(codeKeeper, "x") }

func (w *Warden) Handle(op string, fn func()) {}

type ChangeKind struct{ Name string }

func (w *Warden) Register(k ChangeKind) {}

func OnSignal(event string, fn func()) {}

func OnHandSignal(event string, fn func()) {}
`,
	"go/internal/core/change/change.go": `package change

import (
	"nestbox/internal/decl"
	"nestbox/internal/events"
)

// A core sub-package emits through its host's method, which counts too.
type Host interface{ Emit(c *events.Code, what string) }

var CodeStalled = events.Define("change_apply_stalled", events.Action, events.Doc("A change failed to apply."))

func Declare(d *decl.Decl) { d.Code(CodeStalled) }

func fail(h Host) { h.Emit(CodeStalled, "x") }
`,
	"go/internal/plugin/plugin.go": `package plugin

import (
	"nestbox/internal/core"
	"nestbox/internal/decl"
)

var hookEvents = []decl.HookEvent{
	{Name: decl.HookStop, Doc: "A turn ended."},
	{Name: decl.HookStart, Doc: "A session starts."},
	{Name: decl.HookAsk, Doc: "A question waits."},
}

func Declare(d *decl.Decl) { d.HookEvent(hookEvents...) }

// Subscribing to each declared one is a use of none of them.
func start() {
	for _, h := range hookEvents {
		core.OnSignal(h.Name, nil)
	}
}
`,
	"go/internal/logx/logx.go": `package logx

type Logger struct{}

func (l *Logger) Info(op, msg string, args ...any)                    {}
func (l *Logger) Warn(op, code, msg string, args ...any)              {}
func (l *Logger) WarnErr(op string, err error, msg string, args ...any) {}

func Code(err error, code string) error { return err }

type Level int

const (
	Debug Level = iota + 1
	Info
	Warn
	Error
)

type Record struct {
	Level Level
	Op    string
	Msg   string
	Code  string
}
`,
}

// cleanModule is a feature module that declares one of everything and uses
// each as the rules ask.
const cleanModule = `package folders

import (
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/settings"
)

var (
	keyMissing = settings.Duration("folders.missing_check", "60s", settings.Doc("Check interval of a missing path."))
	keyName    = settings.Table("machine_name", "", settings.Doc("The machine's name.")).DefaultFrom("hostname", nil)
	keyRuns    = settings.Duration("runs.timeout", "10m", settings.Reserved("no one-shot runs"), settings.Doc("Run cap."))
	codeMissing = events.Define("folder_missing", events.Action, events.Doc("A folder's path is gone."))
)

var migrations = []decl.Migration{
	{Version: 1, SQL: "CREATE TABLE folders_names (short TEXT PRIMARY KEY)"},
	{Version: 2, SQL: "CREATE TABLE folders_names_next (short TEXT); DROP TABLE folders_names; ALTER TABLE folders_names_next RENAME TO folders_names"},
	{Version: 3, SQL: "CREATE TABLE folders_passing (short TEXT)"},
	{Version: 4, SQL: "DROP TABLE folders_passing"},
}

func Declare(d *decl.Decl) {
	d.Table("folders_names")
	d.Migration(migrations...)
	d.Key(keyMissing, keyName, keyRuns)
	d.Code(codeMissing)
	d.Op(ops...)
	d.Op(decl.Op{Name: "folder_list", Kind: decl.Query})
	d.Tool(tools...)
	for _, c := range commands {
		d.Command(c)
	}
	d.Limit(limitSlow)
	d.Limit(limits...)
	d.Limit([]decl.Limit{{Name: "at_once"}}...)
	d.Format(format())
	d.Op(opShow)
}

var limitSlow = decl.Limit{Name: "slow_disk"}

// A list may name a value that stands on its own.
var limitNamed = decl.Limit{Name: "named_limit"}

var limits = []decl.Limit{limitNamed, {Name: "listed_limit"}}

var opShow = decl.Op{Name: "folder_show", Kind: decl.Query}

// What finds nothing answers with a value that declares nothing.
func find(name string) (decl.Limit, bool) {
	for _, l := range limits {
		if l.Name == name {
			return l, true
		}
	}
	return decl.Limit{}, false
}

func format() decl.Format { return decl.Format{Name: "folder_list"} }

const opAdd = "folder_add"

var ops = []decl.Op{{Name: opAdd, Kind: decl.Query}, {Name: "folder_key", Kind: decl.Query}, {Name: "folder_value", Kind: decl.Query}}

var signals = []string{decl.HookStart, decl.HookAsk}

// Handlers are registered at once or through a function of the module's own;
// signals by their constants or over a list of them.
func start(w *core.Warden) {
	w.Handle("folder_list", nil)
	handle(w, "add", opAdd)
	w.Handle(opShow.Name, nil)
	for op := range byOp {
		propose(w, op)
	}
	for _, op := range byOp {
		propose(w, op)
	}
	core.OnSignal(decl.HookStop, nil)
	for _, ev := range signals {
		core.OnHandSignal(ev, nil)
	}
}

func handle(w *core.Warden, kind, op string) { w.Handle(op, nil) }

// Through two functions, over the keys and the values of a map.
var byOp = map[string]string{"folder_key": "folder_value"}

func propose(w *core.Warden, op string) { handle(w, "change", op) }

var tools = []decl.Tool{{Name: "add_folder", Description: "Add a folder to the list.", Op: "folder_add"}}

var commands = []decl.Command{{Name: "add", Op: "folder_add"}, {Name: "version"}}

func check(s *settings.Set, st *events.Store) {
	_ = keyMissing.Get(s)
	_ = keyName.For(s, "web")
	st.Emit(codeMissing, "gone")
	st.Emit(events.CodeRefused, "refused")
}
`

func withStubs(files map[string]string) map[string]string {
	all := map[string]string{}
	for k, v := range stubPackages {
		all[k] = v
	}
	for k, v := range files {
		all[k] = v
	}
	return all
}

func definitionProblems(t *testing.T, files map[string]string) []string {
	t.Helper()
	e := fixture(t, withStubs(files))
	tm, err := loadTyped(e)
	if err != nil {
		t.Fatal(err)
	}
	problems, _ := checkDefinitions(e, tm)
	return problems
}

func wantProblem(t *testing.T, problems []string, parts ...string) {
	t.Helper()
	for _, p := range problems {
		all := true
		for _, part := range parts {
			all = all && strings.Contains(p, part)
		}
		if all {
			return
		}
	}
	t.Errorf("no problem containing %q in:\n  %s", parts, strings.Join(problems, "\n  "))
}

func count(problems []string, part string) int {
	n := 0
	for _, p := range problems {
		if strings.Contains(p, part) {
			n++
		}
	}
	return n
}

func TestDefinitionsOfACleanModulePass(t *testing.T) {
	if p := definitionProblems(t, map[string]string{"go/internal/folders/folders.go": cleanModule}); len(p) > 0 {
		t.Errorf("problems on a clean module:\n  %s", strings.Join(p, "\n  "))
	}
}

func TestDefinitionsStepFindsPlantedViolations(t *testing.T) {
	problems := definitionProblems(t, map[string]string{
		"go/internal/folders/folders.go": cleanModule,
		"go/internal/online/online.go": `package online

import (
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/logx/bus"
	"nestbox/internal/settings"
)

var (
	keyAgain    = settings.Duration("folders.missing_check", "60s", settings.Doc("Declared a second time."))
	keyUnread   = settings.Duration("online.restart_after", "180s", settings.Doc("Never read."))
	keyBadName  = settings.Duration("Online.Probe", "60s", settings.Doc("A bad name."))
	keyNoDoc    = settings.Duration("online.probe_interval", "60s")
	keyReserved = settings.Duration("online.later", "1s", settings.Reserved("later"), settings.Doc("Not allowed."))
	keyTestOnly = settings.Duration("online.recovery_grace", "60s", settings.Doc("Read only by a test."))
	keyLinux    = settings.Duration("online.down_event_after", "15m", settings.Doc("Read in a linux file."))
	name        = "online.dynamic"
	keyDynamic  = settings.Duration(name, "1s", settings.Doc("A name in a variable."))
	codeSilent  = events.Define("folder_down", events.Action, events.Doc("Never emitted."))
	codeShared  = events.Define("folder_needs_action", events.Action, events.Doc("Shared."), events.Shared())
	codeKind    = events.Define("folder_recovered", kind, events.Doc("Kind in a variable."))
	kind        = events.Info
	keyUngiven  = settings.Duration("online.ungiven", "1s", settings.Doc("Read, never given to its declaration."))
	codeUngiven = events.Define("folder_expired", events.Info, events.Doc("Emitted, never given to its declaration."))
	codeFake    = events.Define("hook_broken", events.Action, events.Doc("Passed only to a function named Emit."))
)

var migrations = []decl.Migration{
	{Version: 1, SQL: "CREATE TABLE online_runtime (short TEXT); CREATE TABLE IF NOT EXISTS online_extra (x TEXT)"},
	{Version: 2, SQL: "CREATE TABLE folders_names (short TEXT)"},
	{Version: 3, SQL: "CREATE TEMP TABLE online_temp (x TEXT); CREATE VIRTUAL TABLE IF NOT EXISTS online_fts USING fts5(x);" +
		" ALTER TABLE online_runtime RENAME TO online_renamed; CREATE TABLE main.online_schema (x TEXT)"},
	{Version: 4, SQL: "CREATE TABLE online_again (x TEXT); ALTER TABLE online_again RENAME TO online_renamed; CREATE TABLE online_again (x TEXT)"},
	{Version: 5, SQL: "CREATE TABLE online_dropped (x TEXT)"},
	{Version: 6, SQL: "DROP TABLE IF EXISTS online_dropped"},
}

func Declare(d *decl.Decl) {
	d.Table("online_runtime", "online_ghost", "online_dropped", "folders_names", "Bad-Table")
	d.Migration(migrations...)
	d.Key(keyAgain, keyUnread, keyBadName, keyNoDoc, keyReserved, keyTestOnly, keyLinux, keyDynamic)
	d.Code(codeSilent, codeShared, codeKind, codeFake)
	d.Op(ops...)
	d.Tool(tools...)
	d.Command(commands...)
	d.Limit(decl.Limit{Name: "Bad Limit"}, decl.Limit{Name: "slow_disk"})
	d.Format(decl.Format{Label: "nameless"})
	d.Limit(decl.Limit{})
	local := decl.Limit{Name: "in_a_local"}
	d.Limit(local)
	d.Limit(returned())
	d.HookEvent(decl.HookEvent{Name: "Stop", Doc: "Again."}, decl.HookEvent{Name: "Unheard", Doc: "Never subscribed to."},
		decl.HookEvent{Name: "bad_name", Doc: "Not Claude Code's."}, decl.HookEvent{Name: "Undescribed"})
	d.ServiceKind(decl.ServiceKind{Name: "folder", Doc: "A folder's."}, decl.ServiceKind{Name: "folder", Doc: "Again."},
		decl.ServiceKind{Name: "One-shot", Doc: "A run's."}, decl.ServiceKind{Name: "stream"})
	d.ChangeKind(decl.ChangeKind{Name: "leaf_add", Doc: "Adds a leaf."}, decl.ChangeKind{Name: "leaf_cut", Doc: "Cuts one."},
		decl.ChangeKind{Name: "leaf_dry"}, decl.ChangeKind{Name: "run", Doc: "Runs.", Reserved: "no"}, decl.ChangeKind{Name: "leaf_later", Doc: "Later.", Reserved: "no"})
	d.Op(decl.Op{Name: "leaf_add", Kind: decl.Change})
	d.Command(decl.Command{Name: "leaf cut", Op: "leaf_cut"})
	d.VersionKind(decl.VersionKind{Name: "tool", Doc: "A site's.", Program: "Tool", Back: "The one before."},
		decl.VersionKind{Name: "tool", Doc: "Again.", Program: "Tool", Back: "The one before."}, decl.VersionKind{Name: "Part"})
	d.DeliveryWay(ways...)
	d.ExtensionCapability(decl.ExtensionCapability{Name: "page", Doc: "A page."}, decl.ExtensionCapability{Name: "page", Doc: "Again."},
		decl.ExtensionCapability{Name: "fetch"})
	d.ProtocolType(decl.ProtocolType{Name: "ack", Doc: "An end."}, decl.ProtocolType{Name: "ack", Doc: "Again."})
	d.ItemKind(decl.ItemKind{Name: "reply"})
	d.ProtocolError(decl.ProtocolError{Name: "Too Large", Doc: "It is."})
}

var askLost = decl.ExtensionCapability{Name: "ask_lost", Doc: "Never given."}

var ways = []decl.DeliveryWay{
	{Name: "at_once", Doc: "At once.", Label: "At once", Statement: "They come in."},
	{Name: "at_once", Doc: "Again.", Label: "At once", Statement: "They come in."},
	{Name: "Next turn", Doc: "Later.", Label: "Next turn", Statement: "They come in."},
	{Name: "mute"},
}

var wayLost = decl.DeliveryWay{Name: "way_lost", Doc: "Never given.", Label: "Lost", Statement: "They stay."}

var versionLost = decl.VersionKind{Name: "version_lost", Doc: "Never given.", Program: "Lost", Back: "Nothing."}

var changeLost = decl.ChangeKind{Name: "change_lost", Doc: "Never given."}

func registers(w *core.Warden, name string) {
	w.Register(core.ChangeKind{Name: "leaf_add"})
	w.Register(core.ChangeKind{Name: "leaf_dry"})
	w.Register(core.ChangeKind{Name: "leaf_gone"})
	w.Register(core.ChangeKind{Name: name})
}

var kindLost = decl.ServiceKind{Name: "kind_lost", Doc: "Never given."}

var lost = []decl.HookEvent{{Name: "Lost", Doc: "Never given."}}

var limitLost = decl.Limit{Name: "never_given"}

var limitReturned = decl.Limit{Name: "returned_variable"}

func returned() decl.Limit { return limitReturned }

var opLost = decl.Op{Name: "op_lost", Kind: decl.Query}

var toolLost = decl.Tool{Name: "tool_lost", Description: "Do something.", Op: "folder_add"}

var formatLost = decl.Format{Name: "format_lost"}

// Handle is not the core's, and neither is bus.OnSignal.
func Handle(op string, fn func()) {}

type other struct{ Name string }

func signals(w *core.Warden, table map[string]string) {
	core.OnSignal("Stpo", nil)
	core.OnSignal("Undescribed", nil)
	core.OnSignal("Lost", nil)
	for _, ev := range []string{"SessionStart", "Sessionend"} {
		core.OnHandSignal(ev, nil)
	}
	for _, ev := range table {
		core.OnSignal(ev, nil)
	}
	w.Handle("not_declared", nil)
	handle(w, "handed_on")
	Handle("plant_change", nil)
	bus.OnSignal("Elsewhere", nil)
	core.OnSignal(limitLost.Name, nil)
	core.OnSignal(other{}.Name, nil)
	for _, ev := range []string{"Listed"} {
		subscribe(ev)
	}
	for ev := range map[string]int{"Mapped": 1} {
		twice(ev)
	}
	twice("Twice")
	twice(names())
	subscribe(table["x"])
}

func names() string { return "" }

func twice(ev string) { subscribe(ev) }

func subscribe(ev string) { core.OnHandSignal(ev, nil) }

func handle(w *core.Warden, op string) { w.Handle(op, nil) }

// Emit is not the events store's: what it is given is not emitted.
func Emit(...any) {}

var ops = []decl.Op{{Name: "folder_add", Kind: decl.Query}, {Name: "restart"}, {Name: name, Kind: decl.Query},
	{Name: "plant_op", Kind: 0}, {Name: "plant_change", Kind: decl.Change}}

var tools = []decl.Tool{
	{Name: "folder_restart", Description: "restart a folder. Then wait.", Op: "restart"},
	{Name: "list_things", Description: "Lists things? Then more.", Op: "restart"},
	{Name: "probe", Description: "Probe the network.", Op: "not_declared"},
	{Name: "Bad-Tool", Description: "Do something.", Op: "restart"},
}

var commands = []decl.Command{{Name: "Restart Now", Op: "restart"}, {Name: "probe", Op: "missing_op"}}

func use(s *settings.Set, st *events.Store) {
	local := settings.Duration("online.local", "1s", settings.Doc("Declared in a function."))
	_ = local.Get(s)
	_ = keyAgain.Get(s)
	_ = keyBadName.Get(s)
	_ = keyNoDoc.Get(s)
	_ = keyDynamic.Get(s)
	st.Emit(codeShared, "x")
	st.Emit(codeKind, "x")
	_ = keyUngiven.Get(s)
	st.Emit(codeUngiven, "x")
	Emit(codeFake)
}
`,
		"go/internal/online/online_linux.go": `package online

import "nestbox/internal/settings"

func linuxOnly(s *settings.Set) { _ = keyLinux.Get(s) }
`,
		"go/internal/online/online_test.go": `package online

import (
	"testing"

	"nestbox/internal/settings"
)

func TestRead(t *testing.T) { _ = keyTestOnly.Get(&settings.Set{}) }
`,
		"go/internal/logx/bus/bus.go": "package bus\n\nfunc OnSignal(event string, fn func()) {}\n",
		// The test support declares and handles its own; what it subscribes to
		// is no use of what the program declares.
		"go/internal/coretest/sample.go": `package coretest

import (
	"nestbox/internal/core"
	"nestbox/internal/decl"
)

func declare(d *decl.Decl) { d.Op(decl.Op{Name: "sample_get", Kind: decl.Query}) }

func start(w *core.Warden, events []string) {
	w.Handle("sample_get", nil)
	core.OnSignal("Unheard", nil)
	for _, ev := range events {
		core.OnSignal(ev, nil)
	}
}
`,
		"go/internal/events/own.go": `package events

var codeOwn = Define("state_restored", Action, Doc("Not shared."))

func emitOwn(s *Store) { s.Emit(codeOwn, "x") }
`,
	})
	for _, want := range [][]string{
		{"online.go", `settings key "folders.missing_check" is declared again`},
		{"online.go", `settings key "online.restart_after" is never read`},
		{"online.go", `settings key "online.recovery_grace" is never read`},
		{"online.go", `"Online.Probe" is not a dotted lowercase name`},
		{"online.go", `"online.probe_interval" has no Doc`},
		{"online.go", `"online.later" is marked reserved`},
		{"online.go", "the settings key's name is not a constant"},
		{"online.go", "settings key declared outside a package-level variable"},
		{"online.go", `event code "folder_down" is never passed to the events store's or the core's Emit`},
		{"online.go", `"folder_needs_action" is marked shared`},
		{"online.go", `event code "folder_recovered": the kind is not a constant`},
		{"own.go", `"state_restored" is defined in the events package without being marked shared`},
		{"online.go", `operation "folder_add" is declared again`},
		{"online.go", `operation "restart": no constant kind`},
		{"online.go", "the operation's name is not a constant"},
		{"online.go", `tool "folder_restart": the description must be one sentence`},
		{"online.go", `tool "probe" calls operation "not_declared", which is not declared`},
		{"online.go", `tool "Bad-Tool" is not a lowercase name`},
		{"online.go", `command "Restart Now" is not lowercase words`},
		{"online.go", `command "probe" calls operation "missing_op"`},
		{"online.go", `table "online_ghost" is declared, and no migration`},
		{"online.go", `table "online_dropped" is declared, and no migration`},
		{"online.go", `creates table "online_extra"`, "does not declare it"},
		{`table "folders_names" is created by the migrations of more than one package`},
		{"online.go", `table "folders_names" is declared again`},
		{"online.go", `table "Bad-Table" is not a lowercase name`},
		{"online.go", `settings key "online.ungiven" is never given to its declaration with Decl.Key`},
		{"online.go", `event code "folder_expired" is never given to its declaration with Decl.Code`},
		{"online.go", `event code "hook_broken" is never passed to the events store's or the core's Emit`},
		{"online.go", `operation "plant_op": the kind 0 is none of the declared operation kinds`},
		{"online.go", `tool "list_things": the description must be one sentence`},
		{"online.go", `creates table "online_temp"`, "does not declare it"},
		{"online.go", `creates table "online_fts"`, "does not declare it"},
		{"online.go", `creates table "online_renamed"`, "does not declare it"},
		{"online.go", `creates table "online_schema"`, "does not declare it"},
		{"online.go", `creates table "online_again"`, "does not declare it"},
		{"online.go", `operation "plant_change" has no handler outside the tests`},
		{"online.go", `operation "not_declared" is used, and is not declared`},
		{"online.go", `operation "handed_on" is used, and is not declared`},
		{"online.go", `limit "Bad Limit" is not a lowercase name`},
		{"online.go", `limit "slow_disk" is declared again`},
		{"online.go", `limit "never_given" is never given to its declaration with Decl.Limit`},
		{"online.go", "format without a name"},
		{`hook event "Stop" is declared again`},
		{"online.go", `hook event "Unheard" is never subscribed to with OnSignal or OnHandSignal`},
		{"online.go", `hook event "bad_name" is not a name as Claude Code writes its hook events`},
		{"online.go", `hook event "Undescribed" has no Doc`},
		{"online.go", `hook event "Lost" is never given to its declaration with Decl.HookEvent`},
		{"online.go", `kind of service "folder" is declared again`},
		{"online.go", `kind of service "One-shot" is not a lowercase name`},
		{"online.go", `kind of service "stream" has no Doc`},
		{"online.go", `kind of service "kind_lost" is never given to its declaration with Decl.ServiceKind`},
		{"online.go", `kind of change "leaf_cut" is never registered with Changes().Register outside the tests`},
		{"online.go", `operation "leaf_cut" has no handler outside the tests`},
		{"online.go", `operation "leaf_add" is declared again`},
		{"online.go", `kind of change "leaf_dry" has no Doc`},
		{"online.go", `kind of change "leaf_later" is marked reserved`},
		{"online.go", `kind of change "leaf_gone" is used, and is not declared`},
		{"online.go", `operation "leaf_gone" is used, and is not declared`},
		{"online.go", "the name of the kind of change given to Register is not a constant"},
		{"online.go", `kind of change "change_lost" is never given to its declaration with Decl.ChangeKind`},
		{"online.go", `kind of change "change_lost" is never registered`},
		{"online.go", `operation "change_lost" is never given to its declaration with Decl.Op`},
		{"online.go", `operation "change_lost" has no handler`},
		{"online.go", `kind of version "tool" is declared again`},
		{"online.go", `kind of version "Part" is not a lowercase name`},
		{"online.go", `kind of version "Part" has no Doc`},
		{"online.go", `kind of version "Part" has no Program`},
		{"online.go", `kind of version "Part" has no Back`},
		{"online.go", `kind of version "version_lost" is never given to its declaration with Decl.VersionKind`},
		{"online.go", `delivery way "at_once" is declared again`},
		{"online.go", `delivery way "Next turn" is not a lowercase name`},
		{"online.go", `delivery way "mute" has no Doc`},
		{"online.go", `delivery way "mute" has no Label`},
		{"online.go", `delivery way "mute" has no Statement`},
		{"online.go", `extension capability "page" is declared again`},
		{"online.go", `extension capability "fetch" has no Doc`},
		{"online.go", `extension capability "ask_lost" is never given to its declaration with Decl.ExtensionCapability`},
		{"online.go", `protocol type "ack" is declared again`},
		{"online.go", `item kind "reply" has no Doc`},
		{"online.go", `protocol error "Too Large" is not a lowercase name`},
		{"online.go", `delivery way "way_lost" is never given to its declaration with Decl.DeliveryWay`},
		{"online.go", `hook event "Stpo" is used, and is not declared`},
		{"online.go", `hook event "Sessionend" is used, and is not declared`},
		{"online.go", `hook event "Listed" is used, and is not declared`},
		{"online.go", `hook event "Mapped" is used, and is not declared`},
		{"online.go", `hook event "Twice" is used, and is not declared`},
		{"online.go", "the hook event given to twice is not a constant nor one of a list of constants"},
		{"online.go", "the hook event given to subscribe is not a constant nor one of a list of constants"},
		{"online.go", `operation "op_lost" is never given to its declaration with Decl.Op`},
		{"online.go", `tool "tool_lost" is never given to its declaration with Decl.Tool`},
		{"online.go", `format "format_lost" is never given to its declaration with Decl.Format`},
		{"online.go", `limit "in_a_local" is never given`},
		{"online.go", `limit "returned_variable" is never given`},
		{"online.go", "limit without a name"},
	} {
		wantProblem(t, problems, want...)
	}
	// A value of a map, the Name of a value of another kind and that of
	// another type are none of a declared hook event.
	if n := count(problems, "the hook event given to OnSignal is not a constant nor one of a list of constants"); n != 3 {
		t.Errorf("%d subscriptions with a name that cannot be held against the declaration, want 3:\n  %s", n, strings.Join(problems, "\n  "))
	}
	// What follows the rules is not reported: names anywhere in a problem,
	// the clean module's file as the place of a problem.
	for _, p := range problems {
		for _, clean := range []string{`"online.down_event_after"`, `"runs.timeout"`, `"rules.schema"`, `"change_refused"`,
			`"keeper_unresponsive"`, `"change_apply_stalled"`, `"folder_list"`,
			`"SessionStart"`, `"Notification"`, `"sample_get"`, `"Elsewhere"`} {
			if strings.Contains(p, clean) {
				t.Errorf("a problem reported for %s, which follows the rules: %s", clean, p)
			}
		}
		if where := strings.SplitN(p, ": ", 2)[0]; strings.Contains(where, "folders.go") || strings.Contains(where, "sample.go") {
			t.Errorf("a problem reported in the clean module: %s", p)
		}
	}
}

func TestDefinitionsStepReportsThroughTheGate(t *testing.T) {
	e := fixture(t, withStubs(map[string]string{"go/internal/folders/folders.go": strings.Replace(cleanModule,
		"_ = keyMissing.Get(s)", "", 1)}))
	var r report
	stepDefinitions(e, &r)
	wantFailure(t, &r, "folders.go", `"folders.missing_check" is never read`)
	if len(r.failures) != 1 {
		t.Errorf("failures: %q", r.failures)
	}
	if len(r.notes) != 1 || !strings.Contains(r.notes[0], "4 settings keys") || !strings.Contains(r.notes[0], "3 hook events") {
		t.Errorf("notes: %q", r.notes)
	}
}
