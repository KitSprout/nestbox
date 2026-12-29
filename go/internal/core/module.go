// Package core is the warden's skeleton and the one place where feature
// modules meet. One loop owns every piece of the warden's mutable state:
// timers, keeper messages, socket requests, hook signals, worker results and
// internal notifications are all messages to it, and each handler runs to
// completion without blocking. Slow work runs in workers, which get a value
// and return a value and touch no module state; their results come back as
// messages.
//
// A feature module registers with the core in two parts. Declare is pure and
// lists its settings keys, event codes, operations, tools, commands, tables
// and migrations; every role of the executable builds these. Start runs only
// in the warden and registers handlers, timers, subscribers and contributors.
// Modules never import each other: they meet through the core's facts,
// notifications, holds, waiting actions, launch-spec contributors and the
// confirmation service.
package core

import (
	"context"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/records"
	"nestbox/internal/core/serverholder"
	"nestbox/internal/core/socket"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// Module is one feature module of the warden.
type Module interface {
	// Name is the module's name: its declarations, its tables' prefix and
	// the owner recorded with its holds and waiting actions.
	Name() string
	// Declare lists the module's declarations. It is pure: it reads no
	// file and starts nothing, so every role can call it.
	Declare(d *decl.Decl)
	// Start registers the module's handlers, timers, subscribers and
	// contributors. It runs in the warden only, inside the loop, after the
	// database is migrated and before the first message is handled.
	Start(c Core) error
}

// Phase orders the work of different modules that falls on the same moment:
// subscribers of one notification and timers due at the same time run in
// phase order, then in the order they were registered.
type Phase int

const (
	Observe Phase = iota + 1 // read the world: process states, files, signals
	Judge                    // decide from what was observed: online, idle
	Act                      // carry out: restarts, rollouts, applies
	Report                   // tell: status, events
)

// Caller is who sent a socket request, as the warden identified it from the
// operating system; nothing the caller says about itself counts.
type Caller = socket.Caller

// EntryFolder is the short name of the host entry, whose sessions are
// the only ones that may ask for nestbox changes.
const EntryFolder = "entry"

// ServiceName is the name a folder's service registers under, which the Claude
// app shows: the host's name and the folder's short name.
func ServiceName(host, short string) string { return host + "/" + short }

// Handler answers one operation. It runs in the loop and must not block:
// slow work goes to a worker (Go), and the call is answered from the
// worker's result after Later.
type Handler func(c *Call)

// Core is what a module's Start receives. Each module gets its own handle, so
// the core knows which module holds a reason, waits for idle or writes a
// fact.
type Core interface {
	// Module is the name of the module this handle belongs to.
	Module() string
	Now() time.Time
	// Clock is the warden's clock, for the foundation packages a module
	// hands work to (a download, a run of Claude Code) that measure time.
	Clock() clock.Clock
	Log() *logx.Logger
	// Host is the host's name (its setting as read at the start),
	// Version this program's version,
	// Environment the kind of installation ("macos", "linux", ...) and
	// Layout the data location.
	Host() string
	Version() string
	Environment() string
	Layout() layout.Layout
	// KeeperPID is the keeper's process, 0 without one.
	KeeperPID() int
	// Limits lists the marked limits declared by the core and every module
	// that hold in this installation's environment (a limit tied to
	// Claude Code versions is listed too; the caller judges the version).
	Limits() []decl.Limit
	// Declarations lists every module's declarations, the core's and the
	// events package's included, for what is generated from them (the allow
	// rules of the tools, say).
	Declarations() []*decl.Decl

	// Handle registers the handler of a declared operation.
	Handle(op string, h Handler)
	// On registers a subscription: OnSignal, OnFact, OnService, OnNotify, OnKeeper,
	// OnUpdate or OnIdle. Notify sends a notification by name, handled
	// after the current message.
	On(s Subscription)
	Notify(name string, data any)
	// Exit ends the warden after the answers given leave; the keeper starts
	// it again and the services stay as they are.
	Exit()

	// At runs f at t (at once when t has passed); a module re-arms it for
	// its next due time. A time from Now is reached by the time the host is
	// awake, so a process gets the time meant for it whatever the host does; a
	// time by the calendar (clock.Calendar, a date, a time read from the
	// database) also passes while the host sleeps, and is then acted on within
	// calendarLook. A handler that asks whether something is due has to count
	// as its timer does.
	At(t time.Time, p Phase, name string, f func()) *Timer

	// Facts reads the facts more than one module needs; Publish writes one
	// this module owns, an update made by a Set helper of the facts package.
	// The first module that writes a fact owns it; a write by another is
	// logged and dropped.
	Facts() *facts.Facts
	Publish(u facts.Update)

	// Servers is how the server of a folder is asked about and ordered, whoever
	// holds it.
	Servers() *serverholder.Servers
	// Services controls the services: holds, actions waiting for
	// idle, the launch specs and messages to the keeper.
	Services() Services

	// Contribute adds one of the module's contributors: StatusPart,
	// TextPart, SpecPart, ImpactPart, SettingPart, SettingCheck, ListKeeper, KeepPart, BeforeHello,
	// SessionReader, FolderReader, DeliveryReader, TalkReader, LineTaker,
	// ModeReader, CapabilityReader, HandReader, AccountReader, LoginReader, BootReader, OnlineReader, ExtensionReader, ReportPart,
	// ReportAccounts or TokenCounter. Status, Text, Impact and SettingSays ask every contributor
	// of their kind, in the order they were added.
	Contribute(p Part)
	// Records are the readers among them, for the package records.
	Records() *records.Readers
	Status() *statusdoc.Doc
	Text(r hooktext.Request) hooktext.Piece
	Impact(folder string, kind ImpactKind) []string
	SettingSays(key, folder string) string
	// Keep hands a refused input's content to the module registered with
	// KeepPart; with none the answer says nothing was recorded.
	Keep(r Refused) KeptRef

	// Tx runs fn in one database transaction. Inside it every service of
	// the core (Emit, Resolve, the holds and waiting actions of Services,
	// Propose and the change records), the events store's own forms and a
	// Tx inside the Tx join this transaction; holds, waiting actions and
	// events take effect, and new events reach their outputs, only once it
	// commits. Work to do after the commit is added with tx.AfterCommit.
	Tx(fn func(*store.Tx) error) error
	Emit(code *events.Code, o events.Occurrence)
	Resolve(code *events.Code, folder, key string)
	Events() *events.Store

	// Settings is the reading of nestbox's settings files in force;
	// SettingsFiles reloads, edits and replaces it.
	Settings() *settings.Set
	SettingsFiles() SettingsFiles

	// Changes registers the module's kinds of nestbox change, proposes
	// changes and reads, withdraws and prunes their records.
	Changes() Changes

	// ReplaySignal hands a hook signal read from the spool to the
	// subscribers of its event, placed by its recorded ancestors and checked
	// against the ids already taken, as a live signal would be.
	ReplaySignal(s socket.Spooled) ReplayResult

	// work is the worker service behind Go.
	work(name string, timeout time.Duration, fn func(ctx context.Context) (any, error), done func(any, error))
}
