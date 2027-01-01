package core

import (
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// ModuleName is the name the core's own declarations, tables and migrations
// are recorded under.
const ModuleName = "core"

// restoredToDo is what to do after the database was restored or started
// empty.
const restoredToDo = "Check the folder list and recent changes."

// The event codes the core emits. change_refused is shared and defined in
// the events package.
var (
	codeKeeperUnresponsive = events.Define("keeper_unresponsive", events.Action, events.Brief("keeper not answering"),
		events.Says("", "The keeper is not answering.", "If this stays, restart nestbox's system service, which 'nestbox status -v' names."),
		events.Doc("The keeper does not answer the warden's health checks, so nothing restarts the warden if it fails; nestbox restarts the keeper once every folder is idle."))
	codeStateRestored = events.Define("state_restored", events.Action, events.Brief("database restored"),
		events.Says("missing", "Database missing, started empty.", restoredToDo),
		events.Says("damaged", "Database damaged, started empty.", restoredToDo),
		events.Says("damaged_reason", "Database damaged ({reason}), started empty.", restoredToDo),
		events.Says("restored", "Database {cause}, restored from the copy {from}.", restoredToDo),
		events.Doc("The database was damaged, empty or missing at start; nestbox went on with the newest copy it could read, or with an empty one. Folders, settings changes or events recorded since that copy (all of them with an empty one) may be missing, so the folder list and recent changes are worth a look; it closes when acknowledged."))
)

// Declare adds the core's own declarations: the change commands and tools,
// the update command and tool, the plugin requests, its tables, its keys and
// limits (coredecl), the settings files' format version, its event codes, and the
// kinds of service of the entry and the folders.
func Declare(d *decl.Decl) {
	coredecl.Declare(d)
	d.Key(settings.Keys()...)
	d.Code(codeKeeperUnresponsive, codeStateRestored, change.CodeApplyStalled)
	d.ServiceKind(
		decl.ServiceKind{Name: ipc.KindEntry, Doc: "The entry's Remote Control server.", Sessions: true, Online: true, Idle: true, ClaudeCode: true},
		decl.ServiceKind{Name: ipc.KindFolder, Doc: "A folder's Remote Control server.", Sessions: true, Online: true, Idle: true, ClaudeCode: true})
}

// Decls builds every declaration of the program: the store's, the events
// package's, the core's and each module's, in that order. Any role calls it;
// nothing is started.
func Decls(mods ...Module) []*decl.Decl {
	sd := decl.New("store")
	store.Declare(sd)
	ed := decl.New(events.Module)
	events.Declare(ed)
	cd := decl.New(ModuleName)
	Declare(cd)
	out := []*decl.Decl{sd, ed, cd}
	for _, m := range mods {
		d := decl.New(m.Name())
		m.Declare(d)
		out = append(out, d)
	}
	return out
}
