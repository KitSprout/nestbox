// Package extensions is the feature module of nestbox's extensions: programs
// of their own that add commands. It declares the commands that manage them,
// which the command line runs itself without the warden, and tells the tool
// process which folder's session calls. What an extension is and how it runs
// is in the foundation package extension.
package extensions

import (
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/store"
)

// Name is the module's name.
const Name = "extensions"

// Module declares the extensions' commands.
type Module struct{}

// New makes the module.
func New() *Module { return &Module{} }

func (*Module) Name() string { return Name }

func (*Module) Declare(d *decl.Decl) {
	d.Noun("extensions", "Extensions: programs of their own that add commands to nestbox.")
	d.Op(decl.Op{Name: extension.OpCaller, Kind: decl.ToolCall, Args: extension.CallerArgs{}, Reply: extension.CallerReply{},
		Doc: "Tell the tool process its session's folder and address, and whether the user lets the folder run an extension's action."})
	d.Command(decl.Command{Name: "extensions", Brief: "list the installed extensions",
		Examples: []decl.Example{
			{Line: "nestbox extensions", Doc: "List the installed extensions and whether each can be used."},
		},
		Synopsis: "nestbox extensions",
		Kind:     decl.CommandQuery, Group: "extensions", JSON: extension.Listing{}, Schema: 2, Verbose: []string{"rows.docs", "rows.commands.help"},
		JSONNote: "The commands are given with their arguments, options and columns, so that another program can offer " +
			"their queries and lay out the rows: `nestbox <name> <command> --json` answers with `rows`, each row holding " +
			"the columns, or, for a command without `output`, with `text`.",
		Help: "List the installed extensions: programs of their own that add commands, run as nestbox <name> <command>. " +
			"nestbox help <name> shows the commands of one.",
		Details: "The state is `problem` when none of its commands can run (its folder or a program it needs is missing, its " +
			"manifest cannot be read, a setting has no value), when a command is turned off because it needs a newer " +
			"nestbox, or when a message or a report was not taken, which holds up nothing else; the reason says which.",
		List: &decl.List{Rows: "extensions", Empty: "No extensions installed.", Columns: []decl.Column{
			{Head: "NAME", Field: "name"}, {Head: "VERSION", Field: "version"}, {Head: "STATE", Field: "state"},
			{Head: "REASON", Field: "reason", Sentence: true}, {Head: "DESCRIPTION", Field: "description", Text: true}}}})
	d.Command(decl.Command{Name: "extensions add", Brief: "add an extension", Cancelled: "Not added.",
		Examples: []decl.Example{
			{Line: "nestbox extensions add ./notes", Doc: "Add the extension in the folder notes."},
			{Line: "nestbox extensions add ./notes --as work-notes", Doc: "Add it under another name, beside the first one."},
			{Line: "nestbox extensions add https://github.com/someone/nestbox-weather", Doc: "Add the latest version of an extension from its repository."},
		},
		Synopsis: "nestbox extensions add <source> [--as <name>]",
		Kind:     decl.CommandChange, Group: "extensions", NoFields: true,
		Flags: []decl.Flag{{Name: "as", Value: "name", Doc: "the name its commands start with, instead of its own"}},
		Help: "Add an extension: show what it is, what it runs and what it needs, then a menu of its settings and of what " +
			"Claude may run, with their defaults; Enter on its Add row adds it as shown. Nothing is written before. One added from " +
			"a folder runs there, so a change takes effect at once; one added from an address is fetched with git at its " +
			"highest version tag (v1.2.0); a name alone is one that nestbox extensions available lists.",
		Details: "An extension runs as your user and is not checked by nestbox beyond its manifest: add only what you trust. " +
			"Claude can always run its queries, and its actions in every conversation unless you choose no, or only some " +
			"folders, in the menu. It needs a terminal of your own; one that cannot show the menu asks one yes or no with " +
			"the defaults."})
	d.Command(decl.Command{Name: "extensions available", Brief: "list the extensions that can be added by name",
		Examples: []decl.Example{
			{Line: "nestbox extensions available", Doc: "List the extensions that nestbox extensions add takes by name."},
		},
		Synopsis: "nestbox extensions available",
		Kind:     decl.CommandQuery, Group: "extensions", JSON: extension.Available{}, Schema: 2,
		Help: "List the extensions this version of nestbox adds by name, each with what it is for. The list only points to " +
			"each one's own repository; any other extension is added by its address or its folder.",
		List: &decl.List{Rows: "extensions", Empty: "No extensions listed.", Columns: []decl.Column{
			{Head: "NAME", Field: "name"}, {Head: "DESCRIPTION", Field: "description", Text: true}}}})
	d.Command(decl.Command{Name: "extensions update", Brief: "update extensions to their latest version, or take one back",
		Cancelled: "Not updated.",
		Examples: []decl.Example{
			{Line: "nestbox extensions update", Doc: "Update every extension added from an address."},
			{Line: "nestbox extensions update notes --back", Doc: "Take notes back to its version before the last update."},
		},
		Synopsis: "nestbox extensions update [<name>] [--back]",
		Kind:     decl.CommandChange, Group: "extensions", NoFields: true,
		Flags: []decl.Flag{{Name: "back", Doc: "with an extension's name: go back to the version before the last update, with its data as it was then"}},
		Help: "Fetch the highest version tag of an extension added from an address and switch to it when it passes the " +
			"check; settings and what Claude may run carry over, and the menu asks only for what the new version adds. " +
			"The data is copied first, so --back returns the previous version with its data as it was; the newer " +
			"version's data is then the copy, which the next update replaces. One added from a folder runs in place and " +
			"is not updated. It needs a terminal of your own."})
	d.Command(decl.Command{Name: "extensions set", Brief: "change an extension's settings and what Claude may run",
		Examples: []decl.Example{
			{Line: "nestbox extensions set notes", Doc: "Change the settings of notes in a menu."},
		},
		Synopsis: "nestbox extensions set <name>",
		Kind:     decl.CommandChange, Group: "extensions", NoFields: true,
		Help: "Show the menu of an extension's settings and of what Claude may run, with their present values; Enter on its " +
			"Save row keeps the changes. A folder changed there does not move the files already in the old one. It needs a " +
			"terminal of your own."})
	d.Command(decl.Command{Name: "extensions remove", Brief: "remove an extension and keep its data", Cancelled: "Not removed.",
		Examples: []decl.Example{
			{Line: "nestbox extensions remove notes", Doc: "Remove notes."},
		},
		Synopsis: "nestbox extensions remove <name>",
		Kind:     decl.CommandChange, Group: "extensions", NoFields: true,
		Help: "Remove an extension after a yes or no: its commands, settings and what Claude may run go. The data nestbox " +
			"keeps for it stays and is used again when it is added under the same name, but not the copy of it from before " +
			"its last update; a folder it runs in is not touched."})
	d.Command(decl.Command{Name: "extensions check", Brief: "check an extension you are writing",
		Examples: []decl.Example{
			{Line: "nestbox extensions check ./notes", Doc: "Check the extension in the folder notes."},
		},
		Synopsis: "nestbox extensions check <path>",
		Kind:     decl.CommandQuery, Group: "extensions", NoFields: true,
		Help: "Check the extension in a folder: its nestbox-extension.json, the files its commands run and what it needs of " +
			"this host. Nothing of it is run or installed. The exit code is 1 when it cannot be installed.",
		Details: "A command that uses something this version of nestbox does not know is turned off with a warning, and the " +
			"rest can be installed. An unknown field anywhere else is a problem."})
}

// Start serves the tool process's question who its session is.
func (*Module) Start(c core.Core) error {
	c.Handle(extension.OpCaller, func(call *core.Call) {
		var a extension.CallerArgs
		if err := call.Args(&a); err != nil {
			call.FailErr(err)
			return
		}
		r := extension.CallerReply{Folder: call.Caller.Folder,
			Allowed: extension.AllowedFor(c.Layout(), a.Extension, a.Command).In(call.Caller.Folder)}
		_ = c.Tx(func(tx *store.Tx) error {
			r.Session = core.SessionAddresses(c, tx)[call.Caller.Session]
			return nil
		})
		if call.Caller.Session != "" {
			c.Notify(core.NotifyExtensionCalled, core.ExtensionCalled{Extension: a.Extension, Session: call.Caller.Session})
		}
		call.Reply(r)
	})
	return nil
}
