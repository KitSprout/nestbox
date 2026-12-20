// Package extensions is the feature module of nestbox's extensions: programs
// of their own that add commands. It declares the commands that manage them,
// which the command line runs itself without the warden. What an extension is
// and how it runs is in the foundation package extension.
package extensions

import (
	"nestbox/internal/core"
	"nestbox/internal/decl"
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

func (*Module) Start(core.Core) error { return nil }
